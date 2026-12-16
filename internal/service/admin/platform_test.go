package admin

import (
	"context"
	"errors"
	"testing"
	"time"

	"plumebot/internal/domain/entity"
	"plumebot/internal/infra/sqlite"
	"plumebot/pkg/config"
	"plumebot/pkg/jwt"
)

func TestMaskSecret(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"", ""},
		{"   ", ""},
		{"short", "****"},
		{"1234567", "****"},
		{"12345678", "123****5678"},
		{"sk-secret-token-9876", "sk-****9876"},
		{"密钥长度八位测试", "密钥长****八位测试"},
	}
	for _, tc := range cases {
		if got := maskSecret(tc.raw); got != tc.want {
			t.Errorf("maskSecret(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestPlatformConfigsLifecycleAndEnvOverlay(t *testing.T) {
	store, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	envMap := map[string]string{
		config.EnvSelfID:      "888888",
		config.EnvQQBotSecret: "env-secret-12345",
	}
	svc := NewService(
		store,
		nil,
		jwt.NewManager("test-secret", time.Hour),
		WithPlatformDefaults(
			entity.OneBotPlatformConfig{SelfID: "10001", WsURL: "ws://127.0.0.1:3001", AccessToken: "ob-seed-token-99"},
			entity.QQBotPlatformConfig{AppID: "seed-app-id", ClientSecret: "", Sandbox: false},
			entity.PlatformOneBot,
		),
		WithEnvLookup(func(k string) string { return envMap[k] }),
	)
	ctx := context.Background()

	// 1. 首次读取自动从 Seed 导入 DB（不写入 env 覆盖值），同时返回脱敏视图 + env_overridden + ready。
	listRes, err := svc.ListPlatformConfigs(ctx)
	if err != nil {
		t.Fatalf("ListPlatformConfigs 失败: %v", err)
	}
	views := listRes.Items
	if len(views) != 2 || views[0].Platform != entity.PlatformOneBot || views[1].Platform != entity.PlatformQQBot {
		t.Fatalf("平台视图列表顺序或数量不符: %+v", views)
	}

	obView := views[0]
	if !obView.Ready || len(obView.MissingFields) != 0 || !obView.EnvOverridden["self_id"] {
		t.Fatalf("onebot 视图状态不符: %+v", obView)
	}
	if obView.OneBot.SelfID != "888888" || !obView.OneBot.AccessTokenSet || obView.OneBot.AccessTokenMasked != "ob-****n-99" {
		t.Fatalf("onebot 脱敏/env 视图不符: %+v", obView.OneBot)
	}

	qbView := views[1]
	if !qbView.Ready || !qbView.EnvOverridden["client_secret"] || qbView.EnvOverridden["app_id"] {
		t.Fatalf("qqbot env 覆盖后应就绪: %+v", qbView)
	}
	if qbView.QQBot.AppID != "seed-app-id" || !qbView.QQBot.ClientSecretSet || qbView.QQBot.ClientSecretMasked != "env****2345" {
		t.Fatalf("qqbot 脱敏视图不符: %+v", qbView.QQBot)
	}

	// 验证 env 绝未落库。
	rawOB, _ := store.GetPlatformConfig(ctx, entity.PlatformOneBot)
	rawQB, _ := store.GetPlatformConfig(ctx, entity.PlatformQQBot)
	if rawOB.OneBot.SelfID != "10001" {
		t.Fatalf("环境变量 PLUMEBOT_SELFID 不应落库, 实际: %q", rawOB.OneBot.SelfID)
	}
	if rawQB.QQBot.ClientSecret != "" {
		t.Fatalf("环境变量 PLUMEBOT_QQBOT_SECRET 不应落库, 实际: %q", rawQB.QQBot.ClientSecret)
	}

	// 2. 清空 env 后，qqbot 缺少 client_secret 变为未就绪（missing_fields=["client_secret"]）。
	delete(envMap, config.EnvSelfID)
	delete(envMap, config.EnvQQBotSecret)
	qbMissing, err := svc.GetPlatformConfig(ctx, entity.PlatformQQBot)
	if err != nil {
		t.Fatal(err)
	}
	if qbMissing.Ready || len(qbMissing.MissingFields) != 1 || qbMissing.MissingFields[0] != "client_secret" {
		t.Fatalf("缺失密钥时 ready 应为 false: %+v", qbMissing)
	}

	// 3. 非法更新全部被 fail-fast 拦截（不存在的配置、非法 ws_url、非法 self_id、同时传密钥与 clear_*）。
	for _, bad := range []entity.PlatformConfigUpdate{
		{Name: "wechat"},
		{Name: entity.PlatformOneBot, WsURL: "http://127.0.0.1:3001"},
		{Name: entity.PlatformOneBot, WsURL: "ws://127.0.0.1:3001", SelfID: "not-a-qq"},
		{Name: entity.PlatformOneBot, WsURL: "ws://127.0.0.1:3001", AccessToken: "abc", ClearAccessToken: true},
		{Name: entity.PlatformQQBot, AppID: "bad app", ClientSecret: "sec"},
		{Name: entity.PlatformQQBot, AppID: "ok", ClientSecret: "sec", ClearClientSecret: true},
	} {
		if _, err := svc.UpdatePlatformConfig(ctx, "admin", bad); err == nil {
			t.Errorf("非法更新 %+v 应返回错误", bad)
		}
	}

	// 4. 更新 onebot（留空 access_token 保留库中已有密钥），因当前运行平台是 onebot → restart_required=true。
	resOB, err := svc.UpdatePlatformConfig(ctx, "admin", entity.PlatformConfigUpdate{
		Platform: entity.PlatformOneBot,
		SelfID:   "20002",
		WsURL:    "wss://napcat.example.com:3002",
	})
	if err != nil {
		t.Fatalf("更新 onebot 失败: %v", err)
	}
	if !resOB.RestartRequired || !resOB.Config.OneBot.AccessTokenSet || resOB.Config.OneBot.AccessTokenMasked != "ob-****n-99" {
		t.Fatalf("留空保留原密钥与 restart_required 结果不符: %+v", resOB)
	}

	// 显式 clear_access_token=true 清空密钥。
	resOBClear, err := svc.UpdatePlatformConfig(ctx, "admin", entity.PlatformConfigUpdate{
		Platform:         entity.PlatformOneBot,
		SelfID:           "20002",
		WsURL:            "wss://napcat.example.com:3002",
		ClearAccessToken: true,
	})
	if err != nil || resOBClear.Config.OneBot.AccessTokenSet || resOBClear.Config.OneBot.AccessTokenMasked != "" {
		t.Fatalf("clear_access_token 应清空密钥, 实际: %+v err=%v", resOBClear, err)
	}

	// 5. 更新 qqbot（当前运行 onebot 且无 qqbot 绑定）→ restart_required=false；绑定到 qqbot 后更新 → restart_required=true。
	resQB, err := svc.UpdatePlatformConfig(ctx, "admin", entity.PlatformConfigUpdate{
		Platform:     entity.PlatformQQBot,
		AppID:        "10203040",
		ClientSecret: "qq-secret-abcdef",
		Sandbox:      true,
	})
	if err != nil {
		t.Fatalf("更新 qqbot 失败: %v", err)
	}
	if resQB.RestartRequired || !resQB.Config.Ready || !resQB.Config.QQBot.ClientSecretSet || resQB.Config.QQBot.ClientSecretMasked != "qq-****cdef" {
		t.Fatalf("更新非当前平台 qqbot 状态不符: %+v", resQB)
	}

	// 绑定到 qqbot 后再改 qqbot 配置（留空密钥保留原值）→ restart_required=true。
	if _, err := svc.SetAgentPlatform(ctx, "admin", "PlumeBot", entity.PlatformQQBot); err != nil {
		t.Fatal(err)
	}
	resQB2, err := svc.UpdatePlatformConfig(ctx, "admin", entity.PlatformConfigUpdate{
		Platform: entity.PlatformQQBot,
		AppID:    "10203040",
		Sandbox:  false,
	})
	if err != nil || !resQB2.RestartRequired || !resQB2.Config.QQBot.ClientSecretSet {
		t.Fatalf("绑定目标为 qqbot 时更新 qqbot 应标记 restart_required=true 且保留原密钥, 实际: %+v err=%v", resQB2, err)
	}
}

func TestAgentPlatformsService(t *testing.T) {
	store, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	svc := NewService(
		store,
		nil,
		jwt.NewManager("test-secret", time.Hour),
		WithEnvLookup(func(string) string { return "" }),
	)
	ctx := context.Background()

	// 未找到绑定时 GetAgentPlatform 返回 ErrNotFound，空白 agent 返回 ValidationError。
	if _, err := svc.GetAgentPlatform(ctx, "  "); !isValidation(err) {
		t.Fatalf("空白 agent 应返回 ValidationError, 实际: %v", err)
	}
	if _, err := svc.GetAgentPlatform(ctx, "MissingBot"); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("未绑定 agent 应返回 ErrNotFound, 实际: %v", err)
	}

	// 预置定时计划并校验 SetAgentPlatform 跨平台清理与同平台保留。
	if err := store.UpsertPluginSchedule(ctx, entity.PluginSchedule{
		Plugin: "remind", ID: "job1", FireAt: 3000, GroupID: "123456", UserID: "10001", CreatedAt: 1000,
	}, 10, 10); err != nil {
		t.Fatal(err)
	}

	// 非法入参校验。
	if _, err := svc.SetAgentPlatform(ctx, "admin", "", entity.PlatformQQBot); !isValidation(err) {
		t.Fatalf("空 agent 应返回 ValidationError, 实际: %v", err)
	}
	if _, err := svc.SetAgentPlatform(ctx, "admin", "PlumeBot", "wechat"); !isValidation(err) {
		t.Fatalf("非法平台应返回 ValidationError, 实际: %v", err)
	}

	// 默认 onebot → qqbot：跨平台切换自动清理 1 条定时计划，restart_required=true。
	res, err := svc.SetAgentPlatform(ctx, "admin", "PlumeBot", entity.PlatformQQBot)
	if err != nil {
		t.Fatalf("SetAgentPlatform(qqbot) 失败: %v", err)
	}
	if res.ClearedSchedules != 1 || !res.RestartRequired || res.Binding.Platform != entity.PlatformQQBot {
		t.Fatalf("跨平台切换结果不符: %+v", res)
	}

	// 激活 qqbot 后同平台再次设为 qqbot：不清理新计划且 restart_required=false。
	if _, _, err := store.ActivateAgentPlatform(ctx, "PlumeBot", entity.PlatformQQBot); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertPluginSchedule(ctx, entity.PluginSchedule{
		Plugin: "remind", ID: "qq-job", FireAt: 3200, GroupID: "80000000001", UserID: "80000000002", CreatedAt: 1001,
	}, 10, 10); err != nil {
		t.Fatal(err)
	}
	sameRes, err := svc.SetAgentPlatform(ctx, "admin", "PlumeBot", entity.PlatformQQBot)
	if err != nil {
		t.Fatal(err)
	}
	if sameRes.ClearedSchedules != 0 || sameRes.RestartRequired {
		t.Fatalf("同平台重复设置不应清理计划或需要重启: %+v", sameRes)
	}
	rem, _ := store.ListPluginSchedules(ctx)
	if len(rem) != 1 || rem[0].ID != "qq-job" {
		t.Fatalf("同平台计划应保留, 实际: %+v", rem)
	}

	// ListAgentPlatforms 聚合就绪态与支持平台列表。
	list, err := svc.ListAgentPlatforms(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || len(list.SupportedPlatforms) != 2 || !list.PlatformReadiness[entity.PlatformOneBot] || list.PlatformReadiness[entity.PlatformQQBot] {
		t.Fatalf("ListAgentPlatforms 聚合结果不符: %+v", list)
	}
}

func TestSetAgentPlatformMultiAgentIsolation(t *testing.T) {
	store, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx := context.Background()
	if err := store.CreateAgent(ctx, entity.AgentProfile{
		Name:     "Alpha",
		IsActive: true,
		Platform: entity.PlatformOneBot,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAgent(ctx, entity.AgentProfile{
		Name:     "Beta",
		IsActive: false,
		Platform: entity.PlatformOneBot,
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ActivateAgentPlatform(ctx, "Alpha", entity.PlatformOneBot); err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertPluginSchedule(ctx, entity.PluginSchedule{
		Plugin: "remind", ID: "alpha-keep", FireAt: 3500, GroupID: "123456", UserID: "10001", CreatedAt: 1000,
	}, 10, 10); err != nil {
		t.Fatal(err)
	}

	svc := NewService(
		store,
		nil,
		jwt.NewManager("test-secret", time.Hour),
		WithEnvLookup(func(string) string { return "" }),
	)

	// 改非活跃 Beta 的绑定平台：ClearedSchedules == 0 且 RestartRequired == false。
	betaRes, err := svc.SetAgentPlatform(ctx, "admin", "Beta", entity.PlatformQQBot)
	if err != nil {
		t.Fatalf("SetAgentPlatform(Beta) 失败: %v", err)
	}
	if betaRes.ClearedSchedules != 0 || betaRes.RestartRequired {
		t.Fatalf("修改非活跃 Agent 平台不应清计划或标重启, 实际 %+v", betaRes)
	}
	rem, _ := store.ListPluginSchedules(ctx)
	if len(rem) != 1 || rem[0].ID != "alpha-keep" {
		t.Fatalf("Alpha 的定时计划应完好保留, 实际 %+v", rem)
	}

	// 改活跃 Alpha 的绑定平台：ClearedSchedules == 1 且 RestartRequired == true。
	alphaRes, err := svc.SetAgentPlatform(ctx, "admin", "Alpha", entity.PlatformQQBot)
	if err != nil {
		t.Fatalf("SetAgentPlatform(Alpha) 失败: %v", err)
	}
	if alphaRes.ClearedSchedules != 1 || !alphaRes.RestartRequired {
		t.Fatalf("修改活跃 Agent 平台应清计划并标重启, 实际 %+v", alphaRes)
	}
}

func TestUpdateInactiveAgentPlatformConfigDoesNotRequireRestart(t *testing.T) {
	store, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx := context.Background()
	svc := NewService(
		store,
		nil,
		jwt.NewManager("test-secret", time.Hour),
		WithPlatformDefaults(
			entity.OneBotPlatformConfig{SelfID: "10001", WsURL: "ws://127.0.0.1:3001"},
			entity.QQBotPlatformConfig{},
			entity.PlatformOneBot,
		),
		WithRuntimePlatformConfig(entity.PlatformOneBot),
		WithEnvLookup(func(string) string { return "" }),
	)

	if _, err := svc.CreatePlatformConfig(ctx, "admin", entity.PlatformConfigUpdate{
		Name:         "qqbot-beta",
		DisplayName:  "Beta 专用 QQBot",
		Platform:     entity.PlatformQQBot,
		AppID:        "10203040",
		ClientSecret: "sec-beta-123",
	}); err != nil {
		t.Fatalf("CreatePlatformConfig 失败: %v", err)
	}
	if err := store.CreateAgent(ctx, entity.AgentProfile{
		Name:           "Alpha",
		IsActive:       true,
		Platform:       entity.PlatformOneBot,
		PlatformConfig: entity.PlatformOneBot,
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateAgent(ctx, entity.AgentProfile{
		Name:           "Beta",
		IsActive:       false,
		Platform:       entity.PlatformQQBot,
		PlatformConfig: "qqbot-beta",
	}); err != nil {
		t.Fatal(err)
	}

	resBeta, err := svc.UpdatePlatformConfig(ctx, "admin", entity.PlatformConfigUpdate{
		Name:    "qqbot-beta",
		AppID:   "10203041",
		Sandbox: true,
	})
	if err != nil {
		t.Fatalf("UpdatePlatformConfig(qqbot-beta) 失败: %v", err)
	}
	if resBeta.RestartRequired {
		t.Fatal("修改仅被非活跃 Agent 绑定的配置不应触发 restart_required=true")
	}

	resOB, err := svc.UpdatePlatformConfig(ctx, "admin", entity.PlatformConfigUpdate{
		Name:   entity.PlatformOneBot,
		SelfID: "10002",
		WsURL:  "ws://127.0.0.1:3001",
	})
	if err != nil {
		t.Fatalf("UpdatePlatformConfig(onebot) 失败: %v", err)
	}
	if !resOB.RestartRequired {
		t.Fatal("修改当前运行中配置应触发 restart_required=true")
	}
}

func TestPlatformConfigEnvWsURLOverlay(t *testing.T) {
	store, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	envMap := map[string]string{
		config.EnvOneBotWsURL: "ws://napcat:3001",
	}
	svc := NewService(
		store,
		nil,
		jwt.NewManager("test-secret", time.Hour),
		WithPlatformDefaults(
			entity.OneBotPlatformConfig{SelfID: "10001", WsURL: "ws://127.0.0.1:3001"},
			entity.QQBotPlatformConfig{},
			entity.PlatformOneBot,
		),
		WithEnvLookup(func(k string) string { return envMap[k] }),
	)

	view, err := svc.GetPlatformConfig(context.Background(), entity.PlatformOneBot)
	if err != nil {
		t.Fatalf("GetPlatformConfig 失败: %v", err)
	}
	if view.OneBot == nil || view.OneBot.WsURL != "ws://napcat:3001" {
		t.Fatalf("ws_url 未被环境变量覆盖: %+v", view.OneBot)
	}
	if !view.EnvOverridden["ws_url"] {
		t.Fatalf("EnvOverridden[\"ws_url\"] 应为 true: %+v", view.EnvOverridden)
	}
}
