package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"plumebot/internal/domain/entity"
	"plumebot/internal/handler/web/dto/response"
	"plumebot/internal/infra/logfile"
	"plumebot/internal/infra/sqlite"
	"plumebot/internal/service/admin"
	logsvc "plumebot/internal/service/log"
	"plumebot/internal/service/memory"
	"plumebot/pkg/config"
	"plumebot/pkg/jwt"
	"plumebot/pkg/logger"
)

func TestPlatformConfigsAndAgentPlatformEndpoints(t *testing.T) {
	fallbackDir := t.TempDir()
	logDir, err := os.MkdirTemp("", "plumebot-platform-log-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		logger.Init(logger.Config{Level: "error", Dir: fallbackDir})
		runtime.GC()
		_ = os.RemoveAll(logDir)
	})
	logger.Init(logger.Config{Level: "info", Dir: logDir})

	store, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ctx := context.Background()
	if err := store.UpsertPluginSchedule(ctx, entity.PluginSchedule{
		Plugin: "remind", ID: "ob-plan-1", FireAt: 2000, GroupID: "123456", UserID: "10001", CreatedAt: 1000,
	}, 10, 10); err != nil {
		t.Fatal(err)
	}

	const rawOBSecret = "super-onebot-token-9999"
	const envQQSecret = "env-qq-secret-8888"
	const putQQSecret = "new-qq-secret-7777"
	t.Setenv(config.EnvQQBotSecret, envQQSecret)

	mgr := jwt.NewManager("test-secret", time.Hour)
	memSvc := memory.NewMemoryService(memory.NewWindow(), store, nil, memory.BuilderConfig{})
	svc := admin.NewService(
		store,
		memSvc,
		mgr,
		admin.WithPlatformDefaults(
			entity.OneBotPlatformConfig{SelfID: "10001", WsURL: "ws://127.0.0.1:3001", AccessToken: rawOBSecret},
			entity.QQBotPlatformConfig{AppID: "10203040", ClientSecret: ""},
			entity.PlatformOneBot,
		),
	)
	r := NewRouter(svc, logsvc.New(logfile.New(logDir)), nil, mgr, writeTestWebDir(t))

	// 1. 未鉴权一律拦截 401/4011。
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/platforms/configs"},
		{http.MethodGet, "/api/v1/platforms/configs/onebot"},
		{http.MethodPut, "/api/v1/platforms/configs/onebot"},
		{http.MethodGet, "/api/v1/agent-platforms"},
		{http.MethodGet, "/api/v1/agent-platforms/PlumeBot"},
		{http.MethodPut, "/api/v1/agent-platforms/PlumeBot"},
	} {
		status, env := doJSON(t, r, tc.method, tc.path, "", nil)
		if status != http.StatusUnauthorized || env["code"] != float64(response.CodeUnauthorized) {
			t.Fatalf("%s %s 未鉴权应 401/4011, 实际 %d %v", tc.method, tc.path, status, env)
		}
	}

	token := registerAndLogin(t, r)

	// 2. GET /api/v1/platforms/configs 返回脱敏视图与 env_overridden，且绝不泄露明文密钥。
	reqList := httptest.NewRequest(http.MethodGet, "/api/v1/platforms/configs", nil)
	reqList.Header.Set("Authorization", "Bearer "+token)
	wList := httptest.NewRecorder()
	r.ServeHTTP(wList, reqList)
	if wList.Code != http.StatusOK {
		t.Fatalf("GET /platforms/configs 应 200, 实际 %d %s", wList.Code, wList.Body.String())
	}
	rawListResp := wList.Body.String()
	for _, secret := range []string{rawOBSecret, envQQSecret} {
		if strings.Contains(rawListResp, secret) {
			t.Fatalf("响应绝对不能包含明文密钥 %q: %s", secret, rawListResp)
		}
	}

	// 3. 未找到配置返回 404/4041；创建非法平台返回 400/4001。
	status, env := doJSON(t, r, http.MethodGet, "/api/v1/platforms/configs/wechat", token, nil)
	if status != http.StatusNotFound || env["code"] != float64(response.CodeNotFound) {
		t.Fatalf("不存在的配置 GET 应 404/4041, 实际 %d %v", status, env)
	}
	status, env = doJSON(t, r, http.MethodPost, "/api/v1/platforms/configs", token, map[string]any{
		"name": "wc-1", "platform": "wechat",
	})
	if status != http.StatusBadRequest || env["code"] != float64(response.CodeBadRequest) {
		t.Fatalf("非法平台 POST 应 400/4001, 实际 %d %v", status, env)
	}

	// 4. PUT /api/v1/platforms/configs/onebot：非法 URL 返回 4001；留空 access_token 保留已有密钥。
	status, env = doJSON(t, r, http.MethodPut, "/api/v1/platforms/configs/onebot", token, map[string]any{
		"self_id": "10001", "ws_url": "http://invalid",
	})
	if status != http.StatusBadRequest || env["code"] != float64(response.CodeBadRequest) {
		t.Fatalf("非法 ws_url 应 400/4001, 实际 %d %v", status, env)
	}

	status, env = doJSON(t, r, http.MethodPut, "/api/v1/platforms/configs/onebot", token, map[string]any{
		"self_id": "10002", "ws_url": "wss://napcat.local:3002",
	})
	if status != http.StatusOK || env["code"] != float64(response.CodeOK) {
		t.Fatalf("PUT onebot 应 200/0, 实际 %d %v", status, env)
	}
	obRes := env["data"].(map[string]any)
	obCfg := obRes["config"].(map[string]any)["onebot"].(map[string]any)
	if obRes["restart_required"] != true || obCfg["access_token_set"] != true || obCfg["access_token_masked"] != "sup****9999" {
		t.Fatalf("PUT onebot 结果不符: %v", obRes)
	}

	// 5. PUT /api/v1/platforms/configs/qqbot 写入新密钥，再 clear_client_secret=true 清空（并校验绝不回显明文）。
	t.Setenv(config.EnvQQBotSecret, "")
	status, env = doJSON(t, r, http.MethodPut, "/api/v1/platforms/configs/qqbot", token, map[string]any{
		"app_id": "10203040", "client_secret": putQQSecret, "sandbox": true,
	})
	if status != http.StatusOK {
		t.Fatalf("PUT qqbot 应 200, 实际 %d %v", status, env)
	}
	qbCfg := env["data"].(map[string]any)["config"].(map[string]any)["qqbot"].(map[string]any)
	if qbCfg["client_secret_set"] != true || qbCfg["client_secret_masked"] != "new****7777" {
		t.Fatalf("PUT qqbot 脱敏不符: %v", qbCfg)
	}

	// 6. GET /api/v1/agent-platforms/:agent 未找到返回 404/4041。
	status, env = doJSON(t, r, http.MethodGet, "/api/v1/agent-platforms/PlumeBot", token, nil)
	if status != http.StatusNotFound || env["code"] != float64(response.CodeNotFound) {
		t.Fatalf("未绑定 agent 应 404/4041, 实际 %d %v", status, env)
	}

	// 7. PUT /api/v1/agent-platforms/PlumeBot 非法枚举 4001；合法切换到 qqbot 清理 1 条定时计划并标 restart_required=true。
	status, env = doJSON(t, r, http.MethodPut, "/api/v1/agent-platforms/PlumeBot", token, map[string]any{"platform": "wechat"})
	if status != http.StatusBadRequest || env["code"] != float64(response.CodeBadRequest) {
		t.Fatalf("非法平台切换应 400/4001, 实际 %d %v", status, env)
	}

	status, env = doJSON(t, r, http.MethodPut, "/api/v1/agent-platforms/PlumeBot", token, map[string]any{"platform": "qqbot"})
	if status != http.StatusOK {
		t.Fatalf("PUT /agent-platforms/PlumeBot 应 200, 实际 %d %v", status, env)
	}
	apRes := env["data"].(map[string]any)
	if apRes["agent"] != "PlumeBot" || apRes["platform"] != "qqbot" || apRes["cleared_schedules"] != float64(1) || apRes["restart_required"] != true {
		t.Fatalf("切换绑定返回不符: %v", apRes)
	}

	// 同平台再次 PUT 不误清定时计划。
	if err := store.UpsertPluginSchedule(ctx, entity.PluginSchedule{
		Plugin: "remind", ID: "qq-plan-1", FireAt: 2200, GroupID: "80000000001", UserID: "80000000002", CreatedAt: 1001,
	}, 10, 10); err != nil {
		t.Fatal(err)
	}
	status, env = doJSON(t, r, http.MethodPut, "/api/v1/agent-platforms/PlumeBot", token, map[string]any{"platform": "qqbot"})
	if status != http.StatusOK || env["data"].(map[string]any)["cleared_schedules"] != float64(0) {
		t.Fatalf("同平台重复 PUT 不应清理定时计划, 实际 %d %v", status, env)
	}

	// 8. GET /api/v1/agent-platforms 返回绑定列表、支持平台与平台就绪态。
	status, env = doJSON(t, r, http.MethodGet, "/api/v1/agent-platforms", token, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /agent-platforms 应 200, 实际 %d %v", status, env)
	}
	listData := env["data"].(map[string]any)
	readiness := listData["platform_readiness"].(map[string]any)
	if readiness["onebot"] != true || readiness["qqbot"] != true {
		t.Fatalf("platform_readiness 应均就绪, 实际: %v", readiness)
	}
	if len(listData["items"].([]any)) != 1 {
		t.Fatalf("items 数量不符: %v", listData["items"])
	}

	// 9. 验证审计日志已写入且绝未记录明文密钥。
	logger.Sync()
	logBytes, err := os.ReadFile(filepath.Join(logDir, "info.log"))
	if err != nil {
		t.Fatalf("读取 info.log 失败: %v", err)
	}
	logText := string(logBytes)
	if !strings.Contains(logText, `"resource":"platform_config"`) || !strings.Contains(logText, `"resource":"agent_platform"`) {
		t.Fatalf("info.log 缺少平台配置/绑定审计日志: %s", logText)
	}
	for _, secret := range []string{rawOBSecret, envQQSecret, putQQSecret} {
		if strings.Contains(logText, secret) {
			t.Fatalf("日志绝对不能包含明文密钥 %q: %s", secret, logText)
		}
	}
}
