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
	active, baseModelCfg, err := seedAndLoadLLMAndAgent(ctx, store, cfg)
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
	visionEntry, ok := baseModelCfg.LLM.VisionEntry()
	if !ok || visionEntry.APIKey != "yaml-vision-key" || visionEntry.MaxTokens != 512 {
		t.Fatalf("视觉模型配置不符: %+v ok=%v", visionEntry, ok)
	}

	// 2. 在 DB 新增模型与第二 Agent 并设为活跃（含专属温度/MaxTokens/工具），
	//    即使 YAML 清空 llm.models，二次启动仍按 DB 活跃 Agent 与模型池装配，
	//    且同时隔离摘要器与视觉模型参数不被对话 Agent 覆盖污染。
	baseChatTemp := 0.15
	if err := store.CreateLLMModel(ctx, entity.LLMModel{
		Name:        "pro-chat",
		Model:       "deepseek-reasoner",
		Temperature: &baseChatTemp,
		MaxTokens:   1024,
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
	t.Setenv("PLUMEBOT_APIKEY_PRO-CHAT", "")
	t.Setenv("PLUMEBOT_APIKEY_PRO_CHAT", "env-pro-posix-key")
	cfg2, err := config.Load(emptyModelsPath)
	if err != nil {
		t.Fatal(err)
	}

	active2, baseModelCfg2, err := seedAndLoadLLMAndAgent(ctx, store, cfg2)
	if err != nil {
		t.Fatalf("纯 DB 托管二次加载失败: %v", err)
	}
	if active2.Name != "BetaAgent" || cfg2.Agent.Name != "BetaAgent" || cfg2.Agent.Description != "推理助手" {
		t.Fatalf("二次加载活跃 Agent 不符: active=%+v cfg.Agent=%+v", active2, cfg2.Agent)
	}
	chat2, ok := cfg2.LLM.ChatEntry()
	if !ok || chat2.Model != "deepseek-reasoner" || chat2.APIKey != "env-pro-posix-key" ||
		chat2.Temperature == nil || *chat2.Temperature != 0.9 || chat2.MaxTokens != 4096 {
		t.Fatalf("对话模型应叠加 Agent 专属参数与 POSIX env 密钥: %+v ok=%v", chat2, ok)
	}
	dbPro, err := store.GetLLMModel(ctx, "pro-chat")
	if err != nil || dbPro.APIKey != "" {
		t.Fatalf("POSIX env 密钥不应落库, 实际: %+v err=%v", dbPro, err)
	}
	baseChat2, ok := baseModelCfg2.LLM.ChatEntry()
	if !ok || baseChat2.Temperature == nil || *baseChat2.Temperature != 0.15 || baseChat2.MaxTokens != 1024 || baseChat2.APIKey != "env-pro-posix-key" {
		t.Fatalf("基础模型配置（供摘要器使用）应保持模型池自身参数不被对话 Agent 覆盖污染: %+v ok=%v", baseChat2, ok)
	}
	if len(cfg2.Tools.Enabled) != 1 || cfg2.Tools.Enabled[0] != "learn_jargon" {
		t.Fatalf("Tools.Enabled 应来自 BetaAgent: %v", cfg2.Tools.Enabled)
	}
	if cfg2.LLM.Prompt.FactsPerMember != 7 || cfg2.LLM.Prompt.DescribePerTurnCap != 4 {
		t.Fatalf("Prompt 预算应来自 BetaAgent: %+v", cfg2.LLM.Prompt)
	}
	vision2, ok := baseModelCfg2.LLM.VisionEntry()
	if !ok || vision2.Temperature == nil || *vision2.Temperature != 0.2 || vision2.MaxTokens != 512 {
		t.Fatalf("视觉模型应保持自身原始参数不被对话 Agent 覆盖污染: %+v ok=%v", vision2, ok)
	}
}

func TestSeedAndLoadRejectsEmptyModelsWithoutPollutingDB(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	emptyPath := filepath.Join(dir, "empty_models.yaml")
	if err := os.WriteFile(emptyPath, []byte("bot:\n  name: PlumeBot\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfgEmpty, err := config.Load(emptyPath)
	if err != nil {
		t.Fatal(err)
	}
	store, err := sqlite.Open(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// 1. 全新空库 + 无 models 启动失败，且绝不污染 DB。
	if _, _, err := seedAndLoadLLMAndAgent(ctx, store, cfgEmpty); err == nil {
		t.Fatal("空库且无任何模型时 seedAndLoadLLMAndAgent 应报错")
	}
	if _, err := store.GetLLMSettings(ctx); err == nil {
		t.Fatal("空模型失败后 llm_settings 不应被半截写入")
	}
	if list, err := store.ListAgents(ctx); err != nil || len(list) != 0 {
		t.Fatalf("空模型失败后 agents 不应被半截写入, 实际: %+v err=%v", list, err)
	}

	// 2. 用户随后补齐 config.yaml 并重启，仍能完整导入自定义配置。
	fullPath := filepath.Join(dir, "full.yaml")
	fullYAML := `bot:
  platform: qqbot
llm:
  models:
    - name: main-chat
      model: deepseek-chat
    - name: main-vision
      model: qwen-vl-plus
  chat_model: main-chat
  vision_model: main-vision
tools:
  enabled: [recall_memory]
agent:
  name: CustomBot
  system_prompt: 补齐后的人设
`
	if err := os.WriteFile(fullPath, []byte(fullYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgFull, err := config.Load(fullPath)
	if err != nil {
		t.Fatal(err)
	}
	active, _, err := seedAndLoadLLMAndAgent(ctx, store, cfgFull)
	if err != nil {
		t.Fatalf("补齐配置后 seedAndLoadLLMAndAgent 应成功: %v", err)
	}
	if active.Name != "CustomBot" || active.SystemPrompt != "补齐后的人设" || active.ChatModel != "main-chat" || active.VisionModel != "main-vision" {
		t.Fatalf("补齐配置后活跃 Agent 不符: %+v", active)
	}
}

func TestBuildSeedFromRawConfigAvoidsAnonymousModelNameCollision(t *testing.T) {
	raw := config.Config{
		LLM: config.LLMConfig{
			Models: []config.LLMModelConfig{
				{Name: "", Model: "m-anon"},
				{Name: "model_1", Model: "m-explicit"},
			},
		},
	}
	seed := buildSeedFromRawConfig(raw)
	if len(seed.Models) != 2 {
		t.Fatalf("匿名模型不应与显式 model_1 碰撞丢弃, 实际: %+v", seed.Models)
	}
	if seed.Models[0].Name != "model_2" || seed.Models[0].Model != "m-anon" ||
		seed.Models[1].Name != "model_1" || seed.Models[1].Model != "m-explicit" {
		t.Fatalf("模型命名避让结果不符: %+v", seed.Models)
	}
}
