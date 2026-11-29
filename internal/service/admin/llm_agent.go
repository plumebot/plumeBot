package admin

import (
	"context"
	"errors"
	"math"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/config"
)

const (
	maxModelNameLen  = 100
	maxModelIDLen    = 200
	maxAgentDescLen  = 500
	maxLLMTimeoutSec = 3600
)

// ──────────────────────────── llm_models ────────────────────────────

// ListLLMModels 列出全部模型端点配置视图（密钥已脱敏，含环境变量覆盖标志）。
func (s *Service) ListLLMModels(ctx context.Context) ([]entity.LLMModelView, error) {
	models, err := s.store.ListLLMModels(ctx)
	if err != nil {
		return nil, err
	}
	views := make([]entity.LLMModelView, 0, len(models))
	for _, m := range models {
		views = append(views, s.buildLLMModelView(m))
	}
	return views, nil
}

// CreateLLMModel 校验并新增模型端点配置；重名返回 ConflictError（4091）。
func (s *Service) CreateLLMModel(ctx context.Context, by string, in entity.LLMModel) (*entity.LLMModelView, error) {
	norm, err := validateAndNormalizeLLMModel(in)
	if err != nil {
		return nil, err
	}
	norm.UpdatedAt = time.Now().Unix()

	if err := s.store.CreateLLMModel(ctx, norm); err != nil {
		return nil, err
	}
	s.audit(ctx, by, "llm_model", norm.Name)

	stored, err := s.store.GetLLMModel(ctx, norm.Name)
	if err != nil {
		view := s.buildLLMModelView(norm)
		return &view, nil
	}
	view := s.buildLLMModelView(*stored)
	return &view, nil
}

// UpdateLLMModel 校验并更新指定模型端点配置；留空 api_key 保留原值，clear_api_key=true 显式清空。
// 若该模型正被当前运行态活跃 Agent 引用，先保存后触发热重载，失败则自动回滚数据库记录。
func (s *Service) UpdateLLMModel(ctx context.Context, by string, in entity.LLMModelUpdate) (*entity.LLMModelUpdateResult, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, entity.ValidationErrorf("模型名称不能为空")
	}
	existing, err := s.store.GetLLMModel(ctx, name)
	if err != nil {
		return nil, err
	}

	rawKey := strings.TrimSpace(in.APIKey)
	if in.ClearAPIKey && rawKey != "" {
		return nil, entity.ValidationErrorf("不能同时填写 api_key 与 clear_api_key=true")
	}
	nextKey := existing.APIKey
	if in.ClearAPIKey {
		nextKey = ""
	} else if rawKey != "" {
		nextKey = rawKey
	}

	norm, err := validateAndNormalizeLLMModel(entity.LLMModel{
		Name:        name,
		Provider:    in.Provider,
		BaseURL:     in.BaseURL,
		APIKey:      nextKey,
		Model:       in.Model,
		Temperature: in.Temperature,
		MaxTokens:   in.MaxTokens,
	})
	if err != nil {
		return nil, err
	}
	norm.UpdatedAt = time.Now().Unix()

	usedByActive, err := s.isModelUsedByRunningAgent(ctx, name)
	if err != nil {
		return nil, err
	}
	restartRequired, err := s.isEmbeddingEndpointChanged(ctx, *existing, norm)
	if err != nil {
		return nil, err
	}

	if err := s.store.UpsertLLMModel(ctx, norm); err != nil {
		return nil, err
	}

	reloaded := false
	if usedByActive && s.reloader != nil {
		if err := s.reloader.ReloadActiveAgent(ctx); err != nil {
			_ = s.store.UpsertLLMModel(ctx, *existing)
			envKey, _ := config.LookupModelAPIKeyEnv(name, func(k string) string { return s.lookupEnv(k) })
			return nil, entity.ValidationErrorf("热重载模型失败，已回滚配置: %s", sanitizeSecrets(err.Error(), norm.APIKey, existing.APIKey, envKey))
		}
		reloaded = true
	}

	s.audit(ctx, by, "llm_model", name)

	view := s.buildLLMModelView(norm)
	return &entity.LLMModelUpdateResult{
		Model:           view,
		Reloaded:        reloaded,
		RestartRequired: restartRequired,
	}, nil
}

// DeleteLLMModel 删除指定模型端点配置；被任一 Agent 或全局向量模型引用时返回 ConflictError（4091）。
func (s *Service) DeleteLLMModel(ctx context.Context, by, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return entity.ValidationErrorf("模型名称不能为空")
	}
	if err := s.store.DeleteLLMModel(ctx, name); err != nil {
		return err
	}
	s.audit(ctx, by, "llm_model", name)
	return nil
}

// ──────────────────────────── llm_settings ────────────────────────────

// GetLLMSettings 返回全局 LLM 与向量设置及已注册的可用工具清单。
func (s *Service) GetLLMSettings(ctx context.Context) (*entity.LLMSettingsView, error) {
	st, err := s.loadEffectiveLLMSettings(ctx)
	if err != nil {
		return nil, err
	}
	view := s.buildLLMSettingsView(st)
	return &view, nil
}

// UpdateLLMSettings 校验并更新全局 LLM 与向量设置：
// 仅改 timeout_seconds 时热重载当前活跃 Agent；改 embedding_model 或 recall_min_similarity 标记需重启。
func (s *Service) UpdateLLMSettings(ctx context.Context, by string, in entity.LLMSettingsUpdate) (*entity.LLMSettingsUpdateResult, error) {
	prev, prevErr := s.store.GetLLMSettings(ctx)
	hadPrev := prevErr == nil
	if prevErr != nil && !errors.Is(prevErr, entity.ErrNotFound) {
		return nil, prevErr
	}
	prevEff := entity.LLMSettings{
		TimeoutSeconds:      config.DefaultLLMTimeoutSeconds,
		RecallMinSimilarity: entity.DefaultRecallMinSimilarity,
	}
	if hadPrev {
		prevEff = *prev
	}

	if in.TimeoutSeconds <= 0 || in.TimeoutSeconds > maxLLMTimeoutSec {
		return nil, entity.ValidationErrorf("timeout_seconds 必须为 1~%d 之间的正整数", maxLLMTimeoutSec)
	}
	sim := prevEff.RecallMinSimilarity
	if in.RecallMinSimilarity != nil {
		v := *in.RecallMinSimilarity
		if math.IsNaN(v) || math.IsInf(v, 0) || v < -1 || v > 1 {
			return nil, entity.ValidationErrorf("recall_min_similarity 必须在 [-1, 1] 之间")
		}
		sim = v
	}

	emb := strings.TrimSpace(in.EmbeddingModel)
	if emb != "" {
		if _, err := s.store.GetLLMModel(ctx, emb); err != nil {
			if errors.Is(err, entity.ErrNotFound) {
				return nil, entity.ValidationErrorf("embedding_model %q 不存在", emb)
			}
			return nil, err
		}
	}

	next := entity.LLMSettings{
		TimeoutSeconds:      in.TimeoutSeconds,
		EmbeddingModel:      emb,
		RecallMinSimilarity: sim,
		UpdatedAt:           time.Now().Unix(),
	}
	timeoutChanged := next.TimeoutSeconds != prevEff.TimeoutSeconds
	vectorChanged := next.EmbeddingModel != prevEff.EmbeddingModel || next.RecallMinSimilarity != prevEff.RecallMinSimilarity

	if err := s.store.UpsertLLMSettings(ctx, next); err != nil {
		return nil, err
	}

	reloaded := false
	if timeoutChanged && s.reloader != nil {
		active, actErr := s.store.GetActiveAgent(ctx)
		if actErr != nil && !errors.Is(actErr, entity.ErrNotFound) {
			if hadPrev {
				_ = s.store.UpsertLLMSettings(ctx, *prev)
			}
			return nil, actErr
		}
		if active != nil && !s.isRestartPending(s.resolveRuntimePlatform(ctx), *active) {
			if err := s.reloader.ReloadActiveAgent(ctx); err != nil {
				if hadPrev {
					_ = s.store.UpsertLLMSettings(ctx, *prev)
				}
				return nil, entity.ValidationErrorf("热重载全局超时配置失败，已回滚配置: %s", sanitizeSecrets(err.Error()))
			}
			reloaded = true
		}
	}

	s.audit(ctx, by, "llm_settings", "global")

	return &entity.LLMSettingsUpdateResult{
		Settings:        s.buildLLMSettingsView(next),
		Reloaded:        reloaded,
		RestartRequired: vectorChanged,
	}, nil
}

// ──────────────────────────── agents ────────────────────────────

// ListAgents 列出全部 Agent 聚合视图及当前活跃/运行平台信息（单条 LEFT JOIN 查询）。
func (s *Service) ListAgents(ctx context.Context) (*entity.AgentList, error) {
	items, err := s.store.ListAgents(ctx)
	if err != nil {
		return nil, err
	}
	rt := s.resolveRuntimePlatform(ctx)
	views := make([]entity.AgentProfileView, 0, len(items))
	activeAgent := ""
	for _, ap := range items {
		if ap.IsActive {
			activeAgent = ap.Name
		}
		views = append(views, s.toAgentProfileView(ap, rt))
	}
	return &entity.AgentList{
		Items:           views,
		ActiveAgent:     activeAgent,
		RuntimePlatform: rt,
	}, nil
}

// GetAgent 查询指定 Agent 聚合视图；不存在返回 ErrNotFound（4041）。
func (s *Service) GetAgent(ctx context.Context, name string) (*entity.AgentProfileView, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, entity.ValidationErrorf("agent 名称不能为空")
	}
	ap, err := s.store.GetAgent(ctx, name)
	if err != nil {
		return nil, err
	}
	view := s.toAgentProfileView(*ap, s.resolveRuntimePlatform(ctx))
	return &view, nil
}

// CreateAgent 新增非活跃 Agent（单事务写入 agents + persona + agent_platform）。
func (s *Service) CreateAgent(ctx context.Context, by string, in entity.AgentProfile) (*entity.AgentProfileView, error) {
	norm, err := s.validateAndNormalizeAgent(ctx, in, true)
	if err != nil {
		return nil, err
	}
	norm.IsActive = false

	if err := s.store.CreateAgent(ctx, norm); err != nil {
		return nil, err
	}
	s.audit(ctx, by, "agent", norm.Name)

	created, err := s.store.GetAgent(ctx, norm.Name)
	if err != nil {
		view := s.toAgentProfileView(norm, s.resolveRuntimePlatform(ctx))
		return &view, nil
	}
	view := s.toAgentProfileView(*created, s.resolveRuntimePlatform(ctx))
	return &view, nil
}

// UpdateAgent 一站式更新 Agent 配置、人设与平台绑定；若目标为当前活跃 Agent 且仍在同一运行平台，
// 自动触发热重载（先验构造失败则回滚数据库记录）。
func (s *Service) UpdateAgent(ctx context.Context, by string, in entity.AgentProfile) (*entity.AgentMutationResult, error) {
	name := strings.TrimSpace(in.Name)
	if err := validateAgentName(name); err != nil {
		return nil, err
	}
	existing, err := s.store.GetAgent(ctx, name)
	if err != nil {
		return nil, err
	}

	norm, err := s.validateAndNormalizeAgent(ctx, in, false)
	if err != nil {
		return nil, err
	}
	norm.IsActive = existing.IsActive
	norm.CreatedAt = existing.CreatedAt

	updRes, err := s.store.UpdateAgent(ctx, norm)
	if err != nil {
		return nil, err
	}

	rt := s.resolveRuntimePlatform(ctx)
	reloaded := false
	restartRequired := false
	if updRes.Agent.IsActive {
		if rt != "" {
			restartRequired = updRes.Agent.Platform != rt
		} else {
			restartRequired = updRes.PlatformChanged
		}
		if !restartRequired && s.reloader != nil {
			if err := s.reloader.ReloadActiveAgent(ctx); err != nil {
				_, _ = s.store.UpdateAgent(ctx, *existing)
				return nil, entity.ValidationErrorf("热重载 Agent 失败，已回滚配置: %s", sanitizeSecrets(err.Error()))
			}
			reloaded = true
		}
	}

	s.audit(ctx, by, "agent", name)

	return &entity.AgentMutationResult{
		Agent:            s.toAgentProfileView(updRes.Agent, rt),
		Reloaded:         reloaded,
		ClearedSchedules: updRes.ClearedSchedules,
		RestartRequired:  restartRequired,
	}, nil
}

// ActivateAgent 切换当前全局唯一活跃 Agent：
// 同平台即时热重载生效（restart_required=false），热重载失败自动回滚到原活跃 Agent；
// 跨平台清理未执行定时计划并返回 restart_required=true。
func (s *Service) ActivateAgent(ctx context.Context, by, name string) (*entity.AgentMutationResult, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, entity.ValidationErrorf("agent 名称不能为空")
	}
	target, err := s.store.GetAgent(ctx, name)
	if err != nil {
		return nil, err
	}
	if err := s.validateAgentActivationReadiness(ctx, *target); err != nil {
		return nil, err
	}

	actRes, err := s.store.ActivateAgent(ctx, name)
	if err != nil {
		return nil, err
	}

	rt := s.resolveRuntimePlatform(ctx)
	reloaded := false
	restartRequired := false
	if rt != "" {
		restartRequired = actRes.Agent.Platform != rt
	} else {
		restartRequired = actRes.PlatformChanged
	}

	if !restartRequired && s.reloader != nil {
		if err := s.reloader.ReloadActiveAgent(ctx); err != nil {
			if actRes.PrevActiveAgent != "" && actRes.PrevActiveAgent != actRes.Agent.Name {
				_, _ = s.store.ActivateAgent(ctx, actRes.PrevActiveAgent)
			}
			return nil, entity.ValidationErrorf("热切换 Agent 失败，已回滚激活状态: %s", sanitizeSecrets(err.Error()))
		}
		reloaded = true
	}

	s.audit(ctx, by, "agent_activate", name)

	return &entity.AgentMutationResult{
		Agent:            s.toAgentProfileView(actRes.Agent, rt),
		Reloaded:         reloaded,
		ClearedSchedules: actRes.ClearedSchedules,
		RestartRequired:  restartRequired,
	}, nil
}

// DeleteAgent 删除指定非活跃 Agent；当前生效 Agent 禁删并返回 ConflictError（4091）。
func (s *Service) DeleteAgent(ctx context.Context, by, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return entity.ValidationErrorf("agent 名称不能为空")
	}
	if err := s.store.DeleteAgent(ctx, name); err != nil {
		return err
	}
	s.audit(ctx, by, "agent", name)
	return nil
}

// ──────────────────────────── 校验、脱敏与运行态辅助 ────────────────────────────

func validateAndNormalizeLLMModel(in entity.LLMModel) (entity.LLMModel, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return entity.LLMModel{}, entity.ValidationErrorf("模型名称不能为空")
	}
	if utf8.RuneCountInString(name) > maxModelNameLen {
		return entity.LLMModel{}, entity.ValidationErrorf("模型名称不能超过 %d 字符", maxModelNameLen)
	}
	if strings.ContainsAny(name, " \t\r\n/") {
		return entity.LLMModel{}, entity.ValidationErrorf("模型名称不能包含空白或 '/'")
	}

	provider := strings.TrimSpace(in.Provider)
	if provider == "" {
		provider = config.DefaultLLMProvider
	}
	if provider != config.DefaultLLMProvider {
		return entity.LLMModel{}, entity.ValidationErrorf("不支持的 provider %q（当前仅支持 %s）", provider, config.DefaultLLMProvider)
	}

	baseURL := strings.TrimSpace(in.BaseURL)
	if baseURL != "" && !isValidHTTPURL(baseURL) {
		return entity.LLMModel{}, entity.ValidationErrorf("base_url 非法（需为 http:// 或 https:// 地址且不含空白）")
	}

	modelID := strings.TrimSpace(in.Model)
	if modelID == "" {
		return entity.LLMModel{}, entity.ValidationErrorf("model 不能为空")
	}
	if utf8.RuneCountInString(modelID) > maxModelIDLen {
		return entity.LLMModel{}, entity.ValidationErrorf("model 不能超过 %d 字符", maxModelIDLen)
	}

	var temp *float64
	if in.Temperature != nil {
		v := *in.Temperature
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 2 {
			return entity.LLMModel{}, entity.ValidationErrorf("temperature 必须在 [0, 2] 之间")
		}
		temp = &v
	}

	if in.MaxTokens < 0 {
		return entity.LLMModel{}, entity.ValidationErrorf("max_tokens 不能为负数")
	}

	return entity.LLMModel{
		Name:        name,
		Provider:    provider,
		BaseURL:     baseURL,
		APIKey:      strings.TrimSpace(in.APIKey),
		Model:       modelID,
		Temperature: temp,
		MaxTokens:   in.MaxTokens,
		UpdatedAt:   in.UpdatedAt,
	}, nil
}

func validateAgentName(name string) error {
	if name == "" {
		return entity.ValidationErrorf("agent 名称不能为空")
	}
	if utf8.RuneCountInString(name) > maxAgentNameLen {
		return entity.ValidationErrorf("agent 名称不能超过 %d 字符", maxAgentNameLen)
	}
	if strings.ContainsAny(name, "/\r\n\t") {
		return entity.ValidationErrorf("agent 名称不能包含 '/' 或控制空白")
	}
	return nil
}

func (s *Service) validateAndNormalizeAgent(ctx context.Context, in entity.AgentProfile, isCreate bool) (entity.AgentProfile, error) {
	name := strings.TrimSpace(in.Name)
	if err := validateAgentName(name); err != nil {
		return entity.AgentProfile{}, err
	}

	displayName := strings.TrimSpace(in.DisplayName)
	if displayName == "" {
		displayName = name
	}
	if utf8.RuneCountInString(displayName) > maxAgentNameLen {
		return entity.AgentProfile{}, entity.ValidationErrorf("display_name 不能超过 %d 字符", maxAgentNameLen)
	}

	desc := strings.TrimSpace(in.Description)
	if utf8.RuneCountInString(desc) > maxAgentDescLen {
		return entity.AgentProfile{}, entity.ValidationErrorf("description 不能超过 %d 字符", maxAgentDescLen)
	}

	sysPrompt := in.SystemPrompt
	if strings.TrimSpace(sysPrompt) == "" {
		if isCreate {
			sysPrompt = config.DefaultSystemPrompt
		} else {
			return entity.AgentProfile{}, entity.ValidationErrorf("system_prompt 不能为空")
		}
	}
	if utf8.RuneCountInString(sysPrompt) > maxSystemPromptLen {
		return entity.AgentProfile{}, entity.ValidationErrorf("system_prompt 超过上限 %d 字符", maxSystemPromptLen)
	}

	platform := strings.TrimSpace(in.Platform)
	if platform == "" {
		if isCreate {
			platform = entity.PlatformOneBot
		} else {
			return entity.AgentProfile{}, entity.ValidationErrorf("platform 不能为空")
		}
	}
	if !entity.IsSupportedPlatform(platform) {
		return entity.AgentProfile{}, entity.ValidationErrorf("不支持的平台 %q（仅允许 %s）", platform, strings.Join(entity.SupportedPlatforms(), " 或 "))
	}

	chatModel := strings.TrimSpace(in.ChatModel)
	if chatModel == "" {
		return entity.AgentProfile{}, entity.ValidationErrorf("chat_model 不能为空")
	}
	if _, err := s.store.GetLLMModel(ctx, chatModel); err != nil {
		if errors.Is(err, entity.ErrNotFound) {
			return entity.AgentProfile{}, entity.ValidationErrorf("chat_model %q 不存在", chatModel)
		}
		return entity.AgentProfile{}, err
	}

	visionModel := strings.TrimSpace(in.VisionModel)
	if visionModel != "" {
		if _, err := s.store.GetLLMModel(ctx, visionModel); err != nil {
			if errors.Is(err, entity.ErrNotFound) {
				return entity.AgentProfile{}, entity.ValidationErrorf("vision_model %q 不存在", visionModel)
			}
			return entity.AgentProfile{}, err
		}
	}

	var temp *float64
	if in.Temperature != nil {
		v := *in.Temperature
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 2 {
			return entity.AgentProfile{}, entity.ValidationErrorf("temperature 必须在 [0, 2] 之间")
		}
		temp = &v
	}
	if in.MaxTokens < 0 {
		return entity.AgentProfile{}, entity.ValidationErrorf("max_tokens 不能为负数")
	}

	tools, err := s.validateAndDedupTools(in.ToolsEnabled)
	if err != nil {
		return entity.AgentProfile{}, err
	}

	if in.Prompt.FactsPerMember < 0 || in.Prompt.JargonCap < 0 ||
		in.Prompt.DescribeRecentRounds < 0 || in.Prompt.DescribePerTurnCap < 0 {
		return entity.AgentProfile{}, entity.ValidationErrorf("prompt 注入预算参数不能为负数")
	}

	return entity.AgentProfile{
		Name:         name,
		DisplayName:  displayName,
		Description:  desc,
		SystemPrompt: sysPrompt,
		Platform:     platform,
		ChatModel:    chatModel,
		VisionModel:  visionModel,
		Temperature:  temp,
		MaxTokens:    in.MaxTokens,
		ToolsEnabled: tools,
		Prompt:       in.Prompt,
	}, nil
}

func (s *Service) validateAndDedupTools(tools []string) ([]string, error) {
	allowed := s.effectiveAvailableToolSet()
	out := make([]string, 0, len(tools))
	seen := make(map[string]struct{}, len(tools))
	for _, raw := range tools {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		if _, ok := allowed[name]; !ok {
			return nil, entity.ValidationErrorf("未知工具 %q", name)
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out, nil
}

func (s *Service) validateAgentActivationReadiness(ctx context.Context, target entity.AgentProfile) error {
	chatModel := strings.TrimSpace(target.ChatModel)
	if chatModel == "" {
		models, err := s.store.ListLLMModels(ctx)
		if err != nil {
			return err
		}
		if len(models) == 0 {
			return entity.ValidationErrorf("模型池为空，无法激活 Agent %q", target.Name)
		}
	} else if _, err := s.store.GetLLMModel(ctx, chatModel); err != nil {
		if errors.Is(err, entity.ErrNotFound) {
			return entity.ValidationErrorf("Agent %q 引用的对话模型 %q 不存在", target.Name, chatModel)
		}
		return err
	}

	if visionModel := strings.TrimSpace(target.VisionModel); visionModel != "" {
		if _, err := s.store.GetLLMModel(ctx, visionModel); err != nil {
			if errors.Is(err, entity.ErrNotFound) {
				return entity.ValidationErrorf("Agent %q 引用的视觉模型 %q 不存在", target.Name, visionModel)
			}
			return err
		}
	}

	if _, err := s.validateAndDedupTools(target.ToolsEnabled); err != nil {
		return err
	}
	return nil
}

func (s *Service) buildLLMModelView(m entity.LLMModel) entity.LLMModelView {
	envKey, _ := config.LookupModelAPIKeyEnv(m.Name, func(k string) string { return s.lookupEnv(k) })
	envOverridden := strings.TrimSpace(envKey) != ""
	effectiveKey := strings.TrimSpace(m.APIKey)
	if envOverridden {
		effectiveKey = strings.TrimSpace(envKey)
	}
	return entity.LLMModelView{
		Name:          m.Name,
		Provider:      m.Provider,
		BaseURL:       m.BaseURL,
		Model:         m.Model,
		APIKeySet:     effectiveKey != "",
		APIKeyMasked:  maskSecret(effectiveKey),
		EnvOverridden: envOverridden,
		Temperature:   copyFloatPtr(m.Temperature),
		MaxTokens:     m.MaxTokens,
		UpdatedAt:     m.UpdatedAt,
	}
}

func (s *Service) buildLLMSettingsView(st entity.LLMSettings) entity.LLMSettingsView {
	return entity.LLMSettingsView{
		TimeoutSeconds:      st.TimeoutSeconds,
		EmbeddingModel:      st.EmbeddingModel,
		RecallMinSimilarity: st.RecallMinSimilarity,
		UpdatedAt:           st.UpdatedAt,
		AvailableTools:      s.effectiveAvailableTools(),
	}
}

func (s *Service) loadEffectiveLLMSettings(ctx context.Context) (entity.LLMSettings, error) {
	st, err := s.store.GetLLMSettings(ctx)
	if err == nil {
		return *st, nil
	}
	if !errors.Is(err, entity.ErrNotFound) {
		return entity.LLMSettings{}, err
	}
	return entity.LLMSettings{
		TimeoutSeconds:      config.DefaultLLMTimeoutSeconds,
		RecallMinSimilarity: entity.DefaultRecallMinSimilarity,
	}, nil
}

func (s *Service) toAgentProfileView(ap entity.AgentProfile, runtimePlatform string) entity.AgentProfileView {
	tools := make([]string, len(ap.ToolsEnabled))
	copy(tools, ap.ToolsEnabled)
	return entity.AgentProfileView{
		Name:           ap.Name,
		DisplayName:    ap.DisplayName,
		Description:    ap.Description,
		SystemPrompt:   ap.SystemPrompt,
		IsActive:       ap.IsActive,
		Platform:       ap.Platform,
		ActivePlatform: ap.ActivePlatform,
		RestartPending: s.isRestartPending(runtimePlatform, ap),
		ChatModel:      ap.ChatModel,
		VisionModel:    ap.VisionModel,
		Temperature:    copyFloatPtr(ap.Temperature),
		MaxTokens:      ap.MaxTokens,
		ToolsEnabled:   tools,
		Prompt:         ap.Prompt,
		CreatedAt:      ap.CreatedAt,
		UpdatedAt:      ap.UpdatedAt,
	}
}

func (s *Service) resolveRuntimePlatform(ctx context.Context) string {
	if s.runtimePlatform != "" {
		return s.runtimePlatform
	}
	bindings, err := s.store.ListAgentPlatforms(ctx)
	if err != nil {
		return ""
	}
	for _, b := range bindings {
		if ap := strings.TrimSpace(b.ActivePlatform); ap != "" {
			return ap
		}
	}
	return ""
}

func (s *Service) isRestartPending(runtimePlatform string, ap entity.AgentProfile) bool {
	if !ap.IsActive {
		return false
	}
	if runtimePlatform != "" {
		return ap.Platform != runtimePlatform
	}
	if ap.ActivePlatform != "" {
		return ap.Platform != ap.ActivePlatform
	}
	return false
}

func (s *Service) isModelUsedByRunningAgent(ctx context.Context, modelName string) (bool, error) {
	active, err := s.store.GetActiveAgent(ctx)
	if errors.Is(err, entity.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if s.isRestartPending(s.resolveRuntimePlatform(ctx), *active) {
		return false, nil
	}
	if active.ChatModel == modelName || active.VisionModel == modelName {
		return true, nil
	}
	if strings.TrimSpace(active.ChatModel) == "" {
		models, err := s.store.ListLLMModels(ctx)
		if err != nil {
			return false, err
		}
		if len(models) > 0 && models[0].Name == modelName {
			return true, nil
		}
	}
	return false, nil
}

func (s *Service) isEmbeddingEndpointChanged(ctx context.Context, prev, next entity.LLMModel) (bool, error) {
	st, err := s.store.GetLLMSettings(ctx)
	if errors.Is(err, entity.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(st.EmbeddingModel) != next.Name {
		return false, nil
	}
	return prev.Provider != next.Provider ||
		prev.BaseURL != next.BaseURL ||
		prev.Model != next.Model ||
		prev.APIKey != next.APIKey, nil
}

func isValidHTTPURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, " \t\r\n") {
		return false
	}
	u, err := url.Parse(trimmed)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func copyFloatPtr(p *float64) *float64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func sanitizeSecrets(msg string, secrets ...string) string {
	out := msg
	for _, sec := range secrets {
		trimmed := strings.TrimSpace(sec)
		if trimmed != "" {
			out = strings.ReplaceAll(out, trimmed, "[REDACTED]")
		}
	}
	return out
}
