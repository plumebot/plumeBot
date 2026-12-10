package web

import (
	"context"
	"net/http"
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
	"plumebot/pkg/jwt"
)

type webFakeQRProvider struct {
	platform string
	secret   string
}

func (f *webFakeQRProvider) Platform() string { return f.platform }
func (f *webFakeQRProvider) Start(_ context.Context, _ entity.QRConnectTarget) (entity.QRStartResult, error) {
	return entity.QRStartResult{
		QRImage:   "data:image/png;base64,TESTPNG",
		QRURL:     "https://q.qq.com/qqbot/openclaw/connect.html?task_id=web-t1",
		ExpiresAt: time.Now().Add(3 * time.Minute).Unix(),
		Message:   "请扫码",
		Handle:    "h1",
	}, nil
}
func (f *webFakeQRProvider) Poll(_ context.Context, _ any) (entity.QRPollResult, error) {
	return entity.QRPollResult{
		Status:       entity.QRStatusSucceeded,
		Message:      "绑定成功",
		AccountHint:  "10209999",
		AppID:        "10209999",
		ClientSecret: f.secret,
	}, nil
}
func (f *webFakeQRProvider) Cleanup(_ any) {}

func TestPlatformPoolAndQRConnectEndpoints(t *testing.T) {
	store, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	const rawQRSecret = "qr-super-secret-value-998877"
	mgr := jwt.NewManager("test-secret", time.Hour)
	memSvc := memory.NewMemoryService(memory.NewWindow(), store, nil, memory.BuilderConfig{})
	svc := admin.NewService(
		store,
		memSvc,
		mgr,
		admin.WithPlatformDefaults(
			entity.OneBotPlatformConfig{SelfID: "10001", WsURL: "ws://127.0.0.1:3001"},
			entity.QQBotPlatformConfig{},
			entity.PlatformOneBot,
		),
		admin.WithRuntimePlatformConfig(entity.PlatformOneBot),
		admin.WithQRProviders(&webFakeQRProvider{platform: entity.PlatformQQBot, secret: rawQRSecret}),
	)
	r := NewRouter(svc, logsvc.New(logfile.New(t.TempDir())), nil, mgr, writeTestWebDir(t))

	token := registerAndLogin(t, r)

	// 1. POST /platforms/configs 新增第二套 qqbot 配置，再绑定 Agent，测试引用保护 409。
	status, env := doJSON(t, r, http.MethodPost, "/api/v1/platforms/configs", token, map[string]any{
		"name":         "qqbot-prod",
		"display_name": "正式 QQBot",
		"platform":     "qqbot",
		"app_id":       "10201111",
		"client_secret": "sec-1111",
	})
	if status != http.StatusOK || env["code"] != float64(response.CodeOK) {
		t.Fatalf("POST /platforms/configs 失败: %d %v", status, env)
	}

	status, _ = doJSON(t, r, http.MethodPut, "/api/v1/agent-platforms/PlumeBot", token, map[string]any{
		"platform_config": "qqbot-prod",
	})
	if status != http.StatusOK {
		t.Fatalf("绑定 qqbot-prod 失败: %d", status)
	}

	// 删除正在被引用的 qqbot-prod 应返回 409/4091。
	status, env = doJSON(t, r, http.MethodDelete, "/api/v1/platforms/configs/qqbot-prod", token, nil)
	if status != http.StatusConflict || env["code"] != float64(response.CodeConflict) {
		t.Fatalf("删除被引用的配置应返回 409/4091, 实际 %d %v", status, env)
	}

	// 删除运行中的 onebot 应返回 409/4091。
	status, env = doJSON(t, r, http.MethodDelete, "/api/v1/platforms/configs/onebot", token, nil)
	if status != http.StatusConflict || env["code"] != float64(response.CodeConflict) {
		t.Fatalf("删除运行中配置应返回 409/4091, 实际 %d %v", status, env)
	}

	// 2. 扫码新建 qqbot-qr-new，轮询成功落库，响应绝不泄露 rawQRSecret。
	status, env = doJSON(t, r, http.MethodPost, "/api/v1/platforms/qr/start", token, map[string]any{
		"mode":         "create",
		"name":         "qqbot-qr-new",
		"display_name": "扫码新建",
		"platform":     "qqbot",
		"sandbox":      true,
	})
	if status != http.StatusOK {
		t.Fatalf("POST /platforms/qr/start 失败: %d %v", status, env)
	}
	sid := env["data"].(map[string]any)["session_id"].(string)

	status, env = doJSON(t, r, http.MethodGet, "/api/v1/platforms/qr/sessions/"+sid, token, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /platforms/qr/sessions/:id 失败: %d %v", status, env)
	}
	pollData := env["data"].(map[string]any)
	if pollData["status"] != "succeeded" {
		t.Fatalf("期望 status=succeeded, 实际 %v", pollData)
	}
	if strings.Contains(pollData["config"].(map[string]any)["qqbot"].(map[string]any)["client_secret_masked"].(string), rawQRSecret) {
		t.Fatal("响应绝不能包含明文密钥")
	}

	// 3. 删除未引用的 qqbot-qr-new 应成功。
	status, _ = doJSON(t, r, http.MethodDelete, "/api/v1/platforms/configs/qqbot-qr-new", token, nil)
	if status != http.StatusOK {
		t.Fatalf("删除未引用配置应 200, 实际 %d", status)
	}
}
