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

// ---------------------------------------------------------------------------
// MemoryService
// ---------------------------------------------------------------------------

// BuilderConfig 是 prompt 组装（BuildMessages，P6-001）的注入参数。
type BuilderConfig struct {
	Prompt         config.PromptConfig // 上限/预算（B-014/B-027）；字段 ≤0 → config 默认常量
	AgentName      string              // persona 查询键（GetPersonaByAgent）；空 → config.DefaultAgentName
	DefaultPersona string              // persona 未命中/空 时的兜底人设；空 → config.DefaultSystemPrompt
}

// ServiceOption 配置 MemoryService 内部缓存边界与可控时钟（供测试与稳定性压测使用）。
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
}

// WithServiceClock 为 ProfileCache、SummaryStore 与 Compressor 统一注入时钟函数。
func WithServiceClock(nowFn func() time.Time) ServiceOption {
	return func(o *serviceOptions) {
		o.nowFn = nowFn
	}
}

// WithProfileBounds 设置群画像缓存的 IdleTTL 与容量上限。
func WithProfileBounds(idleTTL time.Duration, maxEntries int) ServiceOption {
	return func(o *serviceOptions) {
		o.hasProfileBounds = true
		o.profileIdleTTL = idleTTL
		o.profileMaxEntries = maxEntries
	}
}

// WithSummaryBounds 设置摘要热链的 IdleTTL 与最大驻留会话数。
func WithSummaryBounds(idleTTL time.Duration, maxSessions int) ServiceOption {
	return func(o *serviceOptions) {
		o.hasSummaryBounds = true
		o.summaryIdleTTL = idleTTL
		o.summaryMaxSessions = maxSessions
	}
}

// WithServiceDrainTimeout 设置 MemoryService.Close 等待在途异步压缩排空的超时上限。
func WithServiceDrainTimeout(d time.Duration) ServiceOption {
	return func(o *serviceOptions) {
		if d > 0 {
			o.drainTimeout = d
		}
	}
}

// MemoryService 负责上下文窗口维护、画像缓存编排、窗口压缩（P3-003）与 prompt 组装（P6-001）。
type MemoryService struct {
	memory         domain.Memory
	store          domain.Storage
	profiles       *ProfileCache
	compressor     *Compressor
	runtimeMu      sync.RWMutex
	describer      domain.MediaDescriber // 阶段2：图片描述器；nil = 描述关闭（P6-001 惰性装配消费）
	prompt         config.PromptConfig
	agentName      string
	defaultPersona string
}

type builderRuntime struct {
	describer      domain.MediaDescriber
	prompt         config.PromptConfig
	agentName      string
	defaultPersona string
}

// UpdateAgentRuntime 并发安全地热更新当前活跃 Agent 的名称、Prompt 注入预算与图片描述器（P10-002）。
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

// NewMemoryService 创建 MemoryService，注入 domain.Memory（窗口实现）、domain.Storage、
// domain.Summarizer（窗口压缩的 LLM 摘要器）、builder（组装预算与 persona 兜底）与
// 可选 domain.MediaDescriber（图片描述器，变参，nil = 描述关闭）。
func NewMemoryService(memory domain.Memory, store domain.Storage, summarizer domain.Summarizer, builder BuilderConfig, describer ...domain.MediaDescriber) *MemoryService {
	var desc domain.MediaDescriber
	if len(describer) > 0 {
		desc = describer[0]
	}
	return NewMemoryServiceWithOptions(memory, store, summarizer, builder, desc)
}

// NewMemoryServiceWithOptions 创建带扩展治理选项的 MemoryService。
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

	summaries := NewSummaryStore(store, sumOpts...)
	return &MemoryService{
		memory:         memory,
		store:          store,
		profiles:       NewProfileCache(store, profOpts...),
		compressor:     NewCompressor(memory, summarizer, summaries, compOpts...),
		describer:      describer,
		prompt:         builder.Prompt,
		agentName:      builder.AgentName,
		defaultPersona: builder.DefaultPersona,
	}
}

// PersistMessage 持久化一条消息到其自身会话：写入上下文窗口（内存 ring buffer）+ SQLite messages 表，
// 并触达画像缓存（窗口内成员按需加载）。返回窗口是否达到压缩阈值（P3-003 消费该信号触发一级压缩）。
func (s *MemoryService) PersistMessage(ctx context.Context, msg entity.Message) (bool, error) {
	return s.persist(ctx, msg.SessionKey(), msg)
}

// PersistMessageToSession 持久化一条消息到指定会话（显式会话键，不依赖消息自身 SessionKey）。
// 供 event respond 持久化 bot 自身回复：私聊下 bot 回复的作者（botID）会派生独立会话
// "private:"+botID，必须显式并入触发消息（用户）的会话，bot 回复才进得了用户对话窗（见 event.go）。
func (s *MemoryService) PersistMessageToSession(ctx context.Context, sessionID string, msg entity.Message) (bool, error) {
	return s.persist(ctx, sessionID, msg)
}

// persist 共享落库路径：按会话键写窗口 → SQLite → 画像缓存触达。
func (s *MemoryService) persist(ctx context.Context, sessionID string, msg entity.Message) (bool, error) {
	full, err := s.memory.AppendToSession(ctx, sessionID, msg)
	if err != nil {
		return false, err
	}
	if err := s.store.SaveMessage(ctx, sessionID, msg); err != nil {
		return false, err
	}
	s.profiles.TouchMessage(ctx, msg)
	return full, nil
}

// GetWindow 返回会话窗口消息（会话键：群聊=GroupID，私聊="private:"+UserID）。
func (s *MemoryService) GetWindow(ctx context.Context, sessionID string) ([]entity.Message, error) {
	return s.memory.GetWindow(ctx, sessionID)
}

// ListSessions 返回当前持有活跃窗口的全部会话键（P7-003 管理前端会话下拉用）；
// 窗口实现不产生错误，读取失败仅告警且返回空切片，不阻断管理面。
func (s *MemoryService) ListSessions() []string {
	keys, err := s.memory.ListSessions()
	if err != nil {
		logger.Warn("列出活跃会话失败", logger.Err(err))
		return []string{}
	}
	return keys
}

// GetGroupProfile 返回缓存的群画像。
func (s *MemoryService) GetGroupProfile(groupID string) (*entity.GroupProfile, bool) {
	return s.profiles.GetGroupProfile(groupID)
}

// InvalidateGroupProfile 清除指定群画像的内存缓存（P7-001 管理面写/删后调用，
// 否则 prompt 仍走旧画像；下一条群消息触达自动重新加载）。
func (s *MemoryService) InvalidateGroupProfile(groupID string) {
	s.profiles.Invalidate(groupID)
}

// Compress 触发一次该会话的异步窗口压缩（窗口满时由事件层消费 full 信号调用）。
// 具体流程见 Compressor：一级压缩 → 热链 → 二级融合/淘汰 → 裁剪窗口。
func (s *MemoryService) Compress(ctx context.Context, msg entity.Message) {
	s.compressor.Trigger(ctx, msg.SessionKey())
}

// GetSummaries 返回会话摘要热链（P6-001 拼 prompt 时拼接，位于人格之后、窗口之前），旧→新。
func (s *MemoryService) GetSummaries(ctx context.Context, chatID string) []entity.Summary {
	return s.compressor.summaries.GetAll(ctx, chatID)
}

// WaitCompression 阻塞等待当前在途异步窗口压缩协程完成。
func (s *MemoryService) WaitCompression() {
	s.compressor.Wait()
}

// Close 停止接受新的异步压缩、在默认超时内排空所有在途压缩协程并将热链中尚未归档的摘要安全刷盘。
func (s *MemoryService) Close() error {
	drainTimeout := s.compressor.drainTimeout
	if drainTimeout <= 0 {
		drainTimeout = DefaultCloseDrainTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), drainTimeout)
	defer cancel()
	return s.CloseContext(ctx)
}

// CloseContext 停止接受新的异步压缩，按 ctx 超时上限排空在途压缩，并在独立短超时内将未归档摘要安全刷盘。
func (s *MemoryService) CloseContext(ctx context.Context) error {
	drainErr := s.compressor.CloseContext(ctx)
	flushCtx, cancel := context.WithTimeout(context.Background(), defaultSummaryArchiveTimeout)
	defer cancel()
	flushErr := s.compressor.summaries.Flush(flushCtx)
	return errors.Join(drainErr, flushErr)
}

// PurgeExpired 主动清理窗口、群画像缓存与摘要热链中的闲置/超限条目。
func (s *MemoryService) PurgeExpired(ctx context.Context) {
	if p, ok := s.memory.(interface{ PurgeExpired() int }); ok {
		p.PurgeExpired()
	}
	s.profiles.PurgeExpired()
	s.compressor.summaries.PurgeExpired(ctx)
}

// ProfileCacheLen 返回群画像缓存当前驻留条目数。
func (s *MemoryService) ProfileCacheLen() int {
	return s.profiles.Len()
}

// SummarySessionCount 返回摘要热链当前在内存中驻留的会话数。
func (s *MemoryService) SummarySessionCount() int {
	return s.compressor.summaries.SessionCount()
}
