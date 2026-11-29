package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"plumebot/internal/domain/entity"
	"plumebot/internal/infra/sqlite"
	"plumebot/pkg/config"
)

func TestSeedAndLoadLLMAndAgentEnvIsolationAndDBOverride(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	yamlContent := `bot:
  name: PlumeBot
  platform: onebot
llm:
  timeout_seconds: 45
  models:
    - name: chat
      provider: openai
      base_url: https://api.deepseek.com/v1
      api_key: yaml-chat-key
      model: deepseek-chat
      temperature: 0.5
    - name: vision
      provider: openai
      base_url: https://api.vision.com/v1
      api_key: yaml-vision-key
      model: qwen-vl-plus
      temperature: 0.2
      max_tokens: 512
  chat_model: chat
  vision_model: vision
  embedding_model: ""
  recall_min_similarity: 0.65
  prompt:
    facts_per_member: 4
    jargon_cap: 25
    describe_recent_rounds: 6
    describe_per_turn_cap: 8
tools:
  enabled: [store_fact, recall_memory]
agent:
  name: AlphaAgent
  description: 初始助手
  system_prompt: 初始人设
`
	if err := os.WriteFile(cfgPath, []byte(yamlContent), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv(config.ModelAPIKeyEnvVar("chat"), "env-secret-chat-key")
	t.Setenv(config.ModelAPIKeyEnvVar("vision"), "")

	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}

	store, err := sqlite.Open(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// 1. 首启 Seed：DB 保存 YAML 原始密钥，运行期内存叠加环境变量。
	active, visionCfg, err := seedAndLoadLLMAndAgent(ctx, store, cfg)
	if err != nil {
		t.Fatalf("seedAndLoadLLMAndAgent 失败: %v", err)
	}
	if active.Name != "AlphaAgent" || !active.IsActive {
		t.Fatalf("活跃 Agent 不符: %+v", active)
	}
	dbChat, err := store.GetLLMModel(ctx, "chat")
	if err != nil || dbChat.APIKey != "yaml-chat-key" {
		t.Fatalf("DB 模型密钥绝不能写入环境变量覆盖值, 实际: %+v err=%v", dbChat, err)
	}
	chatEntry, ok := cfg.LLM.ChatEntry()
	if !ok || chatEntry.APIKey != "env-secret-chat-key" {
		t.Fatalf("内存运行态 chat api_key 应叠加环境变量, 实际: %+v ok=%v", chatEntry, ok)
	}
	visionEntry, ok := visionCfg.LLM.VisionEntry()
	if !ok || visionEntry.APIKey != "yaml-vision-key" || visionEntry.MaxTokens != 512 {
		t.Fatalf("视觉模型配置不符: %+v ok=%v", visionEntry, ok)
	}

	// 2. 在 DB 新增模型与第二 Agent 并设为活跃（含专属温度/MaxTokens/工具），
	//    即使 YAML 清空 llm.models，二次启动仍按 DB 活跃 Agent 与模型池装配，且不污染视觉模型参数。
	if err := store.CreateLLMModel(ctx, entity.LLMModel{
		Name:  "pro-chat",
		Model: "deepseek-reasoner",
	}); err != nil {
		t.Fatal(err)
	}
	agentTemp := 0.9
	if err := store.CreateAgent(ctx, entity.AgentProfile{
		Name:         "BetaAgent",
		DisplayName:  "贝塔",
		Description:  "推理助手",
		SystemPrompt: "你是贝塔",
		Platform:     entity.PlatformQQBot,
		ChatModel:    "pro-chat",
		VisionModel:  "vision",
		Temperature:  &agentTemp,
		MaxTokens:    4096,
		ToolsEnabled: []string{"learn_jargon"},
		Prompt: entity.AgentPromptConfig{
			FactsPerMember:       7,
			JargonCap:            15,
			DescribeRecentRounds: 3,
			DescribePerTurnCap:   4,
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ActivateAgent(ctx, "BetaAgent"); err != nil {
		t.Fatal(err)
	}

	emptyModelsPath := filepath.Join(dir, "config_db_only.yaml")
	if err := os.WriteFile(emptyModelsPath, []byte("bot:\n  name: PlumeBot\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(config.ModelAPIKeyEnvVar("pro-chat"), "env-pro-key")
	cfg2, err := config.Load(emptyModelsPath)
	if err != nil {
		t.Fatal(err)
	}

	active2, visionCfg2, err := seedAndLoadLLMAndAgent(ctx, store, cfg2)
	if err != nil {
		t.Fatalf("纯 DB 托管二次加载失败: %v", err)
	}
	if active2.Name != "BetaAgent" || cfg2.Agent.Name != "BetaAgent" || cfg2.Agent.Description != "推理助手" {
		t.Fatalf("二次加载活跃 Agent 不符: active=%+v cfg.Agent=%+v", active2, cfg2.Agent)
	}
	chat2, ok := cfg2.LLM.ChatEntry()
	if !ok || chat2.Model != "deepseek-reasoner" || chat2.APIKey != "env-pro-key" ||
		chat2.Temperature == nil || *chat2.Temperature != 0.9 || chat2.MaxTokens != 4096 {
		t.Fatalf("对话模型应叠加 Agent 专属参数与 env 密钥: %+v ok=%v", chat2, ok)
	}
	if len(cfg2.Tools.Enabled) != 1 || cfg2.Tools.Enabled[0] != "learn_jargon" {
		t.Fatalf("Tools.Enabled 应来自 BetaAgent: %v", cfg2.Tools.Enabled)
	}
	if cfg2.LLM.Prompt.FactsPerMember != 7 || cfg2.LLM.Prompt.DescribePerTurnCap != 4 {
		t.Fatalf("Prompt 预算应来自 BetaAgent: %+v", cfg2.LLM.Prompt)
	}
	vision2, ok := visionCfg2.LLM.VisionEntry()
	if !ok || vision2.Temperature == nil || *vision2.Temperature != 0.2 || vision2.MaxTokens != 512 {
		t.Fatalf("视觉模型应保持自身原始参数不被对话 Agent 覆盖污染: %+v ok=%v", vision2, ok)
	}
}
