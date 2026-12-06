package memory

import (
	"context"
	"errors"
	"sync"
	"time"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/config"
	"plumebot/pkg/logger"
)

// BuilderConfig 配置上下文组装的人设与注入预算参数。
type BuilderConfig struct {
	Prompt         config.PromptConfig
	AgentName      string
	DefaultPersona string
}

type ServiceOption func(*serviceOptions)

type serviceOptions struct {
	nowFn              func() time.Time
	hasProfileBounds   bool
	profileIdleTTL     time.Duration
	profileMaxEntries  int
	hasSummaryBounds   bool
	summaryIdleTTL     time.Duration
	summaryMaxSessions int
	drainTimeout       time.Duration
	recallNotifier     func()
}

func WithServiceClock(nowFn func() time.Time) ServiceOption {
	return func(o *serviceOptions) {
		o.nowFn = nowFn
	}
}

func WithProfileBounds(idleTTL time.Duration, maxEntries int) ServiceOption {
	return func(o *serviceOptions) {
		o.hasProfileBounds = true
		o.profileIdleTTL = idleTTL
		o.profileMaxEntries = maxEntries
	}
}

func WithSummaryBounds(idleTTL time.Duration, maxSessions int) ServiceOption {
	return func(o *serviceOptions) {
		o.hasSummaryBounds = true
		o.summaryIdleTTL = idleTTL
		o.summaryMaxSessions = maxSessions
	}
}

func WithServiceDrainTimeout(d time.Duration) ServiceOption {
	return func(o *serviceOptions) {
		if d > 0 {
			o.drainTimeout = d
		}
	}
}

func WithRecallNotifier(fn func()) ServiceOption {
	return func(o *serviceOptions) {
		o.recallNotifier = fn
	}
}

// MemoryService 统筹上下文窗口、群画像缓存、窗口压缩与消息组装。
type MemoryService struct {
	memory                domain.Memory
	store                 domain.Storage
	profiles              *ProfileCache
	directory             *directoryTracker
	compressor            *Compressor
	runtimeMu             sync.RWMutex
	describer             domain.MediaDescriber
	prompt                config.PromptConfig
	agentName             string
	defaultPersona        string
	onRecallSourceChanged func()
}

// SetRecallNotifier 注入消息/摘要写入后的召回索引唤醒回调。
func (s *MemoryService) SetRecallNotifier(fn func()) {
	s.runtimeMu.Lock()
	s.onRecallSourceChanged = fn
	s.runtimeMu.Unlock()
}

func (s *MemoryService) notifyRecallSourceChanged() {
	s.runtimeMu.RLock()
	fn := s.onRecallSourceChanged
	s.runtimeMu.RUnlock()
	if fn != nil {
		fn()
	}
}

type builderRuntime struct {
	describer      domain.MediaDescriber
	prompt         config.PromptConfig
	agentName      string
	defaultPersona string
}

// UpdateAgentRuntime 热更新当前活跃 Agent 的名称、注入预算与图片描述器。
func (s *MemoryService) UpdateAgentRuntime(agentName string, prompt config.PromptConfig, describer domain.MediaDescriber) {
	s.runtimeMu.Lock()
	s.agentName = agentName
	s.prompt = prompt
	s.describer = describer
	s.runtimeMu.Unlock()
}

func (s *MemoryService) runtimeSnapshot() builderRuntime {
	s.runtimeMu.RLock()
	rt := builderRuntime{
		describer:      s.describer,
		prompt:         s.prompt,
		agentName:      s.agentName,
		defaultPersona: s.defaultPersona,
	}
	s.runtimeMu.RUnlock()
	return rt
}

func NewMemoryService(memory domain.Memory, store domain.Storage, summarizer domain.Summarizer, builder BuilderConfig, describer ...domain.MediaDescriber) *MemoryService {
	var desc domain.MediaDescriber
	if len(describer) > 0 {
		desc = describer[0]
	}
	return NewMemoryServiceWithOptions(memory, store, summarizer, builder, desc)
}

func NewMemoryServiceWithOptions(memory domain.Memory, store domain.Storage, summarizer domain.Summarizer, builder BuilderConfig, describer domain.MediaDescriber, opts ...ServiceOption) *MemoryService {
	var cfg serviceOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	var profOpts []ProfileCacheOption
	var sumOpts []SummaryStoreOption
	var compOpts []CompressorOption
	if cfg.nowFn != nil {
		profOpts = append(profOpts, WithProfileCacheClock(cfg.nowFn))
		sumOpts = append(sumOpts, WithSummaryStoreClock(cfg.nowFn))
		compOpts = append(compOpts, WithCompressorClock(cfg.nowFn))
	}
	if cfg.hasProfileBounds {
		profOpts = append(profOpts, WithProfileCacheBounds(cfg.profileIdleTTL, cfg.profileMaxEntries))
	}
	if cfg.hasSummaryBounds {
		sumOpts = append(sumOpts, WithSummaryStoreBounds(cfg.summaryIdleTTL, cfg.summaryMaxSessions))
	}
	if cfg.drainTimeout > 0 {
		compOpts = append(compOpts, WithCompressorDrainTimeout(cfg.drainTimeout))
	}

	ms := &MemoryService{
		memory:                memory,
		store:                 store,
		profiles:              NewProfileCache(store, profOpts...),
		directory:             newDirectoryTracker(cfg.nowFn),
		describer:             describer,
		prompt:                builder.Prompt,
		agentName:             builder.AgentName,
		defaultPersona:        builder.DefaultPersona,
		onRecallSourceChanged: cfg.recallNotifier,
	}
	sumOpts = append(sumOpts, WithSummaryStoreOnArchive(ms.notifyRecallSourceChanged))
	summaries := NewSummaryStore(store, sumOpts...)
	ms.compressor = NewCompressor(memory, summarizer, summaries, compOpts...)
	return ms
}

// PersistMessage 持久化消息到自身会话窗口与存储，返回窗口是否达到压缩阈值。
func (s *MemoryService) PersistMessage(ctx context.Context, msg entity.Message) (bool, error) {
	return s.persist(ctx, msg.SessionKey(), msg)
}

// PersistMessageToSession 持久化消息到指定会话窗口与存储。
func (s *MemoryService) PersistMessageToSession(ctx context.Context, sessionID string, msg entity.Message) (bool, error) {
	return s.persist(ctx, sessionID, msg)
}

func (s *MemoryService) persist(ctx context.Context, sessionID string, msg entity.Message) (bool, error) {
	full, err := s.memory.AppendToSession(ctx, sessionID, msg)
	if err != nil {
		return false, err
	}
	if err := s.store.SaveMessage(ctx, sessionID, msg); err != nil {
		return false, err
	}
	s.notifyRecallSourceChanged()
	s.profiles.TouchMessage(ctx, msg)
	s.directory.TouchMessage(ctx, s.store, msg)
	return full, nil
}

func (s *MemoryService) GetWindow(ctx context.Context, sessionID string) ([]entity.Message, error) {
	return s.memory.GetWindow(ctx, sessionID)
}

// ListSessions 返回当前持有活跃窗口的会话键列表。
func (s *MemoryService) ListSessions() []string {
	keys, err := s.memory.ListSessions()
	if err != nil {
		logger.Warn("列出活跃会话失败", logger.Err(err))
		return []string{}
	}
	return keys
}

func (s *MemoryService) GetGroupProfile(groupID string) (*entity.GroupProfile, bool) {
	return s.profiles.GetGroupProfile(groupID)
}

// InvalidateGroupProfile 失效指定群的画像缓存。
func (s *MemoryService) InvalidateGroupProfile(groupID string) {
	s.profiles.Invalidate(groupID)
}

// Compress 异步触发指定消息所属会话的窗口压缩。
func (s *MemoryService) Compress(ctx context.Context, msg entity.Message) {
	s.compressor.Trigger(ctx, msg.SessionKey())
}

// GetSummaries 返回指定会话的摘要热链。
func (s *MemoryService) GetSummaries(ctx context.Context, chatID string) []entity.Summary {
	return s.compressor.summaries.GetAll(ctx, chatID)
}

func (s *MemoryService) WaitCompression() {
	s.compressor.Wait()
}

// Close 排空在途异步压缩并将未归档摘要刷盘。
func (s *MemoryService) Close() error {
	drainTimeout := s.compressor.drainTimeout
	if drainTimeout <= 0 {
		drainTimeout = DefaultCloseDrainTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), drainTimeout)
	defer cancel()
	return s.CloseContext(ctx)
}

// CloseContext 在超时内排空在途压缩并将未归档摘要刷盘。
func (s *MemoryService) CloseContext(ctx context.Context) error {
	drainErr := s.compressor.CloseContext(ctx)
	flushCtx, cancel := context.WithTimeout(context.Background(), defaultSummaryArchiveTimeout)
	defer cancel()
	flushErr := s.compressor.summaries.Flush(flushCtx)
	return errors.Join(drainErr, flushErr)
}

// PurgeExpired 清理窗口、群画像缓存与摘要热链中的过期条目。
func (s *MemoryService) PurgeExpired(ctx context.Context) {
	if p, ok := s.memory.(interface{ PurgeExpired() int }); ok {
		p.PurgeExpired()
	}
	s.profiles.PurgeExpired()
	s.directory.PurgeExpired()
	s.compressor.summaries.PurgeExpired(ctx)
}

func (s *MemoryService) ProfileCacheLen() int {
	return s.profiles.Len()
}

func (s *MemoryService) SummarySessionCount() int {
	return s.compressor.summaries.SessionCount()
}
