package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"plumebot/internal/domain/entity"
)

func TestMigrate009AgentsAndLLM(t *testing.T) {
	ctx := context.Background()

	// 1. 新库执行 009 迁移并记录版本。
	freshDir := t.TempDir()
	s, err := Open(freshDir)
	if err != nil {
		t.Fatalf("打开新库失败: %v", err)
	}
	applied, err := s.appliedMigrations(ctx)
	if err != nil {
		s.Close()
		t.Fatalf("读取已执行迁移失败: %v", err)
	}
	if !applied["009_agents_and_llm.sql"] {
		s.Close()
		t.Fatalf("009_agents_and_llm.sql 应已执行, 实际: %v", applied)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("关闭新库失败: %v", err)
	}

	// 2. 幂等重放 + 表级 CHECK 与 idx_agents_single_active 部分唯一索引强约束。
	s2, err := Open(freshDir)
	if err != nil {
		t.Fatalf("重复打开应幂等: %v", err)
	}
	defer s2.Close()

	for _, badSQL := range []string{
		`INSERT INTO llm_models (name, model) VALUES ('   ', 'm1')`,
		`INSERT INTO llm_models (name, model) VALUES ('chat', '   ')`,
		`INSERT INTO llm_settings (id) VALUES (2)`,
		`INSERT INTO agents (name) VALUES ('  ')`,
		`INSERT INTO agents (name, is_active) VALUES ('a1', 2)`,
	} {
		if _, err := s2.db.ExecContext(ctx, badSQL); err == nil {
			t.Fatalf("非法 SQL 应被表级约束拦截: %s", badSQL)
		}
	}

	// 多个 is_active=0 允许共存，但第二个 is_active=1 必须被 idx_agents_single_active 拦截。
	if _, err := s2.db.ExecContext(ctx, `INSERT INTO agents (name, is_active) VALUES ('a0', 0), ('b0', 0), ('a1', 1)`); err != nil {
		t.Fatalf("插入多非活跃 + 单活跃 Agent 失败: %v", err)
	}
	if _, err := s2.db.ExecContext(ctx, `INSERT INTO agents (name, is_active) VALUES ('b1', 1)`); err == nil {
		t.Fatal("idx_agents_single_active 应禁止同时存在两个 is_active=1 的 Agent")
	}

	// 3. 模拟 001～008 已应用的旧库，Open 后平滑增量执行 009。
	oldDir := t.TempDir()
	oldDBPath := filepath.Join(oldDir, "plumebot.db")
	db, err := sql.Open("sqlite", "file:"+oldDBPath+"?_busy_timeout=5000&_journal_mode=WAL")
	if err != nil {
		t.Fatalf("打开模拟旧库失败: %v", err)
	}
	if _, err := db.ExecContext(ctx, sqlCreateSchemaMigrations); err != nil {
		db.Close()
		t.Fatalf("创建 schema_migrations 失败: %v", err)
	}
	oldVersions := []string{
		"001_initial_schema.sql",
		"002_group_mgmt.sql",
		"003_admin_user.sql",
		"004_memory_recall.sql",
		"005_recall_chunks.sql",
		"006_plugin_schedules.sql",
		"007_agent_platform.sql",
		"008_platform_configs.sql",
	}
	for _, version := range oldVersions {
		source, err := schemaFS.ReadFile("migrations/" + version)
		if err != nil {
			db.Close()
			t.Fatalf("读取旧迁移 %s 失败: %v", version, err)
		}
		if _, err := db.ExecContext(ctx, string(source)); err != nil {
			db.Close()
			t.Fatalf("执行旧迁移 %s 失败: %v", version, err)
		}
		if _, err := db.ExecContext(ctx, `INSERT INTO schema_migrations (version) VALUES (?)`, version); err != nil {
			db.Close()
			t.Fatalf("记录旧迁移 %s 失败: %v", version, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("关闭模拟旧库失败: %v", err)
	}

	upgraded, err := Open(oldDir)
	if err != nil {
		t.Fatalf("旧库升级 Open 失败: %v", err)
	}
	defer upgraded.Close()

	upgradedApplied, err := upgraded.appliedMigrations(ctx)
	if err != nil {
		t.Fatalf("读取升级后迁移版本失败: %v", err)
	}
	if !upgradedApplied["009_agents_and_llm.sql"] {
		t.Fatalf("旧库升级后应记录 009_agents_and_llm.sql, 实际: %v", upgradedApplied)
	}
}

func TestLLMModelsAndSettingsCRUDAndRefGuard(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	// 1. 空库语义：GetLLMModel / GetLLMSettings 返回 ErrNotFound，List 返回非 nil 空切片。
	if _, err := s.GetLLMModel(ctx, "chat"); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("空库 GetLLMModel 应返回 ErrNotFound, 实际 %v", err)
	}
	if _, err := s.GetLLMSettings(ctx); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("空库 GetLLMSettings 应返回 ErrNotFound, 实际 %v", err)
	}
	if list, err := s.ListLLMModels(ctx); err != nil || list == nil || len(list) != 0 {
		t.Fatalf("空库 ListLLMModels 应返回非 nil 空切片, 实际 %#v err=%v", list, err)
	}

	// 2. 创建、重名冲突与 Temperature/MaxTokens 往返。
	temp := 0.75
	if err := s.CreateLLMModel(ctx, entity.LLMModel{
		Name:        "chat",
		BaseURL:     "https://api.deepseek.com/v1",
		APIKey:      "sk-chat",
		Model:       "deepseek-chat",
		Temperature: &temp,
		MaxTokens:   2048,
	}); err != nil {
		t.Fatalf("CreateLLMModel(chat) 失败: %v", err)
	}
	if err := s.CreateLLMModel(ctx, entity.LLMModel{
		Name:  "chat",
		Model: "other",
	}); !errors.Is(err, entity.ErrConflict) {
		t.Fatalf("重名 CreateLLMModel 应返回 ErrConflict, 实际 %v", err)
	}
	for _, extra := range []entity.LLMModel{
		{Name: "vision", Model: "qwen-vl-plus"},
		{Name: "embed", Model: "text-embedding-3-small"},
		{Name: "unused", Model: "unused-model"},
	} {
		if err := s.CreateLLMModel(ctx, extra); err != nil {
			t.Fatalf("CreateLLMModel(%s) 失败: %v", extra.Name, err)
		}
	}

	gotChat, err := s.GetLLMModel(ctx, "chat")
	if err != nil {
		t.Fatalf("GetLLMModel(chat) 失败: %v", err)
	}
	if gotChat.Provider != "openai" || gotChat.Temperature == nil || *gotChat.Temperature != 0.75 || gotChat.MaxTokens != 2048 {
		t.Fatalf("chat 模型字段不符: %+v", gotChat)
	}
	models, err := s.ListLLMModels(ctx)
	if err != nil || len(models) != 4 || models[0].Name != "chat" || models[1].Name != "embed" || models[2].Name != "unused" || models[3].Name != "vision" {
		t.Fatalf("ListLLMModels 应按 name 升序返回 4 项, 实际 %+v err=%v", models, err)
	}

	// 3. LLMSettings 读写往返（含合法 0 值 RecallMinSimilarity 与非法值拦截）。
	if err := s.UpsertLLMSettings(ctx, entity.LLMSettings{
		TimeoutSeconds:      90,
		EmbeddingModel:      "embed",
		RecallMinSimilarity: 0,
	}); err != nil {
		t.Fatalf("UpsertLLMSettings(0.0) 失败: %v", err)
	}
	st, err := s.GetLLMSettings(ctx)
	if err != nil || st.TimeoutSeconds != 90 || st.EmbeddingModel != "embed" || st.RecallMinSimilarity != 0 {
		t.Fatalf("GetLLMSettings 读回不符: %+v err=%v", st, err)
	}
	if err := s.UpsertLLMSettings(ctx, entity.LLMSettings{RecallMinSimilarity: math.NaN()}); err == nil {
		t.Fatal("NaN RecallMinSimilarity 应被拦截")
	}

	// 4. 创建引用 chat 与 vision 的 Agent，检验三处引用删除护栏。
	if err := s.CreateAgent(ctx, entity.AgentProfile{
		Name:        "PlumeBot",
		DisplayName: "羽宝",
		ChatModel:   "chat",
		VisionModel: "vision",
		IsActive:    true,
	}); err != nil {
		t.Fatalf("CreateAgent 失败: %v", err)
	}

	for _, tc := range []struct {
		modelName string
		wantHint  string
	}{
		{"chat", "对话模型"},
		{"vision", "视觉模型"},
		{"embed", "embedding_model"},
	} {
		err := s.DeleteLLMModel(ctx, tc.modelName)
		if !errors.Is(err, entity.ErrConflict) {
			t.Fatalf("删除被引用模型 %q 应返回 ErrConflict, 实际 %v", tc.modelName, err)
		}
		if !strings.Contains(err.Error(), tc.wantHint) {
			t.Fatalf("删除被引用模型 %q 错误应包含 %q, 实际 %q", tc.modelName, tc.wantHint, err.Error())
		}
	}

	// 未被引用模型可删除；不存在模型返回 ErrNotFound。
	if err := s.DeleteLLMModel(ctx, "unused"); err != nil {
		t.Fatalf("删除未引用模型失败: %v", err)
	}
	if err := s.DeleteLLMModel(ctx, "unused"); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("删除不存在模型应返回 ErrNotFound, 实际 %v", err)
	}

	// 解除 embed 引用后可删除。
	if err := s.UpsertLLMSettings(ctx, entity.LLMSettings{
		TimeoutSeconds:      60,
		EmbeddingModel:      "",
		RecallMinSimilarity: 0.45,
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteLLMModel(ctx, "embed"); err != nil {
		t.Fatalf("解除引用后删除 embed 失败: %v", err)
	}

	// 空 chat_model 兜底引用保护：当存在 chat_model="" 的 Agent 时，剩多于 1 个模型可删，剩最后 1 个模型禁删。
	if _, err := s.UpdateAgent(ctx, entity.AgentProfile{
		Name:        "PlumeBot",
		ChatModel:   "",
		VisionModel: "",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.CreateAgent(ctx, entity.AgentProfile{
		Name:      "FallbackChatAgent",
		ChatModel: "",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteLLMModel(ctx, "vision"); err != nil {
		t.Fatalf("存在其他模型且无显式引用时删除 vision 应成功, 实际: %v", err)
	}
	err = s.DeleteLLMModel(ctx, "chat")
	if !errors.Is(err, entity.ErrConflict) || !strings.Contains(err.Error(), "默认首条对话模型兜底") {
		t.Fatalf("剩最后 1 个模型且存在空 chat_model Agent 时应禁删, 实际: %v", err)
	}
}

func TestAgentsLeftJoinAndSingleTxLifecycle(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	temp := 0.6
	if err := s.CreateAgent(ctx, entity.AgentProfile{
		Name:         "Alpha",
		DisplayName:  "阿尔法",
		Description:  "主对话助手",
		SystemPrompt: "你是阿尔法",
		IsActive:     true,
		Platform:     entity.PlatformOneBot,
		ChatModel:    "chat",
		Temperature:  &temp,
		MaxTokens:    1024,
		ToolsEnabled: []string{"recall_memory", "store_fact"},
		Prompt: entity.AgentPromptConfig{
			FactsPerMember:       5,
			JargonCap:            30,
			DescribeRecentRounds: 8,
			DescribePerTurnCap:   12,
		},
		CreatedAt: 1000,
	}); err != nil {
		t.Fatalf("CreateAgent(Alpha) 失败: %v", err)
	}

	// 禁止直接再新增第二个活跃 Agent。
	if err := s.CreateAgent(ctx, entity.AgentProfile{
		Name:     "Beta",
		IsActive: true,
	}); !errors.Is(err, entity.ErrConflict) {
		t.Fatalf("新增第二个活跃 Agent 应返回 ErrConflict, 实际 %v", err)
	}

	if err := s.CreateAgent(ctx, entity.AgentProfile{
		Name:         "Beta",
		DisplayName:  "贝塔",
		SystemPrompt: "你是贝塔",
		IsActive:     false,
		Platform:     entity.PlatformQQBot,
		ChatModel:    "chat",
		ToolsEnabled: []string{"store_fact"},
		CreatedAt:    2000,
	}); err != nil {
		t.Fatalf("CreateAgent(Beta) 失败: %v", err)
	}

	// 单条 LEFT JOIN 验证 persona 与 agent_platform 同步写齐且活跃排首位。
	list, err := s.ListAgents(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("ListAgents 失败: len=%d err=%v", len(list), err)
	}
	if list[0].Name != "Alpha" || !list[0].IsActive || list[0].DisplayName != "阿尔法" || list[0].Platform != entity.PlatformOneBot ||
		list[0].Prompt.FactsPerMember != 5 || len(list[0].ToolsEnabled) != 2 {
		t.Fatalf("list[0] 聚合结果异常: %+v", list[0])
	}
	if list[1].Name != "Beta" || list[1].IsActive || list[1].DisplayName != "贝塔" || list[1].Platform != entity.PlatformQQBot {
		t.Fatalf("list[1] 聚合结果异常: %+v", list[1])
	}

	// 模拟启动期已激活 Alpha 的 onebot 平台，并存在一条定时计划。
	if _, _, err := s.ActivateAgentPlatform(ctx, "Alpha", entity.PlatformOneBot); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertPluginSchedule(ctx, entity.PluginSchedule{
		Plugin: "remind", ID: "ob-1", FireAt: 3000, GroupID: "123456", UserID: "10001", CreatedAt: 1000,
	}, 10, 10); err != nil {
		t.Fatal(err)
	}

	// 1. 修改非活跃 Agent Beta 的绑定平台：严禁误清当前活跃 Alpha 的定时计划。
	updInactive, err := s.UpdateAgent(ctx, entity.AgentProfile{
		Name:         "Beta",
		DisplayName:  "贝塔改",
		SystemPrompt: "新贝塔人设",
		Platform:     entity.PlatformOneBot,
		ChatModel:    "chat",
	})
	if err != nil {
		t.Fatalf("UpdateAgent(Beta) 失败: %v", err)
	}
	if !updInactive.PlatformChanged || updInactive.ClearedSchedules != 0 {
		t.Fatalf("修改非活跃 Agent 平台不应清理定时计划, 实际 %+v", updInactive)
	}
	rem, _ := s.ListPluginSchedules(ctx)
	if len(rem) != 1 {
		t.Fatalf("非活跃 Agent 改平台后原定时计划应完好保留, 实际 %+v", rem)
	}

	// 2. 同平台激活 Beta（Beta 当前为 onebot，Alpha 运行态为 onebot）：保留定时计划，唯一活跃切换成功。
	actSame, err := s.ActivateAgent(ctx, "Beta")
	if err != nil {
		t.Fatalf("同平台 ActivateAgent(Beta) 失败: %v", err)
	}
	if actSame.PlatformChanged || actSame.ClearedSchedules != 0 || !actSame.Agent.IsActive || actSame.Agent.ActivePlatform != entity.PlatformOneBot {
		t.Fatalf("同平台切换结果不符: %+v", actSame)
	}
	activeNow, err := s.GetActiveAgent(ctx)
	if err != nil || activeNow.Name != "Beta" {
		t.Fatalf("GetActiveAgent 应为 Beta, 实际 %+v err=%v", activeNow, err)
	}
	rem, _ = s.ListPluginSchedules(ctx)
	if len(rem) != 1 {
		t.Fatalf("同平台切换应保留定时计划, 实际 %+v", rem)
	}

	// 3. 将活跃 Agent Beta 经 UpdateAgent 跨平台改绑 qqbot：清理定时计划，但保留 active_platform=onebot 待重启核销。
	updActive, err := s.UpdateAgent(ctx, entity.AgentProfile{
		Name:         "Beta",
		DisplayName:  "贝塔改",
		SystemPrompt: "新贝塔人设",
		Platform:     entity.PlatformQQBot,
		ChatModel:    "chat",
	})
	if err != nil {
		t.Fatalf("活跃 Agent 跨平台 UpdateAgent 失败: %v", err)
	}
	if !updActive.PlatformChanged || updActive.ClearedSchedules != 1 || updActive.Agent.ActivePlatform != entity.PlatformOneBot {
		t.Fatalf("活跃 Agent 跨平台更新结果不符: %+v", updActive)
	}
	rem, _ = s.ListPluginSchedules(ctx)
	if len(rem) != 0 {
		t.Fatalf("跨平台修改后定时计划应清空, 实际 %+v", rem)
	}

	// 4. 模拟重启核销（ActivateAgentPlatform）再跨平台激活 Alpha（onebot）：清理 qqbot 定时计划。
	if _, _, err := s.ActivateAgentPlatform(ctx, "Beta", entity.PlatformQQBot); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertPluginSchedule(ctx, entity.PluginSchedule{
		Plugin: "remind", ID: "qq-1", FireAt: 4000, GroupID: "80000000001", UserID: "80000000002", CreatedAt: 1000,
	}, 10, 10); err != nil {
		t.Fatal(err)
	}
	actCross, err := s.ActivateAgent(ctx, "Alpha")
	if err != nil {
		t.Fatalf("跨平台 ActivateAgent(Alpha) 失败: %v", err)
	}
	if !actCross.PlatformChanged || actCross.ClearedSchedules != 1 || actCross.Agent.ActivePlatform != entity.PlatformQQBot {
		t.Fatalf("跨平台激活结果不符: %+v", actCross)
	}
	rem, _ = s.ListPluginSchedules(ctx)
	if len(rem) != 0 {
		t.Fatalf("跨平台激活后定时计划应清空, 实际 %+v", rem)
	}

	// 5. 禁止删除当前活跃 Agent；非活跃 Agent 删除级联清理三表。
	if err := s.DeleteAgent(ctx, "Alpha"); !errors.Is(err, entity.ErrConflict) {
		t.Fatalf("删除活跃 Agent 应返回 ErrConflict, 实际 %v", err)
	}
	if err := s.DeleteAgent(ctx, "Beta"); err != nil {
		t.Fatalf("删除非活跃 Agent(Beta) 失败: %v", err)
	}
	if _, err := s.GetAgent(ctx, "Beta"); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("Beta 删除后应返回 ErrNotFound, 实际 %v", err)
	}
	if _, err := s.GetPersonaByAgent(ctx, "Beta"); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("Beta 的 persona 应同步级联删除, 实际 %v", err)
	}
	if _, err := s.GetAgentPlatform(ctx, "Beta"); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("Beta 的 agent_platform 应同步级联删除, 实际 %v", err)
	}
}

func TestSeedLLMAndAgentPreservesExistingPersonaAndPlatform(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	// 预置旧版已修改的人设与平台绑定（qqbot）。
	if _, err := s.InsertPersona(ctx, entity.Persona{
		Agent:        "PlumeBot",
		Name:         "自定义羽宝",
		SystemPrompt: "这是用户网页改好的人设",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertAgentPlatform(ctx, entity.AgentPlatform{
		Agent:          "PlumeBot",
		Platform:       entity.PlatformQQBot,
		ActivePlatform: entity.PlatformQQBot,
		UpdatedAt:      1700000000,
	}); err != nil {
		t.Fatal(err)
	}

	seed := entity.LLMAndAgentSeed{
		Models: []entity.LLMModel{
			{Name: "chat", Provider: "openai", Model: "deepseek-chat", APIKey: "raw-yaml-key"},
		},
		Settings: entity.LLMSettings{
			TimeoutSeconds:      60,
			RecallMinSimilarity: 0.45,
		},
		Agent: entity.AgentProfile{
			Name:         "PlumeBot",
			DisplayName:  "PlumeBot",
			SystemPrompt: "YAML 默认人设不应覆盖 DB",
			Platform:     entity.PlatformOneBot, // YAML 为 onebot，不应覆盖 DB qqbot
			ChatModel:    "chat",
			ToolsEnabled: []string{"recall_memory"},
		},
	}

	res, err := s.SeedLLMAndAgentIfEmpty(ctx, seed)
	if err != nil {
		t.Fatalf("SeedLLMAndAgentIfEmpty 失败: %v", err)
	}
	if res.SeededModels != 1 || !res.SeededSettings || !res.SeededAgent {
		t.Fatalf("首次 Seed 统计不符: %+v", res)
	}

	got, err := s.GetActiveAgent(ctx)
	if err != nil {
		t.Fatalf("GetActiveAgent 失败: %v", err)
	}
	if got.DisplayName != "自定义羽宝" || got.SystemPrompt != "这是用户网页改好的人设" {
		t.Fatalf("老库已有 persona 被意外覆盖: %+v", got)
	}
	if got.Platform != entity.PlatformQQBot || got.ActivePlatform != entity.PlatformQQBot {
		t.Fatalf("老库已有 agent_platform 被意外覆盖: %+v", got)
	}

	// 二次调用完全幂等。
	res2, err := s.SeedLLMAndAgentIfEmpty(ctx, seed)
	if err != nil {
		t.Fatalf("二次 Seed 失败: %v", err)
	}
	if res2.SeededModels != 0 || res2.SeededSettings || res2.SeededAgent {
		t.Fatalf("非空表二次 Seed 应全部跳过, 实际: %+v", res2)
	}
}

func TestSeedLLMAndAgentSkipsEmptyModelsAndActivateEmptyName(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer s.Close()
	ctx := context.Background()

	// 1. ActivateAgent 空名称应返回 ErrNotFound（与其他接口哨兵对齐）。
	for _, blank := range []string{"", "   "} {
		if _, err := s.ActivateAgent(ctx, blank); !errors.Is(err, entity.ErrNotFound) {
			t.Fatalf("ActivateAgent(%q) 应返回 ErrNotFound, 实际 %v", blank, err)
		}
	}

	// 2. 空库 + 空 Models 时，Seed 不应提前写入半成品 settings/agents/persona/agent_platform。
	resEmpty, err := s.SeedLLMAndAgentIfEmpty(ctx, entity.LLMAndAgentSeed{
		Models:   nil,
		Settings: entity.LLMSettings{TimeoutSeconds: 60, RecallMinSimilarity: 0.45},
		Agent: entity.AgentProfile{
			Name:         "CustomAgent",
			SystemPrompt: "自定义人设",
			Platform:     entity.PlatformQQBot,
		},
	})
	if err != nil {
		t.Fatalf("空模型 Seed 不应返回错误: %v", err)
	}
	if resEmpty.SeededModels != 0 || resEmpty.SeededSettings || resEmpty.SeededAgent {
		t.Fatalf("空模型 Seed 统计应全零, 实际: %+v", resEmpty)
	}
	if _, err := s.GetLLMSettings(ctx); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("空模型 Seed 后 llm_settings 应仍为空, 实际 %v", err)
	}
	if list, err := s.ListAgents(ctx); err != nil || len(list) != 0 {
		t.Fatalf("空模型 Seed 后 agents 应仍为空, 实际 %+v err=%v", list, err)
	}
	if _, err := s.GetPersonaByAgent(ctx, "CustomAgent"); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("空模型 Seed 后 persona 应仍为空, 实际 %v", err)
	}
	if _, err := s.GetAgentPlatform(ctx, "CustomAgent"); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("空模型 Seed 后 agent_platform 应仍为空, 实际 %v", err)
	}

	// 3. 补齐有效模型后再次 Seed，应完整导入全套配置。
	resFull, err := s.SeedLLMAndAgentIfEmpty(ctx, entity.LLMAndAgentSeed{
		Models:   []entity.LLMModel{{Name: "chat", Model: "deepseek-chat"}},
		Settings: entity.LLMSettings{TimeoutSeconds: 90, RecallMinSimilarity: 0.55},
		Agent: entity.AgentProfile{
			Name:         "CustomAgent",
			SystemPrompt: "自定义人设",
			Platform:     entity.PlatformQQBot,
			ChatModel:    "chat",
		},
	})
	if err != nil {
		t.Fatalf("补全模型后 Seed 失败: %v", err)
	}
	if resFull.SeededModels != 1 || !resFull.SeededSettings || !resFull.SeededAgent {
		t.Fatalf("补全模型后 Seed 统计不符: %+v", resFull)
	}
	got, err := s.GetActiveAgent(ctx)
	if err != nil || got.Name != "CustomAgent" || got.SystemPrompt != "自定义人设" || got.Platform != entity.PlatformQQBot {
		t.Fatalf("补全模型后活跃 Agent 不符: %+v err=%v", got, err)
	}
}
