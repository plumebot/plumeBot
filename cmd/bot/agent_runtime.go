package main

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/config"
	"plumebot/pkg/logger"
)

// buildSeedFromRawConfig 从未叠加环境变量的原始 config.yaml 快照构建首启数据库种子，
// 确保 PLUMEBOT_APIKEY_* 等环境变量覆盖密钥绝不会写入 SQLite。
func buildSeedFromRawConfig(raw config.Config) entity.LLMAndAgentSeed {
	reservedNames := make(map[string]struct{}, len(raw.LLM.Models))
	for _, m := range raw.LLM.Models {
		if strings.TrimSpace(m.Model) == "" {
			continue
		}
		if name := strings.TrimSpace(m.Name); name != "" {
			reservedNames[name] = struct{}{}
		}
	}

	models := make([]entity.LLMModel, 0, len(raw.LLM.Models))
	usedNames := make(map[string]struct{}, len(raw.LLM.Models))
	autoIdx := 1
	for _, m := range raw.LLM.Models {
		modelID := strings.TrimSpace(m.Model)
		if modelID == "" {
			continue
		}
		name := strings.TrimSpace(m.Name)
		if name == "" {
			for {
				cand := fmt.Sprintf("model_%d", autoIdx)
				autoIdx++
				if _, res := reservedNames[cand]; res {
					continue
				}
				if _, used := usedNames[cand]; used {
					continue
				}
				name = cand
				break
			}
		} else if _, dup := usedNames[name]; dup {
			continue
		}
		usedNames[name] = struct{}{}

		provider := strings.TrimSpace(m.Provider)
		if provider == "" {
			provider = config.DefaultLLMProvider
		}
		var temp *float64
		if m.Temperature != nil {
			v := *m.Temperature
			temp = &v
		}
		models = append(models, entity.LLMModel{
			Name:        name,
			Provider:    provider,
			BaseURL:     strings.TrimSpace(m.BaseURL),
			APIKey:      strings.TrimSpace(m.APIKey),
			Model:       modelID,
			Temperature: temp,
			MaxTokens:   m.MaxTokens,
		})
	}

	timeout := raw.LLM.TimeoutSeconds
	if timeout <= 0 {
		timeout = config.DefaultLLMTimeoutSeconds
	}
	sim := entity.DefaultRecallMinSimilarity
	if raw.LLM.RecallMinSimilarity != nil &&
		!math.IsNaN(*raw.LLM.RecallMinSimilarity) &&
		!math.IsInf(*raw.LLM.RecallMinSimilarity, 0) &&
		*raw.LLM.RecallMinSimilarity >= -1 &&
		*raw.LLM.RecallMinSimilarity <= 1 {
		sim = *raw.LLM.RecallMinSimilarity
	}
	settings := entity.LLMSettings{
		TimeoutSeconds:      timeout,
		EmbeddingModel:      strings.TrimSpace(raw.LLM.EmbeddingModel),
		RecallMinSimilarity: sim,
	}

	agentName := strings.TrimSpace(raw.Agent.Name)
	if agentName == "" {
		agentName = config.DefaultAgentName
	}
	systemPrompt := raw.Agent.SystemPrompt
	if strings.TrimSpace(systemPrompt) == "" {
		systemPrompt = config.DefaultSystemPrompt
	}
	platform := strings.TrimSpace(raw.Bot.Platform)
	if platform == "" || !entity.IsSupportedPlatform(platform) {
		platform = config.DefaultBotPlatform
	}
	chatModel := strings.TrimSpace(raw.LLM.ChatModel)
	if chatModel == "" && len(models) > 0 {
		chatModel = models[0].Name
	}

	tools := make([]string, 0, len(raw.Tools.Enabled))
	for _, t := range raw.Tools.Enabled {
		if trimmed := strings.TrimSpace(t); trimmed != "" {
			tools = append(tools, trimmed)
		}
	}

	return entity.LLMAndAgentSeed{
		Models:   models,
		Settings: settings,
		Agent: entity.AgentProfile{
			Name:         agentName,
			DisplayName:  agentName,
			Description:  strings.TrimSpace(raw.Agent.Description),
			SystemPrompt: systemPrompt,
			IsActive:     true,
			Platform:     platform,
			ChatModel:    chatModel,
			VisionModel:  strings.TrimSpace(raw.LLM.VisionModel),
			ToolsEnabled: tools,
			Prompt: entity.AgentPromptConfig{
				FactsPerMember:       raw.LLM.Prompt.FactsPerMember,
				JargonCap:            raw.LLM.Prompt.JargonCap,
				DescribeRecentRounds: raw.LLM.Prompt.DescribeRecentRounds,
				DescribePerTurnCap:   raw.LLM.Prompt.DescribePerTurnCap,
			},
		},
	}
}

// seedAndLoadLLMAndAgent 在启动期完成：
//  1. 首次空表从原始 YAML 无感导入模型池、全局设置与默认 Agent（不覆写既有 persona/agent_platform）；
//  2. 读取 DB 模型池、全局设置与当前活跃 Agent；
//  3. 在内存中叠加 PLUMEBOT_APIKEY_* 环境变量并生成生效的运行期配置与基础模型配置（供摘要器与视觉描述器隔离使用）。
func seedAndLoadLLMAndAgent(ctx context.Context, store domain.Storage, cfg *config.Config) (*entity.AgentProfile, config.Config, error) {
	if store == nil || cfg == nil {
		return nil, config.Config{}, errors.New("存储与配置不能为空")
	}

	raw := cfg.RawWithoutEnv()
	seedRes, err := store.SeedLLMAndAgentIfEmpty(ctx, buildSeedFromRawConfig(raw))
	if err != nil {
		return nil, config.Config{}, fmt.Errorf("导入 LLM 与 Agent 初始配置失败: %w", err)
	}
	if seedRes.SeededModels > 0 || seedRes.SeededSettings || seedRes.SeededAgent {
		logger.Info("已从配置文件无感导入 LLM 与 Agent 配置",
			logger.I("models", seedRes.SeededModels),
			logger.B("settings", seedRes.SeededSettings),
			logger.B("agent", seedRes.SeededAgent))
	}

	models, err := store.ListLLMModels(ctx)
	if err != nil {
		return nil, config.Config{}, fmt.Errorf("读取 DB 模型池失败: %w", err)
	}
	if len(models) == 0 {
		return nil, config.Config{}, errors.New("未配置任何可用 LLM 模型，请在 config.yaml 的 llm.models 中补充模型配置后重新启动")
	}

	settingsPtr, err := store.GetLLMSettings(ctx)
	if errors.Is(err, entity.ErrNotFound) {
		def := entity.LLMSettings{
			TimeoutSeconds:      config.DefaultLLMTimeoutSeconds,
			RecallMinSimilarity: entity.DefaultRecallMinSimilarity,
		}
		settingsPtr = &def
	} else if err != nil {
		return nil, config.Config{}, fmt.Errorf("读取 DB 全局 LLM 设置失败: %w", err)
	}

	active, err := store.GetActiveAgent(ctx)
	if errors.Is(err, entity.ErrNotFound) {
		list, listErr := store.ListAgents(ctx)
		if listErr != nil {
			return nil, config.Config{}, fmt.Errorf("读取 Agent 列表失败: %w", listErr)
		}
		if len(list) == 0 {
			return nil, config.Config{}, errors.New("数据库中未配置任何可用 Agent，请补充配置后启动")
		}
		res, actErr := store.ActivateAgent(ctx, list[0].Name)
		if actErr != nil {
			return nil, config.Config{}, fmt.Errorf("自动激活兜底 Agent %q 失败: %w", list[0].Name, actErr)
		}
		activeCopy := res.Agent
		active = &activeCopy
		logger.Warn("未找到 is_active=1 的活跃 Agent，已自动激活首个 Agent", logger.S("agent", active.Name))
	} else if err != nil {
		return nil, config.Config{}, fmt.Errorf("读取当前活跃 Agent 失败: %w", err)
	}

	if seedRes.SeededModels == 0 && !seedRes.SeededSettings && !seedRes.SeededAgent {
		logger.Info("LLM 与 Agent 配置来自 DB（修改模型与智能体请使用管理端；config.yaml 仅作首启种子）",
			logger.S("active_agent", active.Name),
			logger.I("models", len(models)))
	}

	effectiveCfg, baseModelCfg := applyRuntimeLLMAndAgent(*cfg, models, *settingsPtr, *active, os.Getenv)
	if chatEntry, ok := effectiveCfg.LLM.ChatEntry(); ok && strings.TrimSpace(chatEntry.APIKey) == "" {
		if rawChat, rawOK := raw.LLM.ChatEntry(); rawOK && strings.TrimSpace(rawChat.APIKey) != "" {
			logger.Warn("当前活跃对话模型在 DB 中的 api_key 为空，config.yaml 中的密钥不会覆盖已有 DB 记录（请通过管理端更新或设置环境变量）",
				logger.S("model", chatEntry.Name),
				logger.S("env", config.SanitizedModelAPIKeyEnvVar(chatEntry.Name)))
		}
	}
	*cfg = effectiveCfg
	return active, baseModelCfg, nil
}

// applyRuntimeLLMAndAgent 将 DB 持久化模型池、全局设置与活跃 Agent 组装为运行期 config.Config，
// 返回主装配配置（含对话模型专属参数覆盖）及基础模型配置（保留模型池自身采样参数，不被对话覆盖污染，供摘要器与视觉描述器使用）。
func applyRuntimeLLMAndAgent(
	base config.Config,
	models []entity.LLMModel,
	settings entity.LLMSettings,
	active entity.AgentProfile,
	envLookup func(string) string,
) (config.Config, config.Config) {
	if envLookup == nil {
		envLookup = os.Getenv
	}

	toConfigModels := func() []config.LLMModelConfig {
		out := make([]config.LLMModelConfig, 0, len(models))
		for _, m := range models {
			apiKey := m.APIKey
			if envKey, _ := config.LookupModelAPIKeyEnv(m.Name, envLookup); envKey != "" {
				apiKey = envKey
			}
			var temp *float64
			if m.Temperature != nil {
				v := *m.Temperature
				temp = &v
			}
			out = append(out, config.LLMModelConfig{
				Name:        m.Name,
				Provider:    m.Provider,
				BaseURL:     m.BaseURL,
				APIKey:      apiKey,
				Model:       m.Model,
				Temperature: temp,
				MaxTokens:   m.MaxTokens,
			})
		}
		return out
	}

	effective := base
	effectiveModels := toConfigModels()
	baseModels := toConfigModels()

	sim := settings.RecallMinSimilarity
	timeout := settings.TimeoutSeconds
	if timeout <= 0 {
		timeout = config.DefaultLLMTimeoutSeconds
	}

	effective.LLM.TimeoutSeconds = timeout
	effective.LLM.Models = effectiveModels
	effective.LLM.ChatModel = active.ChatModel
	effective.LLM.VisionModel = active.VisionModel
	effective.LLM.EmbeddingModel = settings.EmbeddingModel
	effective.LLM.RecallMinSimilarity = &sim
	effective.LLM.Prompt = config.PromptConfig{
		FactsPerMember:       active.Prompt.FactsPerMember,
		JargonCap:            active.Prompt.JargonCap,
		DescribeRecentRounds: active.Prompt.DescribeRecentRounds,
		DescribePerTurnCap:   active.Prompt.DescribePerTurnCap,
	}

	effective.Agent.Name = active.Name
	effective.Agent.Description = active.Description
	effective.Tools.Enabled = append([]string(nil), active.ToolsEnabled...)

	// 仅对当前活跃 Agent 的对话模型条目叠加 Agent 级 Temperature / MaxTokens 覆盖。
	if active.Temperature != nil || active.MaxTokens > 0 {
		if targetIdx := resolveChatModelIndex(effective.LLM.Models, effective.LLM.ChatModel); targetIdx >= 0 {
			if active.Temperature != nil {
				v := *active.Temperature
				effective.LLM.Models[targetIdx].Temperature = &v
			}
			if active.MaxTokens > 0 {
				effective.LLM.Models[targetIdx].MaxTokens = active.MaxTokens
			}
		}
	}

	baseModelCfg := effective
	baseModelCfg.LLM.Models = baseModels
	return effective, baseModelCfg
}

func resolveChatModelIndex(models []config.LLMModelConfig, chatModel string) int {
	if len(models) == 0 {
		return -1
	}
	if chatModel == "" {
		return 0
	}
	for i := range models {
		if models[i].Name == chatModel {
			return i
		}
	}
	return -1
}
