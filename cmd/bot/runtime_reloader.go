package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/infra/ai"
	"plumebot/internal/service/memory"
	"plumebot/pkg/config"
	"plumebot/pkg/logger"
)

// swappableAgent 支持运行期原子热替换的 Agent 代理。
type swappableAgent struct {
	mu  sync.RWMutex
	cur domain.Agent
}

func newSwappableAgent(initial domain.Agent) *swappableAgent {
	return &swappableAgent{cur: initial}
}

func (a *swappableAgent) Generate(ctx context.Context, messages []entity.ChatMessage) (string, error) {
	a.mu.RLock()
	cur := a.cur
	a.mu.RUnlock()
	if cur == nil {
		return "", errors.New("agent 运行时未就绪")
	}
	return cur.Generate(ctx, messages)
}

func (a *swappableAgent) Swap(next domain.Agent) {
	a.mu.Lock()
	a.cur = next
	a.mu.Unlock()
}

func (a *swappableAgent) Current() domain.Agent {
	a.mu.RLock()
	cur := a.cur
	a.mu.RUnlock()
	return cur
}

// swappableSummarizer 支持运行期原子热替换的摘要器代理。
type swappableSummarizer struct {
	mu  sync.RWMutex
	cur domain.Summarizer
}

func newSwappableSummarizer(initial domain.Summarizer) *swappableSummarizer {
	return &swappableSummarizer{cur: initial}
}

func (s *swappableSummarizer) Summarize(ctx context.Context, system string, user string) (string, error) {
	s.mu.RLock()
	cur := s.cur
	s.mu.RUnlock()
	if cur == nil {
		return "", errors.New("summarizer 运行时未就绪")
	}
	return cur.Summarize(ctx, system, user)
}

func (s *swappableSummarizer) Swap(next domain.Summarizer) {
	s.mu.Lock()
	s.cur = next
	s.mu.Unlock()
}

func (s *swappableSummarizer) Current() domain.Summarizer {
	s.mu.RLock()
	cur := s.cur
	s.mu.RUnlock()
	return cur
}

// swappableRecaller 支持运行期原子热替换的记忆召回代理。
type swappableRecaller struct {
	mu  sync.RWMutex
	cur domain.MemoryRecaller
}

func newSwappableRecaller(initial domain.MemoryRecaller) *swappableRecaller {
	return &swappableRecaller{cur: initial}
}

func (r *swappableRecaller) Recall(ctx context.Context, session entity.Session, query entity.RecallQuery) (entity.RecallResult, error) {
	r.mu.RLock()
	cur := r.cur
	r.mu.RUnlock()
	if cur == nil {
		return entity.RecallResult{}, errors.New("记忆召回服务未就绪")
	}
	return cur.Recall(ctx, session, query)
}

func (r *swappableRecaller) Swap(next domain.MemoryRecaller) {
	r.mu.Lock()
	r.cur = next
	r.mu.Unlock()
}

// recallRuntimeController 管理记忆召回服务与后台索引器的启停。
type recallRuntimeController struct {
	mu            sync.Mutex
	closed        bool
	rootCtx       context.Context
	store         *memoryRecallStoreAdapter
	vectorEnabled bool
	minSimilarity *float64
	embedder      domain.Embedder
	recaller      *swappableRecaller
	indexer       *memory.RecallIndexer
}

type memoryRecallStoreAdapter struct {
	recall domain.RecallStore
	index  domain.RecallIndexStore
}

func newRecallRuntimeController(
	rootCtx context.Context,
	recallStore domain.RecallStore,
	indexStore domain.RecallIndexStore,
	cfg config.Config,
) *recallRuntimeController {
	var minSim *float64
	if cfg.LLM.RecallMinSimilarity != nil {
		v := *cfg.LLM.RecallMinSimilarity
		minSim = &v
	}
	ctrl := &recallRuntimeController{
		rootCtx:       rootCtx,
		store:         &memoryRecallStoreAdapter{recall: recallStore, index: indexStore},
		vectorEnabled: cfg.LLM.EmbeddingModel != "",
		minSimilarity: minSim,
	}

	recallEnabled := slices.Contains(cfg.Tools.Enabled, "recall_memory")
	if !recallEnabled {
		logger.Info("记忆召回配置", logger.S("effective_mode", "none"), logger.S("reason", "tool_disabled"))
	} else if !ctrl.vectorEnabled {
		logger.Info("记忆召回配置", logger.S("effective_mode", "keyword"), logger.S("reason", "embedding_not_configured"))
	} else {
		ctrl.initEmbedderLocked(cfg)
	}

	recallSvc := memory.NewRecallService(ctrl.store.recall, ctrl.embedder, memory.RecallConfig{
		VectorEnabled: ctrl.vectorEnabled,
		MinSimilarity: ctrl.minSimilarity,
	})
	ctrl.recaller = newSwappableRecaller(recallSvc)

	if recallEnabled && (!ctrl.vectorEnabled || ctrl.embedder != nil) {
		ctrl.indexer = memory.NewRecallIndexer(ctrl.store.index, ctrl.embedder)
		ctrl.indexer.Start(rootCtx)
	}
	return ctrl
}

func (c *recallRuntimeController) Recaller() domain.MemoryRecaller {
	return c.recaller
}

// Notify 唤醒当前运行的后台召回索引器，支持热重载切换后的最新实例。
func (c *recallRuntimeController) Notify() {
	if c == nil {
		return
	}
	c.mu.Lock()
	idx := c.indexer
	c.mu.Unlock()
	if idx != nil {
		idx.Notify()
	}
}

func (c *recallRuntimeController) initEmbedderLocked(cfg config.Config) {
	entry, ok := cfg.LLM.EmbeddingEntry()
	if !ok {
		logger.Warn("记忆召回配置：向量客户端不可用，索引器未启动", logger.S("effective_mode", "vector"), logger.S("reason", "embedding_model_not_found"))
		return
	}
	embedder, err := ai.NewOpenAIEmbedder(entry, cfg.LLM.TimeoutSeconds)
	if err != nil {
		logger.Warn("记忆召回配置：向量客户端不可用，索引器未启动", logger.S("effective_mode", "vector"), logger.S("reason", "embedding_init_failed"))
		return
	}
	if c.store != nil && c.store.index != nil {
		if dims, dErr := c.store.index.LatestRecallVectorDimensions(c.rootCtx, embedder.ModelKey()); dErr == nil && dims > 0 {
			embedder.SeedDimensions(dims)
		}
	}
	c.embedder = embedder
	logger.Info("记忆召回配置", logger.S("effective_mode", "vector"),
		logger.S("reason", "embedding_client_initialized"), logger.S("model", entry.Model))
}

// SyncToolsEnabled 按活跃 Agent 的工具配置同步后台索引器启停。
func (c *recallRuntimeController) SyncToolsEnabled(toolsEnabled []string, baseModelCfg config.Config) {
	if c == nil {
		return
	}
	recallEnabled := slices.Contains(toolsEnabled, "recall_memory")

	var toClose *memory.RecallIndexer
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if !recallEnabled {
		if c.indexer != nil {
			toClose = c.indexer
			c.indexer = nil
		}
		c.mu.Unlock()
		if toClose != nil {
			_ = toClose.Close()
		}
		return
	}

	if c.vectorEnabled && c.embedder == nil {
		c.initEmbedderLocked(baseModelCfg)
		if c.embedder != nil {
			c.recaller.Swap(memory.NewRecallService(c.store.recall, c.embedder, memory.RecallConfig{
				VectorEnabled: c.vectorEnabled,
				MinSimilarity: c.minSimilarity,
			}))
		}
	}
	if c.indexer == nil && (!c.vectorEnabled || c.embedder != nil) {
		c.indexer = memory.NewRecallIndexer(c.store.index, c.embedder)
		c.indexer.Start(c.rootCtx)
	}
	c.mu.Unlock()
}

func (c *recallRuntimeController) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	c.closed = true
	idx := c.indexer
	c.indexer = nil
	c.mu.Unlock()
	if idx != nil {
		return idx.Close()
	}
	return nil
}

// agentRuntimeReloader 负责先验构建运行时组件，全部成功后原子替换在线实例。
type agentRuntimeReloader struct {
	mu              sync.Mutex
	baseCfg         config.Config
	store           domain.Storage
	llmRegistry     *ai.Registry
	agentProxy      *swappableAgent
	summarizerProxy *swappableSummarizer
	memSvc          *memory.MemoryService
	recallCtrl      *recallRuntimeController
	envLookup       func(string) string
	newSummarizer   func(context.Context, config.Config) (domain.Summarizer, error)
	newDescriber    func(context.Context, config.Config) (domain.MediaDescriber, error)

	describer domain.MediaDescriber
	visionFP  string
}

type reloaderOptions struct {
	envLookup     func(string) string
	newSummarizer func(context.Context, config.Config) (domain.Summarizer, error)
	newDescriber  func(context.Context, config.Config) (domain.MediaDescriber, error)
}

func newAgentRuntimeReloader(
	baseCfg config.Config,
	store domain.Storage,
	llmRegistry *ai.Registry,
	agentProxy *swappableAgent,
	summarizerProxy *swappableSummarizer,
	memSvc *memory.MemoryService,
	recallCtrl *recallRuntimeController,
	initialDescriber domain.MediaDescriber,
	initialVisionFP string,
	opts ...reloaderOptions,
) *agentRuntimeReloader {
	var opt reloaderOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	if opt.envLookup == nil {
		opt.envLookup = os.Getenv
	}
	if opt.newSummarizer == nil {
		opt.newSummarizer = ai.NewSummarizer
	}
	if opt.newDescriber == nil {
		opt.newDescriber = ai.NewMediaDescriber
	}
	baseCfg.Agent.SystemPrompt = ""
	return &agentRuntimeReloader{
		baseCfg:         baseCfg,
		store:           store,
		llmRegistry:     llmRegistry,
		agentProxy:      agentProxy,
		summarizerProxy: summarizerProxy,
		memSvc:          memSvc,
		recallCtrl:      recallCtrl,
		envLookup:       opt.envLookup,
		newSummarizer:   opt.newSummarizer,
		newDescriber:    opt.newDescriber,
		describer:       initialDescriber,
		visionFP:        initialVisionFP,
	}
}

// ReloadActiveAgent 重新加载模型池与活跃 Agent，先验构建全部组件后原子切换。
func (r *agentRuntimeReloader) ReloadActiveAgent(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	models, err := r.store.ListLLMModels(ctx)
	if err != nil {
		return fmt.Errorf("读取模型池失败: %w", err)
	}
	if len(models) == 0 {
		return errors.New("模型池为空，无法装配运行态")
	}

	settingsPtr, err := r.store.GetLLMSettings(ctx)
	if errors.Is(err, entity.ErrNotFound) {
		def := entity.LLMSettings{
			TimeoutSeconds:      config.DefaultLLMTimeoutSeconds,
			RecallMinSimilarity: entity.DefaultRecallMinSimilarity,
		}
		settingsPtr = &def
	} else if err != nil {
		return fmt.Errorf("读取全局 LLM 设置失败: %w", err)
	}

	active, err := r.store.GetActiveAgent(ctx)
	if err != nil {
		return fmt.Errorf("读取当前活跃 Agent 失败: %w", err)
	}

	effectiveCfg, baseModelCfg := applyRuntimeLLMAndAgent(r.baseCfg, models, *settingsPtr, *active, r.envLookup)
	effectiveCfg.Agent.SystemPrompt = ""
	baseModelCfg.Agent.SystemPrompt = ""

	nextAgent, err := r.llmRegistry.NewAgent(ctx, effectiveCfg)
	if err != nil {
		return fmt.Errorf("构建对话 Agent 失败: %w", err)
	}
	nextSummarizer, err := r.newSummarizer(ctx, baseModelCfg)
	if err != nil {
		return fmt.Errorf("构建摘要器失败: %w", err)
	}

	var nextDescriber domain.MediaDescriber
	var nextVisionFP string
	if strings.TrimSpace(baseModelCfg.LLM.VisionModel) != "" {
		if _, ok := baseModelCfg.LLM.VisionEntry(); !ok {
			return fmt.Errorf("视觉模型 %q 未指向有效模型条目", baseModelCfg.LLM.VisionModel)
		}
		nextVisionFP = visionModelFingerprint(baseModelCfg)
		if nextVisionFP != "" && nextVisionFP == r.visionFP && r.describer != nil {
			nextDescriber = r.describer
		} else {
			nextDescriber, err = r.newDescriber(ctx, baseModelCfg)
			if err != nil {
				return fmt.Errorf("构建图片描述器失败: %w", err)
			}
		}
	}

	r.agentProxy.Swap(nextAgent)
	r.summarizerProxy.Swap(nextSummarizer)
	r.describer = nextDescriber
	r.visionFP = nextVisionFP

	agentName := strings.TrimSpace(active.Name)
	if agentName == "" {
		agentName = config.DefaultAgentName
	}
	r.memSvc.UpdateAgentRuntime(agentName, effectiveCfg.LLM.Prompt, nextDescriber)
	if r.recallCtrl != nil {
		r.recallCtrl.SyncToolsEnabled(effectiveCfg.Tools.Enabled, baseModelCfg)
	}

	chat, _ := effectiveCfg.LLM.ChatEntry()
	logger.From(ctx).Info("活跃 Agent 运行时已热重载",
		logger.S("agent", agentName),
		logger.S("model", chat.Model),
		logger.S("vision_model", baseModelCfg.LLM.VisionModel),
		logger.I("tools", len(effectiveCfg.Tools.Enabled)))
	return nil
}

// visionModelFingerprint 计算视觉模型配置指纹（密钥仅参与哈希）。
func visionModelFingerprint(cfg config.Config) string {
	entry, ok := cfg.LLM.VisionEntry()
	if !ok {
		return ""
	}
	provider := strings.TrimSpace(entry.Provider)
	if provider == "" {
		provider = config.DefaultLLMProvider
	}
	baseURL := strings.TrimSpace(entry.BaseURL)
	if baseURL == "" {
		baseURL = config.DefaultOpenAIBaseURL
	}
	timeout := cfg.LLM.TimeoutSeconds
	if timeout <= 0 {
		timeout = config.DefaultLLMTimeoutSeconds
	}
	tempStr := "<nil>"
	if entry.Temperature != nil {
		tempStr = fmt.Sprintf("%g", *entry.Temperature)
	}
	keyHash := sha256.Sum256([]byte(entry.APIKey))
	return fmt.Sprintf("%s|%s|%s|%s|%s|%d|%d",
		provider, baseURL, strings.TrimSpace(entry.Model),
		hex.EncodeToString(keyHash[:]), tempStr, entry.MaxTokens, timeout)
}
