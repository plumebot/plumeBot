package web

import (
	"context"
	"net/http"
	"net/http/httptest"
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

type webStubReloader struct {
	calls int
}

func (r *webStubReloader) ReloadActiveAgent(_ context.Context) error {
	r.calls++
	return nil
}

func TestLLMAndAgentEndpoints(t *testing.T) {
	store, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	reloader := &webStubReloader{}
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
		admin.WithRuntimeReloader(reloader),
	)
	r := NewRouter(svc, logsvc.New(logfile.New(t.TempDir())), nil, mgr, writeTestWebDir(t))

	// 1. 全部 12 个新增路由未鉴权一律返回 401/4011。
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/llm/models"},
		{http.MethodPost, "/api/v1/llm/models"},
		{http.MethodPut, "/api/v1/llm/models/chat"},
		{http.MethodDelete, "/api/v1/llm/models/chat"},
		{http.MethodGet, "/api/v1/llm/settings"},
		{http.MethodPut, "/api/v1/llm/settings"},
		{http.MethodGet, "/api/v1/agents"},
		{http.MethodGet, "/api/v1/agents/PlumeBot"},
		{http.MethodPost, "/api/v1/agents"},
		{http.MethodPut, "/api/v1/agents/PlumeBot"},
		{http.MethodPut, "/api/v1/agents/PlumeBot/activate"},
		{http.MethodDelete, "/api/v1/agents/PlumeBot"},
	} {
		status, env := doJSON(t, r, tc.method, tc.path, "", nil)
		if status != http.StatusUnauthorized || env["code"] != float64(response.CodeUnauthorized) {
			t.Fatalf("%s %s 未鉴权应 401/4011, 实际 %d %v", tc.method, tc.path, status, env)
		}
	}

	token := registerAndLogin(t, r)
	const secretKey = "sk-very-secret-token-8888"

	// 2. 创建模型，并校验所有响应体绝不包含明文密钥。
	reqCreate := httptest.NewRequest(http.MethodPost, "/api/v1/llm/models", strings.NewReader(
		`{"name":"chat","provider":"openai","base_url":"https://api.example.com/v1","api_key":"`+secretKey+`","model":"gpt-4o"}`,
	))
	reqCreate.Header.Set("Authorization", "Bearer "+token)
	reqCreate.Header.Set("Content-Type", "application/json")
	wCreate := httptest.NewRecorder()
	r.ServeHTTP(wCreate, reqCreate)
	if wCreate.Code != http.StatusOK {
		t.Fatalf("POST /llm/models 应 200, 实际 %d %s", wCreate.Code, wCreate.Body.String())
	}
	if strings.Contains(wCreate.Body.String(), secretKey) {
		t.Fatalf("响应体绝不能泄露明文密钥: %s", wCreate.Body.String())
	}

	// 创建备用与向量模型。
	status, env := doJSON(t, r, http.MethodPost, "/api/v1/llm/models", token, map[string]any{
		"name": "embed", "model": "text-embedding-3-small",
	})
	if status != http.StatusOK || env["code"] != float64(response.CodeOK) {
		t.Fatalf("POST /llm/models(embed) 失败: %d %v", status, env)
	}

	// GET /api/v1/llm/models 脱敏校验。
	reqList := httptest.NewRequest(http.MethodGet, "/api/v1/llm/models", nil)
	reqList.Header.Set("Authorization", "Bearer "+token)
	wList := httptest.NewRecorder()
	r.ServeHTTP(wList, reqList)
	if wList.Code != http.StatusOK || strings.Contains(wList.Body.String(), secretKey) {
		t.Fatalf("GET /llm/models 失败或泄露密钥: %d %s", wList.Code, wList.Body.String())
	}

	// 3. 创建与切换 Agent。
	status, env = doJSON(t, r, http.MethodPost, "/api/v1/agents", token, map[string]any{
		"name":          "Alpha",
		"display_name":  "阿尔法",
		"system_prompt": "你是 Alpha",
		"platform":      "onebot",
		"chat_model":    "chat",
		"tools_enabled": []string{"recall_memory"},
		"prompt": map[string]any{
			"facts_per_member": 4, "jargon_cap": 10, "describe_recent_rounds": 3, "describe_per_turn_cap": 5,
		},
	})
	if status != http.StatusOK {
		t.Fatalf("POST /agents(Alpha) 失败: %d %v", status, env)
	}
	status, env = doJSON(t, r, http.MethodPost, "/api/v1/agents", token, map[string]any{
		"name": "Beta", "system_prompt": "你是 Beta", "platform": "qqbot", "chat_model": "chat",
	})
	if status != http.StatusOK {
		t.Fatalf("POST /agents(Beta) 失败: %d %v", status, env)
	}

	// 同平台激活 Alpha（免 Body 请求）：reloaded=true, restart_required=false。
	status, env = doJSON(t, r, http.MethodPut, "/api/v1/agents/Alpha/activate", token, nil)
	if status != http.StatusOK {
		t.Fatalf("PUT /agents/Alpha/activate 失败: %d %v", status, env)
	}
	actData := env["data"].(map[string]any)
	if actData["reloaded"] != true || actData["restart_required"] != false || reloader.calls != 1 {
		t.Fatalf("同平台激活返回不符: %v", actData)
	}

	// 修改正在使用的模型 → 热重载触发。
	status, env = doJSON(t, r, http.MethodPut, "/api/v1/llm/models/chat", token, map[string]any{
		"model": "gpt-4.1",
	})
	if status != http.StatusOK || env["data"].(map[string]any)["reloaded"] != true {
		t.Fatalf("PUT /llm/models/chat 应热重载: %d %v", status, env)
	}

	// 删除被引用模型 → 409/4091。
	status, env = doJSON(t, r, http.MethodDelete, "/api/v1/llm/models/chat", token, nil)
	if status != http.StatusConflict || env["code"] != float64(response.CodeConflict) {
		t.Fatalf("删除被引用模型应 409/4091, 实际 %d %v", status, env)
	}

	// 删除活跃 Agent → 409/4091。
	status, env = doJSON(t, r, http.MethodDelete, "/api/v1/agents/Alpha", token, nil)
	if status != http.StatusConflict || env["code"] != float64(response.CodeConflict) {
		t.Fatalf("删除活跃 Agent 应 409/4091, 实际 %d %v", status, env)
	}

	// 跨平台激活 Beta → restart_required=true。
	status, env = doJSON(t, r, http.MethodPut, "/api/v1/agents/Beta/activate", token, nil)
	if status != http.StatusOK || env["data"].(map[string]any)["restart_required"] != true {
		t.Fatalf("跨平台激活 Beta 应返回 restart_required=true: %d %v", status, env)
	}

	// GET /api/v1/agents 与 /api/v1/llm/settings。
	status, env = doJSON(t, r, http.MethodGet, "/api/v1/agents", token, nil)
	if status != http.StatusOK || env["data"].(map[string]any)["active_agent"] != "Beta" {
		t.Fatalf("GET /agents 返回不符: %d %v", status, env)
	}
	status, env = doJSON(t, r, http.MethodGet, "/api/v1/llm/settings", token, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /llm/settings 失败: %d %v", status, env)
	}
	if tools, ok := env["data"].(map[string]any)["available_tools"].([]any); !ok || len(tools) == 0 {
		t.Fatalf("available_tools 应非空: %v", env["data"])
	}

	// 更新向量设置 → restart_required=true。
	status, env = doJSON(t, r, http.MethodPut, "/api/v1/llm/settings", token, map[string]any{
		"timeout_seconds": 60, "embedding_model": "embed", "recall_min_similarity": 0.55,
	})
	if status != http.StatusOK || env["data"].(map[string]any)["restart_required"] != true {
		t.Fatalf("PUT /llm/settings 改向量模型应标 restart_required=true: %d %v", status, env)
	}

	// 路径名与请求体 name 不一致 → 400/4001。
	status, env = doJSON(t, r, http.MethodPut, "/api/v1/agents/Beta", token, map[string]any{
		"name": "Other", "system_prompt": "x", "platform": "qqbot", "chat_model": "chat",
	})
	if status != http.StatusBadRequest || env["code"] != float64(response.CodeBadRequest) {
		t.Fatalf("路径与请求体 name 不一致应 400/4001, 实际 %d %v", status, env)
	}

	// 向后兼容 /api/v1/personas/:agent 仍可用。
	status, env = doJSON(t, r, http.MethodGet, "/api/v1/personas/Alpha", token, nil)
	if status != http.StatusOK || env["data"].(map[string]any)["system_prompt"] != "你是 Alpha" {
		t.Fatalf("兼容端点 GET /personas/Alpha 不符: %d %v", status, env)
	}
}
