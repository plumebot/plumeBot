package admin

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"plumebot/internal/domain/entity"
	"plumebot/internal/infra/sqlite"
	"plumebot/pkg/config"
	"plumebot/pkg/jwt"
)

type fakeRuntimeReloader struct {
	calls     int
	failNext  bool
	failErr   error
	onReload  func(ctx context.Context) error
}

func (r *fakeRuntimeReloader) ReloadActiveAgent(ctx context.Context) error {
	r.calls++
	if r.failNext {
		if r.failErr != nil {
			return r.failErr
		}
		return errors.New("mock reload failure")
	}
	if r.onReload != nil {
		return r.onReload(ctx)
	}
	return nil
}

func newLLMAdminTestSvc(t *testing.T, envs map[string]string, reloader *fakeRuntimeReloader) (*Service, *sqlite.Storage) {
	t.Helper()
	store, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	opts := []Option{
		WithPlatformDefaults(entity.OneBotPlatformConfig{SelfID: "10001", WsURL: "ws://127.0.0.1:3001"}, entity.QQBotPlatformConfig{}, entity.PlatformOneBot),
		WithEnvLookup(func(k string) string { return envs[k] }),
	}
	if reloader != nil {
		opts = append(opts, WithRuntimeReloader(reloader))
	}
	svc := NewService(store, nil, jwt.NewManager("test-secret", time.Hour), opts...)
	return svc, store
}

func TestLLMModelsCRUDMaskingEnvAndRollback(t *testing.T) {
	ctx := context.Background()
	reloader := &fakeRuntimeReloader{}
	envs := map[string]string{
		"PLUMEBOT_APIKEY_PRO_CHAT": "env-posix-secret-9999",
	}
	svc, store := newLLMAdminTestSvc(t, envs, reloader)

	// 1. 新增模型：校验、脱敏掩码与重名冲突。
	temp := 0.7
	created, err := svc.CreateLLMModel(ctx, "admin", entity.LLMModel{
		Name:        "chat-main",
		Provider:    "openai",
		BaseURL:     "https://api.example.com/v1",
		APIKey:      "sk-chat-secret-1234",
		Model:       "gpt-4o-mini",
		Temperature: &temp,
		MaxTokens:   2048,
	})
	if err != nil {
		t.Fatalf("CreateLLMModel 失败: %v", err)
	}
	if !created.APIKeySet || created.APIKeyMasked != "sk-****1234" || created.EnvOverridden {
		t.Fatalf("新建模型脱敏视图不符: %+v", created)
	}
	if _, err := svc.CreateLLMModel(ctx, "admin", entity.LLMModel{Name: "chat-main", Model: "dup"}); !errors.Is(err, entity.ErrConflict) {
		t.Fatalf("重名模型应返回 ErrConflict, 实际 %v", err)
	}

	// 新增带 POSIX env 覆盖的模型与向量模型。
	if _, err := svc.CreateLLMModel(ctx, "admin", entity.LLMModel{
		Name: "pro-chat", Model: "deepseek-reasoner",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateLLMModel(ctx, "admin", entity.LLMModel{
		Name: "embed", Model: "text-embedding-3-small", APIKey: "sk-embed-123456",
	}); err != nil {
		t.Fatal(err)
	}

	list, err := svc.ListLLMModels(ctx)
	if err != nil || len(list) != 3 {
		t.Fatalf("ListLLMModels 数量不符: %+v err=%v", list, err)
	}
	for _, item := range list {
		if item.Name == "pro-chat" {
			if !item.EnvOverridden || !item.APIKeySet || item.APIKeyMasked != "env****9999" {
				t.Fatalf("POSIX env 覆盖视图不符: %+v", item)
			}
		}
	}

	// 创建活跃 Agent 引用 chat-main；创建全局设置引用 embed。
	if err := store.CreateAgent(ctx, entity.AgentProfile{
		Name:         "PlumeBot",
		SystemPrompt: "人设",
		IsActive:     true,
		Platform:     entity.PlatformOneBot,
		ChatModel:    "chat-main",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertLLMSettings(ctx, entity.LLMSettings{
		TimeoutSeconds: 60, EmbeddingModel: "embed", RecallMinSimilarity: 0.45,
	}); err != nil {
		t.Fatal(err)
	}

	// 2. 更新 chat-main（留空 api_key 保留原值）→ 触发热重载。
	upd, err := svc.UpdateLLMModel(ctx, "admin", entity.LLMModelUpdate{
		Name:      "chat-main",
		Provider:  "openai",
		BaseURL:   "https://api.example.com/v1",
		Model:     "gpt-4o",
		MaxTokens: 4096,
	})
	if err != nil {
		t.Fatalf("UpdateLLMModel 失败: %v", err)
	}
	if !upd.Reloaded || upd.RestartRequired || upd.Model.APIKeyMasked != "sk-****1234" {
		t.Fatalf("更新活跃模型返回不符: %+v", upd)
	}
	if reloader.calls != 1 {
		t.Fatalf("应触发 1 次热重载, 实际 %d", reloader.calls)
	}

	// 3. 热重载失败时自动回滚数据库且绝不泄露密钥。
	reloader.failNext = true
	reloader.failErr = errors.New("upstream failed with sk-new-secret-8888")
	_, err = svc.UpdateLLMModel(ctx, "admin", entity.LLMModelUpdate{
		Name:   "chat-main",
		Model:  "broken-model",
		APIKey: "sk-new-secret-8888",
	})
	reloader.failNext = false
	if err == nil || !isValidation(err) {
		t.Fatalf("热重载失败应返回 ValidationError, 实际 %v", err)
	}
	if strings.Contains(err.Error(), "sk-new-secret-8888") {
		t.Fatalf("报错中不得泄露明文密钥: %v", err)
	}
	rolled, _ := store.GetLLMModel(ctx, "chat-main")
	if rolled.Model != "gpt-4o" || rolled.APIKey != "sk-chat-secret-1234" {
		t.Fatalf("热重载失败后模型应回滚至原值, 实际 %+v", rolled)
	}

	// 4. 更新 embed 端点 → restart_required=true；clear_api_key=true 显式清空；删除被引用模型 → ConflictError。
	updEmb, err := svc.UpdateLLMModel(ctx, "admin", entity.LLMModelUpdate{
		Name:        "embed",
		Model:       "text-embedding-3-large",
		ClearAPIKey: true,
	})
	if err != nil {
		t.Fatalf("UpdateLLMModel(embed) 失败: %v", err)
	}
	if !updEmb.RestartRequired || updEmb.Model.APIKeySet || updEmb.Reloaded {
		t.Fatalf("修改向量模型端点应标 restart_required=true 且已清空密钥: %+v", updEmb)
	}

	if err := svc.DeleteLLMModel(ctx, "admin", "chat-main"); !errors.Is(err, entity.ErrConflict) || !strings.Contains(err.Error(), "PlumeBot") {
		t.Fatalf("删除被引用模型应返回带引用方的 ConflictError, 实际 %v", err)
	}
	if err := svc.DeleteLLMModel(ctx, "admin", "pro-chat"); err != nil {
		t.Fatalf("删除未引用模型失败: %v", err)
	}
}

func TestLLMSettingsAndMultiAgentHotReloadVsRestart(t *testing.T) {
	ctx := context.Background()
	reloader := &fakeRuntimeReloader{}
	svc, store := newLLMAdminTestSvc(t, map[string]string{}, reloader)

	if err := store.CreateLLMModel(ctx, entity.LLMModel{Name: "chat", Model: "m1"}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateLLMModel(ctx, entity.LLMModel{Name: "embed", Model: "emb-1"}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAgent(ctx, entity.AgentProfile{
		Name: "Alpha", SystemPrompt: "人设A", IsActive: true, Platform: entity.PlatformOneBot, ChatModel: "chat",
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ActivateAgentPlatform(ctx, "Alpha", entity.PlatformOneBot); err != nil {
		t.Fatal(err)
	}

	// 1. GetLLMSettings 含 available_tools；改 timeout_seconds 热重载，改向量配置标 restart_required。
	stView, err := svc.GetLLMSettings(ctx)
	if err != nil || len(stView.AvailableTools) != len(defaultAvailableTools()) {
		t.Fatalf("GetLLMSettings 返回不符: %+v err=%v", stView, err)
	}
	stRes1, err := svc.UpdateLLMSettings(ctx, "admin", entity.LLMSettingsUpdate{
		TimeoutSeconds: 90,
	})
	if err != nil || !stRes1.Reloaded || stRes1.RestartRequired {
		t.Fatalf("仅改 timeout_seconds 应热重载且无需重启: %+v err=%v", stRes1, err)
	}

	sim := 0.62
	stRes2, err := svc.UpdateLLMSettings(ctx, "admin", entity.LLMSettingsUpdate{
		TimeoutSeconds:      90,
		EmbeddingModel:      "embed",
		RecallMinSimilarity: &sim,
	})
	if err != nil || stRes2.Reloaded || !stRes2.RestartRequired || stRes2.Settings.EmbeddingModel != "embed" {
		t.Fatalf("改向量配置应标 restart_required=true: %+v err=%v", stRes2, err)
	}

	// 2. 创建同平台 Beta 与跨平台 Gamma。
	if _, err := svc.CreateAgent(ctx, "admin", entity.AgentProfile{
		Name: "Beta", Platform: entity.PlatformOneBot, ChatModel: "chat", ToolsEnabled: []string{"recall_memory", "recall_memory"},
	}); err != nil {
		t.Fatalf("CreateAgent(Beta) 失败: %v", err)
	}
	if _, err := svc.CreateAgent(ctx, "admin", entity.AgentProfile{
		Name: "Gamma", Platform: entity.PlatformQQBot, ChatModel: "chat",
	}); err != nil {
		t.Fatalf("CreateAgent(Gamma) 失败: %v", err)
	}

	// 更新非活跃 Beta：不触发热重载，不需重启。
	updBeta, err := svc.UpdateAgent(ctx, "admin", entity.AgentProfile{
		Name: "Beta", SystemPrompt: "人设B-v2", Platform: entity.PlatformOneBot, ChatModel: "chat",
		ToolsEnabled: []string{"store_fact"},
	})
	if err != nil || updBeta.Reloaded || updBeta.RestartRequired {
		t.Fatalf("更新非活跃 Agent 不应重载或重启: %+v err=%v", updBeta, err)
	}

	// 激活同平台 Beta：即时热重载且无需重启。
	callsBefore := reloader.calls
	actBeta, err := svc.ActivateAgent(ctx, "admin", "Beta")
	if err != nil || !actBeta.Reloaded || actBeta.RestartRequired || actBeta.ClearedSchedules != 0 || reloader.calls != callsBefore+1 {
		t.Fatalf("同平台激活 Beta 结果不符: %+v err=%v", actBeta, err)
	}

	// 激活失败回滚测试（切换回 Alpha 但热重载失败 → 活跃状态仍应回滚为 Beta）。
	reloader.failNext = true
	if _, err := svc.ActivateAgent(ctx, "admin", "Alpha"); !isValidation(err) {
		t.Fatalf("热切换失败应返回 ValidationError, 实际 %v", err)
	}
	reloader.failNext = false
	curActive, _ := store.GetActiveAgent(ctx)
	if curActive.Name != "Beta" {
		t.Fatalf("热切换失败后应回滚回 Beta, 实际 %q", curActive.Name)
	}

	// 3. 跨平台激活 Gamma（onebot -> qqbot）：清定时计划并标 restart_required=true，不调用热重载。
	if err := store.UpsertPluginSchedule(ctx, entity.PluginSchedule{
		Plugin: "remind", ID: "ob-job", FireAt: 4000, GroupID: "123", UserID: "456", CreatedAt: 1000,
	}, 10, 10); err != nil {
		t.Fatal(err)
	}
	callsBefore = reloader.calls
	actGamma, err := svc.ActivateAgent(ctx, "admin", "Gamma")
	if err != nil {
		t.Fatalf("跨平台激活 Gamma 失败: %v", err)
	}
	if actGamma.Reloaded || !actGamma.RestartRequired || actGamma.ClearedSchedules != 1 || !actGamma.Agent.RestartPending || reloader.calls != callsBefore {
		t.Fatalf("跨平台激活 Gamma 结果不符: %+v", actGamma)
	}

	// 活跃 Agent 禁删；非活跃 Alpha 可删。
	if err := svc.DeleteAgent(ctx, "admin", "Gamma"); !errors.Is(err, entity.ErrConflict) {
		t.Fatalf("删除活跃 Agent 应返回 ErrConflict, 实际 %v", err)
	}
	if err := svc.DeleteAgent(ctx, "admin", "Alpha"); err != nil {
		t.Fatalf("删除非活跃 Agent Alpha 失败: %v", err)
	}

	// 校验工具白名单与非法配置。
	if _, err := svc.CreateAgent(ctx, "admin", entity.AgentProfile{
		Name: "BadTool", ChatModel: "chat", ToolsEnabled: []string{"not_registered"},
	}); !isValidation(err) {
		t.Fatalf("未注册工具应校验失败: %v", err)
	}
	if _, err := svc.UpdateLLMSettings(ctx, "admin", entity.LLMSettingsUpdate{
		TimeoutSeconds: config.DefaultLLMTimeoutSeconds, EmbeddingModel: "missing-model",
	}); !isValidation(err) {
		t.Fatalf("不存在的 embedding_model 应校验失败: %v", err)
	}
}
