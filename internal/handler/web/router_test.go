package web

// handler/web 鉴权流程测试（P7-001）：tt 鉴权拦截 + 注册/登录/改密 HTTP 全流程 + 包络格式。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"plumebot/internal/domain/entity"
	"plumebot/internal/handler/web/dto/response"
	"plumebot/internal/infra/logfile"
	"plumebot/internal/infra/sqlite"
	"plumebot/internal/service/admin"
	logsvc "plumebot/internal/service/log"
	"plumebot/internal/service/memory"
	"plumebot/pkg/jwt"
)

// testLogTS 是测试日志样本的时间戳（固定值，避免依赖真实时钟）。
var testLogTS = float64(time.Date(2026, 9, 21, 10, 0, 0, 0, time.UTC).UnixNano()) / 1e9

// newTestRouter 用真实 SQLite store 组装完整编（鉴权 + 注册/登录可用）；
// 日志读取用真实 logfile.Reader（临时日志目录，预置 info/error 样本各一条，见 writeTestLogs）。
func newTestRouter(t *testing.T) (*gin.Engine, *jwt.Manager) {
	t.Helper()
	return newTestRouterWithWindow(t, memory.NewWindow())
}

// newTestRouterWithWindow 同 newTestRouter，但注入指定窗口（P7-003 会话窗口测试预置消息用）。
// seedSummaries 预置归档摘要（conversation_summary 表）——摘要热链会话首次访问时惰性回灌，
// 故预置即在 /window 的 summaries 中可见（顺带覆盖回灌路径）。
func newTestRouterWithWindow(t *testing.T, win *memory.Window, seedSummaries ...entity.Summary) (*gin.Engine, *jwt.Manager) {
	t.Helper()
	logDir := t.TempDir()
	writeTestLogs(t, logDir)
	return newTestRouterWithWindowAndLogDir(t, win, logDir, seedSummaries...)
}

func newTestRouterWithLogDir(t *testing.T) (*gin.Engine, *jwt.Manager, string) {
	t.Helper()
	logDir := t.TempDir()
	writeTestLogs(t, logDir)
	r, mgr := newTestRouterWithWindowAndLogDir(t, memory.NewWindow(), logDir)
	return r, mgr, logDir
}

func newTestRouterWithWindowAndLogDir(t *testing.T, win *memory.Window, logDir string, seedSummaries ...entity.Summary) (*gin.Engine, *jwt.Manager) {
	t.Helper()
	store, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	for _, s := range seedSummaries {
		if err := store.SaveSummary(context.Background(), s); err != nil {
			t.Fatalf("预置摘要失败: %v", err)
		}
	}
	mgr := jwt.NewManager("test-secret", time.Hour)
	// 用真 MemoryService：群画像写/删后的缓存失效走真实链路（nil 会导致 nil 指针 panic）。
	memSvc := memory.NewMemoryService(win, store, nil, memory.BuilderConfig{})
	svc := admin.NewService(store, memSvc, mgr)

	return NewRouter(svc, logsvc.New(logfile.New(logDir)), nil, mgr, writeTestWebDir(t)), mgr
}

// writeTestWebDir 创建最小前端构建产物目录，供文件加载模式下的单测使用。
func writeTestWebDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatalf("创建测试 assets 目录失败: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "static"), 0o755); err != nil {
		t.Fatalf("创建测试 static 目录失败: %v", err)
	}
	html := `<!DOCTYPE html><html lang="zh-CN"><head><title>PlumeBot 管理</title></head><body><div id="app"></div></body></html>`
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(html), 0o644); err != nil {
		t.Fatalf("写入测试 index.html 失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "assets", "app.12345.js"), []byte("console.log('ok');"), 0o644); err != nil {
		t.Fatalf("写入测试 JS 失败: %v", err)
	}
	// 最小合法 WebP RIFF 头，保证 http.FileServer / detectContentType 识别为 image/webp。
	webpStub := []byte("RIFF\x18\x00\x00\x00WEBPVP8 \x0c\x00\x00\x00000000000000")
	for _, name := range []string{"seraph.webp", "seraph-avatar.webp"} {
		if err := os.WriteFile(filepath.Join(dir, "static", name), webpStub, 0o644); err != nil {
			t.Fatalf("写入测试 %s 失败: %v", name, err)
		}
	}
	return dir
}

// writeTestLogs 写入 zap 形状的 JSON 日志样本：按级别落各自文件
//（info.log 两条含 trace_id、error.log 一条），与 pkg/logger 的实际产物一致。
func writeTestLogs(t *testing.T, dir string) {
	t.Helper()
	lines := []map[string]any{
		{"ts": testLogTS, "level": "info", "msg": "收到消息", "trace_id": "group:100", "message_id": "m1"},
		{"ts": testLogTS + 1, "level": "info", "msg": "消息结局", "trace_id": "group:100", "outcome": "agent_replied"},
		{"ts": testLogTS + 2, "level": "error", "msg": "启动失败", "error": "boom"},
	}
	for _, l := range lines {
		b, err := json.Marshal(l)
		if err != nil {
			t.Fatalf("序列化样本失败: %v", err)
		}
		name, _ := l["level"].(string)
		f, err := os.OpenFile(filepath.Join(dir, name+".log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatalf("打开样本日志失败: %v", err)
		}
		if _, err := f.Write(append(b, '\n')); err != nil {
			t.Fatalf("写入样本日志失败: %v", err)
		}
		f.Close()
	}
}

// doJSON 发送 JSON 请求，返回 HTTP 状态码 + 解包后的响应包络。
func doJSON(t *testing.T, r *gin.Engine, method, path, token string, body any) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("编码请求体失败: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	var env map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("响应非包络 JSON (%d): %s", w.Code, w.Body.String())
	}
	return w.Code, env
}

// registerAndLogin 走通注册流程，返回登录 token。
func registerAndLogin(t *testing.T, r *gin.Engine) string {
	t.Helper()
	status, env := doJSON(t, r, http.MethodPost, "/api/v1/auth/register", "admin", map[string]string{
		"username": "admin", "password": "password123",
	})
	if status != http.StatusOK {
		t.Fatalf("注册应 200, 实际 %d: %v", status, env)
	}
	data, _ := env["data"].(map[string]any)
	token, _ := data["token"].(string)
	if token == "" {
		t.Fatalf("注册应返回 token, 实际: %v", env)
	}
	return token
}

func TestPing(t *testing.T) {
	r, _ := newTestRouter(t)
	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /ping 应 200, 实际 %d", w.Code)
	}
}

func TestAuthRequired(t *testing.T) {
	r, mgr := newTestRouter(t)

	// 无 token → 401。
	status, env := doJSON(t, r, http.MethodGet, "/api/v1/auth/me", "", nil)
	if status != http.StatusUnauthorized || env["code"] != float64(response.CodeUnauthorized) {
		t.Fatalf("无 token 应 401/4011, 实际 %d %v", status, env)
	}
	// 坏 token → 401。
	status, _ = doJSON(t, r, http.MethodGet, "/api/v1/auth/me", "broken-token", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("坏 token 应 401, 实际 %d", status)
	}
	// 合法 token（直接签发）→ 通过并回显用户名。
	token, _, err := mgr.Sign("admin")
	if err != nil {
		t.Fatalf("签发 token 失败: %v", err)
	}
	status, env = doJSON(t, r, http.MethodGet, "/api/v1/auth/me", token, nil)
	if status != http.StatusOK {
		t.Fatalf("合法 token 应通过, 实际 %d %v", status, env)
	}
	data, _ := env["data"].(map[string]any)
	if data["username"] != "admin" {
		t.Fatalf("me 应回显当前登录人, 实际: %v", data)
	}
}

func TestAuthStatusAndRegisterFlow(t *testing.T) {
	r, _ := newTestRouter(t)

	// 首访：未注册。
	status, env := doJSON(t, r, http.MethodGet, "/api/v1/auth/status", "", nil)
	if status != http.StatusOK {
		t.Fatalf("auth/status 应 200, 实际 %d", status)
	}
	data, _ := env["data"].(map[string]any)
	if data["registered"] != false {
		t.Fatalf("空库 registered 应为 false, 实际: %v", data)
	}

	// 注册成功 → 200 + token。
	status, env = doJSON(t, r, http.MethodPost, "/api/v1/auth/register", "", map[string]string{
		"username": "admin", "password": "password123",
	})
	if status != http.StatusOK {
		t.Fatalf("首账号注册应 200, 实际 %d %v", status, env)
	}
	payload, _ := env["data"].(map[string]any)
	if payload["token_type"] != "Bearer" || payload["expires_at"] == nil {
		t.Fatalf("注册应返回 token_type/expires_at, 实际: %v", payload)
	}

	// 已有账号再注册 → 403/4031。
	status, env = doJSON(t, r, http.MethodPost, "/api/v1/auth/register", "", map[string]string{
		"username": "other", "password": "password123",
	})
	if status != http.StatusForbidden || env["code"] != float64(response.CodeForbidden) {
		t.Fatalf("已有账号注册应 403/4031, 实际 %d %v", status, env)
	}

	// 注册后 status 翻转。
	status, env = doJSON(t, r, http.MethodGet, "/api/v1/auth/status", "", nil)
	data, _ = env["data"].(map[string]any)
	if status != http.StatusOK || data["registered"] != true {
		t.Fatalf("注册后 registered 应为 true, 实际 %d %v", status, env)
	}
}

func TestLoginFlow(t *testing.T) {
	r, _ := newTestRouter(t)
	registerAndLogin(t, r)

	// 正确凭证。
	status, env := doJSON(t, r, http.MethodPost, "/api/v1/auth/login", "", map[string]string{
		"username": "admin", "password": "password123",
	})
	if status != http.StatusOK || env["code"] != float64(response.CodeOK) {
		t.Fatalf("正确凭证登录应 200/0, 实际 %d %v", status, env)
	}
	// 错误密码 → 401/4011（统一文案）。
	status, _ = doJSON(t, r, http.MethodPost, "/api/v1/auth/login", "", map[string]string{
		"username": "admin", "password": "wrong-password",
	})
	if status != http.StatusUnauthorized {
		t.Fatalf("错误密码应 401, 实际 %d", status)
	}
	// 非法 JSON 请求体 → 400/4001。
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewBufferString("{not-json"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("非法 JSON 应 400, 实际 %d", w.Code)
	}
}

func TestChangePasswordHTTP(t *testing.T) {
	r, _ := newTestRouter(t)
	token := registerAndLogin(t, r)

	// 旧码错误 → 400/4001。
	status, _ := doJSON(t, r, http.MethodPut, "/api/v1/auth/password", token, map[string]string{
		"old_password": "wrong-old", "new_password": "newpass123",
	})
	if status != http.StatusBadRequest {
		t.Fatalf("旧码错误应 400, 实际 %d", status)
	}
	// 新密码过短 → 400（validatePassword）。
	status, _ = doJSON(t, r, http.MethodPut, "/api/v1/auth/password", token, map[string]string{
		"old_password": "password123", "new_password": "short",
	})
	if status != http.StatusBadRequest {
		t.Fatalf("新密码过短应 400, 实际 %d", status)
	}
	// 正确改密 → 200。
	status, env := doJSON(t, r, http.MethodPut, "/api/v1/auth/password", token, map[string]string{
		"old_password": "password123", "new_password": "newpass123",
	})
	if status != http.StatusOK {
		t.Fatalf("正确改密应 200, 实际 %d %v", status, env)
	}
	// 新密码登录成功、旧密码失败。
	status, _ = doJSON(t, r, http.MethodPost, "/api/v1/auth/login", "", map[string]string{
		"username": "admin", "password": "newpass123",
	})
	if status != http.StatusOK {
		t.Fatalf("新密码应可登录, 实际 %d", status)
	}
	status, _ = doJSON(t, r, http.MethodPost, "/api/v1/auth/login", "", map[string]string{
		"username": "admin", "password": "password123",
	})
	if status != http.StatusUnauthorized {
		t.Fatalf("旧密码改后应失效, 实际 %d", status)
	}
}

// ── 配置域端点（P7-001）──

func TestResourceAuthRequired(t *testing.T) {
	r, _ := newTestRouter(t)
	for _, path := range []string{
		"/api/v1/groups/summary", "/api/v1/member-facts/members", "/api/v1/personas", "/api/v1/groups/g1/profile",
		"/api/v1/groups/g1/jargons", "/api/v1/member-facts", "/api/v1/sessions/g1/state",
		"/api/v1/sessions", "/api/v1/sessions/g1/window",
		"/api/v1/platforms/configs", "/api/v1/agent-platforms",
		"/api/v1/system/version", "/api/v1/system/releases", "/api/v1/system/update/status",
	} {
		if status, _ := doJSON(t, r, http.MethodGet, path, "", nil); status != http.StatusUnauthorized {
			t.Errorf("资源端点 %s 无 token 应 401, 实际 %d", path, status)
		}
	}
}

func TestGroupConfigEndpoints(t *testing.T) {
	r, _ := newTestRouter(t)
	token := registerAndLogin(t, r)

	// 未配置群：GET 单群 → 200 + configured:false（非 404）。
	status, env := doJSON(t, r, http.MethodGet, "/api/v1/groups/g1/config", token, nil)
	if d, _ := env["data"].(map[string]any); status != http.StatusOK || d["configured"] != false {
		t.Fatalf("未配置群 GET 应 200 configured:false, 实际 %d %v", status, env)
	}

	// PUT 写入 → 200（configured:true 随响应）。
	status, _ = doJSON(t, r, http.MethodPut, "/api/v1/groups/g1/config", token, map[string]any{
		"mode": "auto", "energy_max": 50, "group_mgmt_enabled": 1,
		"quiet_hours_start": "", "quiet_hours_end": "",
	})
	if status != http.StatusOK {
		t.Fatalf("PUT 应 200, 实际 %d", status)
	}
	// 非法 mode → 400（fail-fast）。
	status, _ = doJSON(t, r, http.MethodPut, "/api/v1/groups/g1/config", token, map[string]any{"mode": "random"})
	if status != http.StatusBadRequest {
		t.Fatalf("非法 mode 应 400, 实际 %d", status)
	}
	// 整数字段显式传 null 或字符串 → 400/CodeBadRequest（禁止静默解码成 0）。
	for _, badBody := range []map[string]any{
		{"mode": "auto", "energy_max": nil},
		{"mode": "auto", "energy_max": "abc"},
	} {
		status, env = doJSON(t, r, http.MethodPut, "/api/v1/groups/g1/config", token, badBody)
		if status != http.StatusBadRequest || env["code"] != float64(response.CodeBadRequest) {
			t.Fatalf("非法整数字段 %v 应 400/%d, 实际 %d %v", badBody, response.CodeBadRequest, status, env)
		}
	}

	// 旧列表端点已移除（404），改为统一走 /groups/summary + 单群读取。
	req404 := httptest.NewRequest(http.MethodGet, "/api/v1/groups/configs", nil)
	req404.Header.Set("Authorization", "Bearer "+token)
	w404 := httptest.NewRecorder()
	r.ServeHTTP(w404, req404)
	if w404.Code != http.StatusNotFound {
		t.Fatalf("已移除的 /groups/configs 应返回 404, 实际 %d", w404.Code)
	}
	status, env = doJSON(t, r, http.MethodGet, "/api/v1/groups/summary?scope=configured", token, nil)
	if status != http.StatusOK {
		t.Fatalf("群摘要列表应 200, 实际 %d", status)
	}
	if items := env["data"].(map[string]any)["items"].([]any); len(items) != 1 {
		t.Fatalf("群摘要应含 1 项, 实际 %v", items)
	}
	status, env = doJSON(t, r, http.MethodGet, "/api/v1/groups/g1/config", token, nil)
	if d, _ := env["data"].(map[string]any); status != http.StatusOK || d["configured"] != true {
		t.Fatalf("写入后 GET 应 configured:true, 实际 %d %v", status, env)
	}

	// DELETE → 恢复未配置；再 DELETE → 404。
	if status, _ := doJSON(t, r, http.MethodDelete, "/api/v1/groups/g1/config", token, nil); status != http.StatusOK {
		t.Fatalf("DELETE 应 200, 实际 %d", status)
	}
	if status, _ := doJSON(t, r, http.MethodDelete, "/api/v1/groups/g1/config", token, nil); status != http.StatusNotFound {
		t.Fatalf("重复 DELETE 应 404, 实际 %d", status)
	}
}

func TestPersonaEndpoints(t *testing.T) {
	r, _ := newTestRouter(t)
	token := registerAndLogin(t, r)

	// 不存在 agent → 404。
	if status, _ := doJSON(t, r, http.MethodGet, "/api/v1/personas/PlumeBot", token, nil); status != http.StatusNotFound {
		t.Fatalf("不存在人格应 404, 实际 %d", status)
	}
	// PUT 创建 → GET。
	status, _ := doJSON(t, r, http.MethodPut, "/api/v1/personas/PlumeBot", token,
		map[string]any{"name": "默认", "system_prompt": "你是赛博群友。"})
	if status != http.StatusOK {
		t.Fatalf("PUT 人格应 200, 实际 %d", status)
	}
	status, env := doJSON(t, r, http.MethodGet, "/api/v1/personas/PlumeBot", token, nil)
	if d, _ := env["data"].(map[string]any); status != http.StatusOK || d["agent"] != "PlumeBot" {
		t.Fatalf("GET 人格不符: %d %v", status, env)
	}
	// 列表。
	status, env = doJSON(t, r, http.MethodGet, "/api/v1/personas", token, nil)
	if items := env["data"].(map[string]any)["items"].([]any); status != http.StatusOK || len(items) != 1 {
		t.Fatalf("人格列表应 1 项: %d %v", status, env)
	}
	// 空 system_prompt → 400。
	if status, _ := doJSON(t, r, http.MethodPut, "/api/v1/personas/x", token, map[string]any{"name": "", "system_prompt": ""}); status != http.StatusBadRequest {
		t.Fatalf("空 system_prompt 应 400, 实际 %d", status)
	}
}

func TestGroupProfileEndpoints(t *testing.T) {
	r, _ := newTestRouter(t)
	token := registerAndLogin(t, r)

	// 无画像 → 200 + configured:false。
	status, env := doJSON(t, r, http.MethodGet, "/api/v1/groups/g1/profile", token, nil)
	if d, _ := env["data"].(map[string]any); status != http.StatusOK || d["configured"] != false {
		t.Fatalf("无画像 GET 应 configured:false, 实际 %d %v", status, env)
	}
	// PUT 写 → GET roundtrip。
	status, _ = doJSON(t, r, http.MethodPut, "/api/v1/groups/g1/profile", token, map[string]any{
		"culture": "认真", "topics": []string{"Go", "Bot"}, "active_hours": "晚上",
		"rules": []string{}, "atmosphere": []string{"友好"},
	})
	if status != http.StatusOK {
		t.Fatalf("PUT 画像应 200, 实际 %d", status)
	}
	status, env = doJSON(t, r, http.MethodGet, "/api/v1/groups/g1/profile", token, nil)
	d := env["data"].(map[string]any)
	if status != http.StatusOK || d["configured"] != true || d["culture"] != "认真" {
		t.Fatalf("画像内容不符: %d %v", status, d)
	}
	// DELETE → 无画像；再 DELETE → 404。
	if status, _ := doJSON(t, r, http.MethodDelete, "/api/v1/groups/g1/profile", token, nil); status != http.StatusOK {
		t.Fatalf("DELETE 画像应 200, 实际 %d", status)
	}
	if status, _ := doJSON(t, r, http.MethodDelete, "/api/v1/groups/g1/profile", token, nil); status != http.StatusNotFound {
		t.Fatalf("重复 DELETE 画像应 404, 实际 %d", status)
	}
}

func TestJargonEndpoints(t *testing.T) {
	r, _ := newTestRouter(t)
	token := registerAndLogin(t, r)

	// 添加默认 confirmed → 列表。
	if status, _ := doJSON(t, r, http.MethodPost, "/api/v1/groups/g1/jargons", token, map[string]any{"jargon": "yyds"}); status != http.StatusOK {
		t.Fatalf("POST 黑话应 200, 实际 %d", status)
	}
	status, env := doJSON(t, r, http.MethodGet, "/api/v1/groups/g1/jargons?status=all", token, nil)
	items := env["data"].(map[string]any)["items"].([]any)
	if status != http.StatusOK || len(items) != 1 {
		t.Fatalf("黑话列表应 1 项: %d %v", status, env)
	}
	if it := items[0].(map[string]any); it["status"] != "confirmed" {
		t.Fatalf("管理面添加应默认 confirmed, 实际: %v", it)
	}
	// status 过滤。
	status, env = doJSON(t, r, http.MethodGet, "/api/v1/groups/g1/jargons?status=pending", token, nil)
	if items := env["data"].(map[string]any)["items"].([]any); status != http.StatusOK || len(items) != 0 {
		t.Fatalf("pending 过滤应空: %d %v", status, env)
	}
	// 重复添加视为成功（幂等）。
	if status, _ := doJSON(t, r, http.MethodPost, "/api/v1/groups/g1/jargons", token, map[string]any{"jargon": "yyds"}); status != http.StatusOK {
		t.Fatalf("重复添加应视为成功, 实际 %d", status)
	}
	// 删除 → 再删 → 404。
	if status, _ := doJSON(t, r, http.MethodDelete, "/api/v1/groups/g1/jargons", token, map[string]any{"jargon": "yyds"}); status != http.StatusOK {
		t.Fatalf("DELETE 黑话应 200, 实际 %d", status)
	}
	if status, _ := doJSON(t, r, http.MethodDelete, "/api/v1/groups/g1/jargons", token, map[string]any{"jargon": "yyds"}); status != http.StatusNotFound {
		t.Fatalf("重复 DELETE 黑话应 404, 实际 %d", status)
	}
}

func TestMemberFactEndpoints(t *testing.T) {
	r, _ := newTestRouter(t)
	token := registerAndLogin(t, r)

	// user_id 空 → 400。
	if status, _ := doJSON(t, r, http.MethodPost, "/api/v1/member-facts", token, map[string]any{"group_id": "g1", "user_id": "", "fact": "喜欢猫"}); status != http.StatusBadRequest {
		t.Fatalf("空 user_id 应 400, 实际 %d", status)
	}
	// 补记 → 列表。
	if status, _ := doJSON(t, r, http.MethodPost, "/api/v1/member-facts", token, map[string]any{"group_id": "g1", "user_id": "u1", "fact": "喜欢猫"}); status != http.StatusOK {
		t.Fatalf("POST 事实应 200, 实际 %d", status)
	}
	status, env := doJSON(t, r, http.MethodGet, "/api/v1/member-facts?group_id=g1&user_id=u1", token, nil)
	items := env["data"].(map[string]any)["items"].([]any)
	if status != http.StatusOK || len(items) != 1 || items[0] != "喜欢猫" {
		t.Fatalf("事实列表应 1 项: %d %v", status, env)
	}
	// 删除 → 再删 → 404。
	if status, _ := doJSON(t, r, http.MethodDelete, "/api/v1/member-facts?group_id=g1&user_id=u1&fact=%E5%96%9C%E6%AC%A2%E7%8C%AB", token, nil); status != http.StatusOK {
		t.Fatalf("DELETE 事实应 200, 实际 %d", status)
	}
	if status, _ := doJSON(t, r, http.MethodDelete, "/api/v1/member-facts?group_id=g1&user_id=u1&fact=%E5%96%9C%E6%AC%A2%E7%8C%AB", token, nil); status != http.StatusNotFound {
		t.Fatalf("重复 DELETE 事实应 404, 实际 %d", status)
	}
}

func TestStateEndpointNotFound(t *testing.T) {
	r, _ := newTestRouter(t)
	token := registerAndLogin(t, r)
	// 运行态只读：无数据时 404，路由可达。
	// 文案需带会话键——前端手填会话键，通用「目标不存在」无法定位是哪个会话查不到。
	status, env := doJSON(t, r, http.MethodGet, "/api/v1/sessions/g-none/state", token, nil)
	if status != http.StatusNotFound {
		t.Fatalf("无运行态应 404, 实际 %d", status)
	}
	if env["code"] != float64(response.CodeNotFound) {
		t.Fatalf("无运行态应返回 4041, 实际 %v", env["code"])
	}
	if msg, _ := env["message"].(string); !strings.Contains(msg, "g-none") {
		t.Fatalf("无运行态应返回带会话键的可读文案, 实际 message=%q", msg)
	}
}

func TestServeIndexPage(t *testing.T) {
	r, _ := newTestRouter(t)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "PlumeBot 管理") {
		t.Fatalf("首页应 200 且包含标题, 实际 %d", w.Code)
	}
}

func TestServeStaticArtwork(t *testing.T) {
	r, _ := newTestRouter(t)
	for _, name := range []string{"seraph.webp", "seraph-avatar.webp"} {
		req := httptest.NewRequest(http.MethodGet, "/static/"+name+"?v=1", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s 应 200, 实际 %d", name, w.Code)
		}
		if ct := w.Header().Get("Content-Type"); ct != "image/webp" {
			t.Fatalf("%s Content-Type 应为 image/webp, 实际 %q", name, ct)
		}
		if cc := w.Header().Get("Cache-Control"); !strings.Contains(cc, "max-age=") {
			t.Fatalf("%s 应下发长缓存头, 实际 %q", name, cc)
		}
	}
}

func TestServeWebDynamicReloadAndSecurity(t *testing.T) {
	webDir := writeTestWebDir(t)
	store, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	logDir := t.TempDir()
	writeTestLogs(t, logDir)
	mgr := jwt.NewManager("test-secret", time.Hour)
	memSvc := memory.NewMemoryService(memory.NewWindow(), store, nil, memory.BuilderConfig{})
	r := NewRouter(admin.NewService(store, memSvc, mgr), logsvc.New(logfile.New(logDir)), nil, mgr, webDir)

	// 修改磁盘 index.html 后，无需重启或重建路由即可读取新内容。
	updatedHTML := `<!DOCTYPE html><html><head><title>PlumeBot 管理 v2</title></head><body>updated</body></html>`
	if err := os.WriteFile(filepath.Join(webDir, "index.html"), []byte(updatedHTML), 0o644); err != nil {
		t.Fatalf("更新测试 index.html 失败: %v", err)
	}
	homeReq := httptest.NewRequest(http.MethodGet, "/", nil)
	homeW := httptest.NewRecorder()
	r.ServeHTTP(homeW, homeReq)
	if homeW.Code != http.StatusOK || !strings.Contains(homeW.Body.String(), "PlumeBot 管理 v2") {
		t.Fatalf("热更新后首页应返回新内容, 实际 %d %q", homeW.Code, homeW.Body.String())
	}

	// /assets/* 下发 immutable 强缓存。
	assetReq := httptest.NewRequest(http.MethodGet, "/assets/app.12345.js", nil)
	assetW := httptest.NewRecorder()
	r.ServeHTTP(assetW, assetReq)
	if assetW.Code != http.StatusOK {
		t.Fatalf("/assets/app.12345.js 应 200, 实际 %d", assetW.Code)
	}
	if cc := assetW.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
		t.Fatalf("/assets/app.12345.js 应下发 immutable 缓存头, 实际 %q", cc)
	}

	// 禁止目录列表且 404 不下发长缓存头。
	for _, p := range []string{"/assets/", "/static/", "/static/nope.webp", "/assets/nope.js"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound {
			t.Fatalf("%s 应返回 404, 实际 %d", p, w.Code)
		}
		if cc := w.Header().Get("Cache-Control"); strings.Contains(cc, "max-age=") {
			t.Fatalf("404 响应 %s 不应下发 max-age 缓存头, 实际 %q", p, cc)
		}
	}
}

func TestServeWebMissingDirGraceful(t *testing.T) {
	store, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	logDir := t.TempDir()
	writeTestLogs(t, logDir)
	mgr := jwt.NewManager("test-secret", time.Hour)
	memSvc := memory.NewMemoryService(memory.NewWindow(), store, nil, memory.BuilderConfig{})
	r := NewRouter(admin.NewService(store, memSvc, mgr), logsvc.New(logfile.New(logDir)), nil, mgr, filepath.Join(t.TempDir(), "missing-web"))

	homeReq := httptest.NewRequest(http.MethodGet, "/", nil)
	homeW := httptest.NewRecorder()
	r.ServeHTTP(homeW, homeReq)
	if homeW.Code != http.StatusNotFound || homeW.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("缺失前端目录时首页应 404/no-store, 实际 %d %q", homeW.Code, homeW.Header().Get("Cache-Control"))
	}

	pingReq := httptest.NewRequest(http.MethodGet, "/ping", nil)
	pingW := httptest.NewRecorder()
	r.ServeHTTP(pingW, pingReq)
	if pingW.Code != http.StatusOK {
		t.Fatalf("缺失前端目录不应影响 /ping, 实际 %d", pingW.Code)
	}

	status, _ := doJSON(t, r, http.MethodGet, "/api/v1/auth/status", "", nil)
	if status != http.StatusOK {
		t.Fatalf("缺失前端目录不应影响 API, 实际 %d", status)
	}

	// 指向未构建的 Vite 源码目录时也应拒绝返回开发态 HTML（避免白屏）。
	srcWeb := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcWeb, "index.html"), []byte(`<script type="module" src="/src/main.js"></script>`), 0o644); err != nil {
		t.Fatal(err)
	}
	rSrc := NewRouter(admin.NewService(store, memSvc, mgr), logsvc.New(logfile.New(logDir)), nil, mgr, srcWeb)
	srcW := httptest.NewRecorder()
	rSrc.ServeHTTP(srcW, httptest.NewRequest(http.MethodGet, "/", nil))
	if srcW.Code != http.StatusNotFound || srcW.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("未构建 Vite 源码目录首页应 404/no-store, 实际 %d %q", srcW.Code, srcW.Header().Get("Cache-Control"))
	}
}

// TestLogEndpoint 验证日志浏览接口（架构 §17.6）：鉴权、全量/按 level/trace_id 过滤、参数校验。
func TestLogEndpoint(t *testing.T) {
	r, _ := newTestRouter(t)
	token := registerAndLogin(t, r)

	// 无 token → 401（与其余管理接口一致）。
	if status, _ := doJSON(t, r, http.MethodGet, "/api/v1/logs", "", nil); status != http.StatusUnauthorized {
		t.Fatalf("无 token 应 401, 实际 %d", status)
	}

	// 全量：3 条样本，最新在前，字段齐全（ts/level/message/trace_id 可被前端直接消费）。
	status, env := doJSON(t, r, http.MethodGet, "/api/v1/logs", token, nil)
	if status != http.StatusOK {
		t.Fatalf("查询日志应 200, 实际 %d %v", status, env)
	}
	data := env["data"].(map[string]any)
	items := data["items"].([]any)
	if len(items) != 3 || data["has_more"] != false {
		t.Fatalf("应返回 3 条且 has_more=false, 实际 %v", data)
	}
	first := items[0].(map[string]any)
	if first["message"] != "启动失败" || first["level"] != "error" {
		t.Fatalf("最新一条应为 error「启动失败」, 实际 %v", first)
	}

	// 按 level 过滤：info 与 fatal 各自独立。
	_, env = doJSON(t, r, http.MethodGet, "/api/v1/logs?levels=info", token, nil)
	items = env["data"].(map[string]any)["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("levels=info 应 2 条, 实际 %d", len(items))
	}
	status, env = doJSON(t, r, http.MethodGet, "/api/v1/logs?levels=fatal", token, nil)
	if status != http.StatusOK || len(env["data"].(map[string]any)["items"].([]any)) != 0 {
		t.Fatalf("无 fatal.log 时 levels=fatal 应 200 空列表, 实际 %d %v", status, env)
	}

	// 按 trace_id 过滤：命中同会话的两条（入口行 + 结局行）。
	_, env = doJSON(t, r, http.MethodGet, "/api/v1/logs?trace_id=group:100", token, nil)
	items = env["data"].(map[string]any)["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("trace_id=group:100 应 2 条, 实际 %d", len(items))
	}

	// 分页：limit=1 首页 has_more=true，offset=2 末页 has_more=false。
	_, env = doJSON(t, r, http.MethodGet, "/api/v1/logs?limit=1", token, nil)
	if d := env["data"].(map[string]any); len(d["items"].([]any)) != 1 || d["has_more"] != true {
		t.Fatalf("limit=1 应 1 条且 has_more=true, 实际 %v", d)
	}
	_, env = doJSON(t, r, http.MethodGet, "/api/v1/logs?limit=1&offset=2", token, nil)
	if d := env["data"].(map[string]any); d["has_more"] != false {
		t.Fatalf("offset=2 应为末页, 实际 %v", d)
	}

	// 非法参数 → 400（不静默忽略，避免筛选未生效却看到全量）。
	for _, q := range []string{"levels=unknown", "begin=2026-09-21", "limit=-1", "offset=abc",
		"begin=2026-09-22T00:00:00Z&end=2026-09-21T00:00:00Z"} {
		status, env := doJSON(t, r, http.MethodGet, "/api/v1/logs?"+q, token, nil)
		if status != http.StatusBadRequest || env["code"] != float64(response.CodeBadRequest) {
			t.Fatalf("非法参数 %q 应 400/4000, 实际 %d %v", q, status, env)
		}
	}
}

// TestLogEndpointErrorAndFatalSeparate 验证 HTTP 接口中 error 与 fatal 严格隔离。
func TestLogEndpointErrorAndFatalSeparate(t *testing.T) {
	r, _, logDir := newTestRouterWithLogDir(t)
	token := registerAndLogin(t, r)

	line, _ := json.Marshal(map[string]any{"ts": testLogTS + 5, "level": "fatal", "msg": "致命崩溃"})
	if err := os.WriteFile(filepath.Join(logDir, "fatal.log"), append(line, '\n'), 0o600); err != nil {
		t.Fatalf("写入 fatal.log 失败: %v", err)
	}

	_, env := doJSON(t, r, http.MethodGet, "/api/v1/logs?levels=error", token, nil)
	items := env["data"].(map[string]any)["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["level"] != "error" {
		t.Fatalf("levels=error 应仅返回 error，实际 %v", items)
	}

	_, env = doJSON(t, r, http.MethodGet, "/api/v1/logs?levels=fatal", token, nil)
	items = env["data"].(map[string]any)["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["level"] != "fatal" {
		t.Fatalf("levels=fatal 应仅返回 fatal，实际 %v", items)
	}
}

type errQueryReader struct{}

func (errQueryReader) Query(context.Context, entity.LogQuery) (entity.LogPage, error) {
	return entity.LogPage{}, errors.New("boom")
}

func (errQueryReader) Fingerprint(context.Context, entity.LogQuery) (string, error) {
	return "fp-err-case", nil
}

// TestLogEndpointETagAndCacheHeaders 验证日志接口 ETag/304 协商缓存及全局 API / 首页缓存响应头。
func TestLogEndpointETagAndCacheHeaders(t *testing.T) {
	r, _, logDir := newTestRouterWithLogDir(t)
	token := registerAndLogin(t, r)

	// 首页返回 no-cache。
	homeReq := httptest.NewRequest(http.MethodGet, "/", nil)
	homeW := httptest.NewRecorder()
	r.ServeHTTP(homeW, homeReq)
	if cc := homeW.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("首页 Cache-Control 应为 no-cache，实际 %q", cc)
	}

	// 普通 API 返回 no-store。
	apiReq := httptest.NewRequest(http.MethodGet, "/api/v1/sessions", nil)
	apiReq.Header.Set("Authorization", "Bearer "+token)
	apiW := httptest.NewRecorder()
	r.ServeHTTP(apiW, apiReq)
	if cc := apiW.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("普通 API Cache-Control 应为 no-store，实际 %q", cc)
	}

	// 首次请求 /logs：200 + private, no-cache + Vary + ETag。
	req := httptest.NewRequest(http.MethodGet, "/api/v1/logs?levels=info", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("首次请求应 200，实际 %d", w.Code)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "private, no-cache" {
		t.Fatalf("/logs Cache-Control 应为 private, no-cache，实际 %q", cc)
	}
	if vary := w.Header().Get("Vary"); vary != "Authorization" {
		t.Fatalf("/logs Vary 应为 Authorization，实际 %q", vary)
	}
	etag := w.Header().Get("ETag")
	if !strings.HasPrefix(etag, `W/"`) || !strings.HasSuffix(etag, `"`) {
		t.Fatalf("ETag 格式非法: %q", etag)
	}

	// If-None-Match 命中（弱、强、多值）返回 304 且无 body。
	strongETag := strings.TrimPrefix(etag, "W/")
	for _, inm := range []string{etag, strongETag, `"other", ` + etag} {
		condReq := httptest.NewRequest(http.MethodGet, "/api/v1/logs?levels=info", nil)
		condReq.Header.Set("Authorization", "Bearer "+token)
		condReq.Header.Set("If-None-Match", inm)
		condW := httptest.NewRecorder()
		r.ServeHTTP(condW, condReq)
		if condW.Code != http.StatusNotModified {
			t.Fatalf("If-None-Match=%q 应返回 304，实际 %d", inm, condW.Code)
		}
		if condW.Body.Len() != 0 {
			t.Fatalf("304 响应体应为空，实际 %q", condW.Body.String())
		}
		if condW.Header().Get("ETag") != etag {
			t.Fatalf("304 仍需返回相同 ETag=%q，实际 %q", etag, condW.Header().Get("ETag"))
		}
		if cc := condW.Header().Get("Cache-Control"); cc != "private, no-cache" {
			t.Fatalf("304 Cache-Control 应为 private, no-cache，实际 %q", cc)
		}
		if vary := condW.Header().Get("Vary"); vary != "Authorization" {
			t.Fatalf("304 Vary 应为 Authorization，实际 %q", vary)
		}
	}

	// 多行同名 If-None-Match 请求头同样应命中 304。
	multiReq := httptest.NewRequest(http.MethodGet, "/api/v1/logs?levels=info", nil)
	multiReq.Header.Set("Authorization", "Bearer "+token)
	multiReq.Header.Add("If-None-Match", `"other"`)
	multiReq.Header.Add("If-None-Match", etag)
	multiW := httptest.NewRecorder()
	r.ServeHTTP(multiW, multiReq)
	if multiW.Code != http.StatusNotModified {
		t.Fatalf("多行 If-None-Match 应返回 304，实际 %d", multiW.Code)
	}

	// Query 失败（500）时不应带 ETag，且保留中间件默认的 Cache-Control: no-store。
	errStore, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	t.Cleanup(func() { errStore.Close() })
	errMgr := jwt.NewManager("test-secret", time.Hour)
	errMem := memory.NewMemoryService(memory.NewWindow(), errStore, nil, memory.BuilderConfig{})
	errR := NewRouter(admin.NewService(errStore, errMem, errMgr), logsvc.New(errQueryReader{}), nil, errMgr, writeTestWebDir(t))
	errToken := registerAndLogin(t, errR)
	errReq := httptest.NewRequest(http.MethodGet, "/api/v1/logs", nil)
	errReq.Header.Set("Authorization", "Bearer "+errToken)
	errW := httptest.NewRecorder()
	errR.ServeHTTP(errW, errReq)
	if errW.Code != http.StatusInternalServerError {
		t.Fatalf("Query 失败应 500，实际 %d", errW.Code)
	}
	if gotETag := errW.Header().Get("ETag"); gotETag != "" {
		t.Fatalf("500 响应不应携带 ETag，实际 %q", gotETag)
	}
	if cc := errW.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("500 响应应保持 Cache-Control: no-store，实际 %q", cc)
	}

	// 追加新日志后携带旧 ETag 应返回 200、新 ETag 及最新日志条目。
	f, err := os.OpenFile(filepath.Join(logDir, "info.log"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("打开 info.log 失败: %v", err)
	}
	line, _ := json.Marshal(map[string]any{"ts": testLogTS + 10, "level": "info", "msg": "最新追加日志"})
	if _, err := f.Write(append(line, '\n')); err != nil {
		f.Close()
		t.Fatalf("写入 info.log 失败: %v", err)
	}
	f.Close()

	refreshReq := httptest.NewRequest(http.MethodGet, "/api/v1/logs?levels=info", nil)
	refreshReq.Header.Set("Authorization", "Bearer "+token)
	refreshReq.Header.Set("If-None-Match", etag)
	refreshW := httptest.NewRecorder()
	r.ServeHTTP(refreshW, refreshReq)
	if refreshW.Code != http.StatusOK {
		t.Fatalf("追加日志后应返回 200，实际 %d", refreshW.Code)
	}
	if newETag := refreshW.Header().Get("ETag"); newETag == "" || newETag == etag {
		t.Fatalf("追加日志后 ETag 应变化，old=%q new=%q", etag, newETag)
	}
	var env map[string]any
	if err := json.Unmarshal(refreshW.Body.Bytes(), &env); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	items := env["data"].(map[string]any)["items"].([]any)
	if items[0].(map[string]any)["message"] != "最新追加日志" {
		t.Fatalf("未返回最新追加日志，实际首条 %v", items[0])
	}
}


// TestSessionEndpoints 会话窗口域端点（P7-003）：会话列表 + 窗口只读 + 空态 + 鉴权 + 私聊会话键
// URL 编码访问。窗口为真 memory.Window 预置消息（不经 event 链路，窗口即唯一数据源）。
func TestSessionEndpoints(t *testing.T) {
	win := memory.NewWindow()
	ctx := context.Background()
	now := time.Now().Unix()
	mk := func(id, groupID, userID, name, msg string, ts int64) entity.Message {
		return entity.Message{
			MessageID: id, GroupID: groupID, UserID: userID, SenderName: name, MessageType: "group",
			Parts: []entity.ContentPart{{Type: entity.PartTypeText, Text: msg}}, Timestamp: ts,
		}
	}
	if _, err := win.AppendMessage(ctx, mk("m1", "g1", "10001", "小明", "早", now)); err != nil {
		t.Fatalf("追加消息失败: %v", err)
	}
	if _, err := win.AppendMessage(ctx, mk("self:1", "g1", "bot", "PlumeBot", "你好", now+1)); err != nil {
		t.Fatalf("追加 bot 回复失败: %v", err)
	}
	if _, err := win.AppendMessage(ctx, entity.Message{
		MessageID: "self:2", UserID: "u9", MessageType: "private",
		Parts: []entity.ContentPart{{Type: entity.PartTypeText, Text: "私聊"}}, Timestamp: now + 2,
	}); err != nil {
		t.Fatalf("追加私聊消息失败: %v", err)
	}

	r, _ := newTestRouterWithWindow(t, win, entity.Summary{
		ChatID: "g1", Seq: 1, Text: "早前聊了周末安排",
		Keywords: []string{"周末"}, Decisions: []string{"周六爬山"}, CreatedAt: now,
	})
	token := registerAndLogin(t, r)

	// 会话列表：g1 + private:u9 两个会话，按键升序；g1 概览含条数与最近消息文本。
	status, env := doJSON(t, r, http.MethodGet, "/api/v1/sessions", token, nil)
	if status != http.StatusOK {
		t.Fatalf("会话列表应 200, 实际 %d", status)
	}
	items := env["data"].(map[string]any)["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("应 2 个活跃会话, 实际 %v", items)
	}
	g1, _ := items[0].(map[string]any)
	if g1["key"] != "g1" || g1["count"] != float64(2) || g1["last_render"] != "你好" || g1["last_ts"] != float64(now+1) {
		t.Fatalf("g1 概览字段错误: %v", g1)
	}

	// 窗口查看：时间正序 2 条，首条非 self（展示名优先），次条 self（bot 回复）；
	// summaries 同响应返回（该会话预置 1 条归档摘要，经热链回灌可见）。
	status, env = doJSON(t, r, http.MethodGet, "/api/v1/sessions/g1/window", token, nil)
	if status != http.StatusOK {
		t.Fatalf("窗口应 200, 实际 %d", status)
	}
	sums := env["data"].(map[string]any)["summaries"].([]any)
	if len(sums) != 1 {
		t.Fatalf("g1 应 1 条摘要, 实际 %v", sums)
	}
	if s0, _ := sums[0].(map[string]any); s0["text"] != "早前聊了周末安排" || s0["created_at"] != float64(now) {
		t.Fatalf("摘要字段错误: %v", s0)
	}
	msgs := env["data"].(map[string]any)["items"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("g1 窗口应 2 条, 实际 %d", len(msgs))
	}
	w0, _ := msgs[0].(map[string]any)
	w1, _ := msgs[1].(map[string]any)
	if w0["is_self"] != false || w0["sender"] != "小明" || w0["render"] != "早" {
		t.Fatalf("首条窗口消息错误: %v", w0)
	}
	if w1["is_self"] != true || w1["sender"] != "PlumeBot" || w1["render"] != "你好" {
		t.Fatalf("bot 消息错误: %v", w1)
	}

	// 私聊会话键含冒号，经 URL 编码访问（形态对齐 /sessions/:session_key/state）。
	status, env = doJSON(t, r, http.MethodGet, "/api/v1/sessions/private%3Au9/window", token, nil)
	if status != http.StatusOK {
		t.Fatalf("私聊窗口应 200, 实际 %d", status)
	}
	if msgs := env["data"].(map[string]any)["items"].([]any); len(msgs) != 1 {
		t.Fatalf("私聊窗口应 1 条, 实际 %d", len(msgs))
	}

	// 未知会话（无窗口/无摘要）→ 200 + 空 items + 空 summaries（非 404，前端渲染空态）。
	status, env = doJSON(t, r, http.MethodGet, "/api/v1/sessions/nosuch/window", token, nil)
	d := env["data"].(map[string]any)
	if status != http.StatusOK || len(d["items"].([]any)) != 0 || len(d["summaries"].([]any)) != 0 {
		t.Fatalf("未知会话应 200 空 items/summaries, 实际 %d %v", status, env)
	}
}

func TestHandleErrorConflictMessage(t *testing.T) {
	cases := []struct {
		name    string
		err     error
		wantMsg string
	}{
		{
			name:    "ConflictError 透传具体中文提示",
			err:     entity.ConflictErrorf("模型 %q 正被引用", "chat"),
			wantMsg: `模型 "chat" 正被引用`,
		},
		{
			name:    "裸 ErrConflict 兜底通用冲突提示",
			err:     entity.ErrConflict,
			wantMsg: "资源冲突，请刷新后重试",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			handleError(c, tc.err)

			if w.Code != http.StatusConflict {
				t.Fatalf("HTTP 状态码应为 409, 实际 %d", w.Code)
			}
			var env map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
				t.Fatalf("解析响应失败: %v", err)
			}
			if env["code"] != float64(response.CodeConflict) || env["message"] != tc.wantMsg {
				t.Fatalf("响应不符: wantMsg=%q got=%v", tc.wantMsg, env)
			}
		})
	}
}

func TestDirectoryEndpoints(t *testing.T) {
	win := memory.NewWindow()
	ctx := context.Background()
	now := time.Now().Unix()
	if _, err := win.AppendMessage(ctx, entity.Message{
		MessageID: "m-dir-1", GroupID: "g1", UserID: "u1", SenderName: "热心群友",
		MessageType: "group", Timestamp: now,
		Parts: []entity.ContentPart{{Type: entity.PartTypeText, Text: "早上好"}},
	}); err != nil {
		t.Fatalf("预置窗口消息失败: %v", err)
	}

	r, _ := newTestRouterWithWindow(t, win)
	token := registerAndLogin(t, r)

	// 写入群画像、黑话、成员事实（包括私聊事实）。
	if status, _ := doJSON(t, r, http.MethodPut, "/api/v1/groups/g1/profile", token, map[string]any{
		"culture": "深夜代码吐槽群", "topics": []string{"Go", "SQLite", "Vue", "多余话题"},
		"active_hours": "22:00", "rules": []string{}, "atmosphere": []string{"轻松"},
	}); status != http.StatusOK {
		t.Fatalf("PUT 画像失败: %d", status)
	}
	if status, _ := doJSON(t, r, http.MethodPost, "/api/v1/groups/g1/jargons", token, map[string]any{"jargon": "炼丹"}); status != http.StatusOK {
		t.Fatalf("POST 黑话失败: %d", status)
	}
	if status, _ := doJSON(t, r, http.MethodPost, "/api/v1/member-facts", token, map[string]any{
		"group_id": "g1", "user_id": "u1", "fact": "擅长后端架构",
	}); status != http.StatusOK {
		t.Fatalf("POST 群成员事实失败: %d", status)
	}
	if status, _ := doJSON(t, r, http.MethodPost, "/api/v1/member-facts", token, map[string]any{
		"group_id": "", "user_id": "u9", "fact": "私聊偏好极简回复",
	}); status != http.StatusOK {
		t.Fatalf("POST 私聊成员事实失败: %d", status)
	}

	// 设置群备注与成员备注。
	status, env := doJSON(t, r, http.MethodPut, "/api/v1/groups/g1/remark", token, map[string]any{"remark": "主开发群"})
	if status != http.StatusOK {
		t.Fatalf("PUT 群备注失败: %d %v", status, env)
	}
	if d := env["data"].(map[string]any); d["remark"] != "主开发群" {
		t.Fatalf("群备注返回不符: %v", d)
	}
	status, env = doJSON(t, r, http.MethodPut, "/api/v1/members/remark", token, map[string]any{
		"group_id": "g1", "user_id": "u1", "remark": "阿羽哥",
	})
	if status != http.StatusOK {
		t.Fatalf("PUT 成员备注失败: %d %v", status, env)
	}
	if d := env["data"].(map[string]any); d["remark"] != "阿羽哥" {
		t.Fatalf("成员备注返回不符: %v", d)
	}

	// 备注超长 → 400。
	if status, _ := doJSON(t, r, http.MethodPut, "/api/v1/groups/g1/remark", token, map[string]any{
		"remark": strings.Repeat("长", 65),
	}); status != http.StatusBadRequest {
		t.Fatalf("超长备注应返回 400, 实际 %d", status)
	}

	// 查询群摘要。
	status, env = doJSON(t, r, http.MethodGet, "/api/v1/groups/summary?q=%E4%B8%BB%E5%BC%80%E5%8F%91", token, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /groups/summary 失败: %d %v", status, env)
	}
	data := env["data"].(map[string]any)
	if data["total"] != float64(1) || data["private_fact_member_count"] != float64(1) || data["private_fact_count"] != float64(1) {
		t.Fatalf("群摘要统计不符: %v", data)
	}
	g1 := data["items"].([]any)[0].(map[string]any)
	if g1["group_id"] != "g1" || g1["remark"] != "主开发群" || g1["has_profile"] != true ||
		g1["jargon_total"] != float64(1) || g1["fact_member_count"] != float64(1) || g1["fact_count"] != float64(1) {
		t.Fatalf("g1 摘要字段不符: %v", g1)
	}
	if topics := g1["topics_preview"].([]any); len(topics) != 3 {
		t.Fatalf("topics_preview 应截断为 3 项, 实际 %v", topics)
	}

	// 查询群成员摘要（内存窗口补全 display_name）。
	status, env = doJSON(t, r, http.MethodGet, "/api/v1/member-facts/members?group_id=g1", token, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /member-facts/members 失败: %d %v", status, env)
	}
	members := env["data"].(map[string]any)["items"].([]any)
	if len(members) != 1 {
		t.Fatalf("g1 成员应有 1 人, 实际 %v", members)
	}
	m0 := members[0].(map[string]any)
	if m0["user_id"] != "u1" || m0["display_name"] != "热心群友" || m0["remark"] != "阿羽哥" || m0["fact_preview"] != "擅长后端架构" {
		t.Fatalf("群成员摘要字段不符: %v", m0)
	}

	// 查询私聊成员摘要。
	status, env = doJSON(t, r, http.MethodGet, "/api/v1/member-facts/members?group_id=", token, nil)
	if status != http.StatusOK {
		t.Fatalf("GET 私聊成员摘要失败: %d %v", status, env)
	}
	privMembers := env["data"].(map[string]any)["items"].([]any)
	if len(privMembers) != 1 || privMembers[0].(map[string]any)["user_id"] != "u9" {
		t.Fatalf("私聊成员摘要不符: %v", privMembers)
	}

	// 活跃会话列表应透出群备注。
	status, env = doJSON(t, r, http.MethodGet, "/api/v1/sessions", token, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /sessions 失败: %d %v", status, env)
	}
	sess := env["data"].(map[string]any)["items"].([]any)[0].(map[string]any)
	if sess["key"] != "g1" || sess["remark"] != "主开发群" {
		t.Fatalf("/sessions 应携带 remark, 实际 %v", sess)
	}
	if _, ok := data["private_sessions"].([]any); !ok {
		t.Fatalf("/groups/summary 应包含 private_sessions 数组, 实际 %v", data)
	}
}

type testDirSyncer struct {
	groupFn   func(context.Context, string) (string, error)
	privateFn func(context.Context, string) (string, error)
	memberFn  func(context.Context, string, string) (string, error)
}

func (s *testDirSyncer) SyncGroupName(ctx context.Context, gid string) (string, error) {
	if s.groupFn != nil {
		return s.groupFn(ctx, gid)
	}
	return "平台群-" + gid, nil
}

func (s *testDirSyncer) SyncPrivateName(ctx context.Context, uid string) (string, error) {
	if s.privateFn != nil {
		return s.privateFn(ctx, uid)
	}
	return "平台私聊-" + uid, nil
}

func (s *testDirSyncer) SyncMemberName(ctx context.Context, gid, uid string) (string, error) {
	if s.memberFn != nil {
		return s.memberFn(ctx, gid, uid)
	}
	return "平台成员-" + gid + "-" + uid, nil
}

func TestDirectorySyncRoute(t *testing.T) {
	store, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	t.Cleanup(func() { store.Close() })

	mgr := jwt.NewManager("test-secret", time.Hour)
	syncer := &testDirSyncer{}
	svc := admin.NewService(store, nil, mgr, admin.WithDirectorySyncer(syncer))
	r := NewRouter(svc, logsvc.New(nil), nil, mgr, writeTestWebDir(t))
	token := registerAndLogin(t, r)

	// 1. 正常同步（200）。
	status, env := doJSON(t, r, http.MethodPost, "/api/v1/directory/sync", token, map[string]any{
		"target_type": "group",
		"group_id":    "g1",
	})
	if status != http.StatusOK {
		t.Fatalf("POST /directory/sync 应返回 200, 实际 %d %v", status, env)
	}
	data := env["data"].(map[string]any)
	if data["name"] != "平台群-g1" || data["remark"] != "" {
		t.Fatalf("同步响应不符: %v", data)
	}

	// 2. 冷却期内重复同步同一目标 → 429。
	status, env = doJSON(t, r, http.MethodPost, "/api/v1/directory/sync", token, map[string]any{
		"target_type": "group",
		"group_id":    "g1",
	})
	if status != http.StatusTooManyRequests {
		t.Fatalf("冷却期内重复同步应返回 429, 实际 %d %v", status, env)
	}

	// 3. 参数校验失败 → 400。
	status, _ = doJSON(t, r, http.MethodPost, "/api/v1/directory/sync", token, map[string]any{
		"target_type": "unknown",
	})
	if status != http.StatusBadRequest {
		t.Fatalf("非法 target_type 应返回 400, 实际 %d", status)
	}

	// 4. 平台接口失败 → 502 且透传中文原因。
	syncer.privateFn = func(context.Context, string) (string, error) {
		return "", entity.DirectorySyncErrorf("应用未开通白名单权限，请点击「更改」手动设置名称")
	}
	status, env = doJSON(t, r, http.MethodPost, "/api/v1/directory/sync", token, map[string]any{
		"target_type": "private",
		"user_id":     "u1",
	})
	if status != http.StatusBadGateway || !strings.Contains(env["message"].(string), "白名单权限") {
		t.Fatalf("平台失败应返回 502 与中文原因, 实际 %d %v", status, env)
	}
}
