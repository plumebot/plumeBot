package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"plumebot/internal/domain/entity"
	"plumebot/internal/infra/sqlite"
	"plumebot/internal/service/control"
	"plumebot/internal/service/memory"
	"plumebot/pkg/config"
	"plumebot/pkg/logger"
)

func TestListenAdminPortRetryAndFallback(t *testing.T) {
	t.Run("起始端口短暂占用释放后原端口恢复不漂移", func(t *testing.T) {
		holder, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		_, portStr, _ := net.SplitHostPort(holder.Addr().String())
		port, err := strconv.Atoi(portStr)
		if err != nil {
			_ = holder.Close()
			t.Fatal(err)
		}

		go func() {
			time.Sleep(60 * time.Millisecond)
			_ = holder.Close()
		}()

		l, addr := listenAdminPort(port, port+5, 6, 30*time.Millisecond)
		if l == nil {
			t.Fatalf("期望在重试窗口内绑定起始端口 %d", port)
		}
		defer l.Close()

		want := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
		if addr != want {
			t.Fatalf("监听地址 = %q，期望保持起始端口 %q", addr, want)
		}
	})

	t.Run("起始端口持续占用时顺延下一个端口", func(t *testing.T) {
		holder, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer holder.Close()

		_, portStr, _ := net.SplitHostPort(holder.Addr().String())
		port, err := strconv.Atoi(portStr)
		if err != nil {
			t.Fatal(err)
		}

		l, addr := listenAdminPort(port, port+10, 2, 10*time.Millisecond)
		if l == nil {
			t.Fatalf("起始端口持续占用时应顺延到后续可用端口")
		}
		defer l.Close()

		heldAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
		if addr == heldAddr {
			t.Fatalf("不应监听到仍被占用的地址 %q", addr)
		}
	})
}

func TestResolveAdminWebDir(t *testing.T) {
	t.Run("显式配置优先于一切候选目录", func(t *testing.T) {
		root := t.TempDir()
		customDir := filepath.Join(root, "custom-web")
		if err := os.MkdirAll(customDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(customDir, "index.html"), []byte("ok"), 0o644); err != nil {
			t.Fatal(err)
		}
		dir, found := resolveAdminWebDirFrom(customDir, filepath.Join(root, "bot.exe"), root)
		if dir != customDir || !found {
			t.Fatalf("got=(%q, %v), want=(%q, true)", dir, found, customDir)
		}
	})

	t.Run("显式配置指向未构建Vite源码目录时标记found=false", func(t *testing.T) {
		root := t.TempDir()
		srcDir := filepath.Join(root, "web")
		if err := os.MkdirAll(srcDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(srcDir, "index.html"), []byte(`<script type="module" src="/src/main.js"></script>`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(srcDir, "vite.config.js"), []byte(`export default {}`), 0o644); err != nil {
			t.Fatal(err)
		}
		dir, found := resolveAdminWebDirFrom(srcDir, filepath.Join(root, "bot.exe"), root)
		if dir != srcDir || found {
			t.Fatalf("got=(%q, %v), want=(%q, false)", dir, found, srcDir)
		}
	})

	t.Run("可执行文件同级web优先于工作目录web/dist", func(t *testing.T) {
		root := t.TempDir()
		exeDir := filepath.Join(root, "bin")
		exeWeb := filepath.Join(exeDir, "web")
		workDir := filepath.Join(root, "repo")
		distDir := filepath.Join(workDir, "web", "dist")
		for _, d := range []string{exeWeb, distDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(d, "index.html"), []byte("ok"), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		dir, found := resolveAdminWebDirFrom("", filepath.Join(exeDir, "bot.exe"), workDir)
		if dir != exeWeb || !found {
			t.Fatalf("got=(%q, %v), want=(%q, true)", dir, found, exeWeb)
		}
	})

	t.Run("仓库根目录编译bot.exe且存在Vite源码web时跳过源码目录命中web/dist", func(t *testing.T) {
		root := t.TempDir()
		workDir := filepath.Join(root, "repo")
		srcWeb := filepath.Join(workDir, "web")
		distDir := filepath.Join(srcWeb, "dist")
		for _, d := range []string{srcWeb, distDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(srcWeb, "index.html"), []byte(`<script type="module" src="/src/main.js"></script>`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(srcWeb, "vite.config.js"), []byte(`export default {}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(distDir, "index.html"), []byte("built"), 0o644); err != nil {
			t.Fatal(err)
		}

		dir, found := resolveAdminWebDirFrom("", filepath.Join(workDir, "bot.exe"), workDir)
		if dir != distDir || !found {
			t.Fatalf("got=(%q, %v), want=(%q, true)", dir, found, distDir)
		}
	})

	t.Run("本地开发回退到web/dist", func(t *testing.T) {
		root := t.TempDir()
		exeDir := filepath.Join(root, "bin")
		if err := os.MkdirAll(exeDir, 0o755); err != nil {
			t.Fatal(err)
		}
		workDir := filepath.Join(root, "repo")
		distDir := filepath.Join(workDir, "web", "dist")
		if err := os.MkdirAll(distDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(distDir, "index.html"), []byte("ok"), 0o644); err != nil {
			t.Fatal(err)
		}

		dir, found := resolveAdminWebDirFrom("", filepath.Join(exeDir, "bot.exe"), workDir)
		if dir != distDir || !found {
			t.Fatalf("got=(%q, %v), want=(%q, true)", dir, found, distDir)
		}
	})

	t.Run("仅存在Vite源码web而未构建web/dist时标记found=false", func(t *testing.T) {
		root := t.TempDir()
		workDir := filepath.Join(root, "repo")
		srcWeb := filepath.Join(workDir, "web")
		if err := os.MkdirAll(srcWeb, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(srcWeb, "index.html"), []byte(`<script type="module" src="/src/main.js"></script>`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(srcWeb, "vite.config.js"), []byte(`export default {}`), 0o644); err != nil {
			t.Fatal(err)
		}

		dir, found := resolveAdminWebDirFrom("", filepath.Join(workDir, "bot.exe"), workDir)
		want := filepath.Join(workDir, "web", "dist")
		if dir != want || found {
			t.Fatalf("got=(%q, %v), want=(%q, false)", dir, found, want)
		}
	})

	t.Run("全部缺失时回退程序同级web且标记found=false", func(t *testing.T) {
		root := t.TempDir()
		exeDir := filepath.Join(root, "bin")
		workDir := filepath.Join(root, "empty")
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			t.Fatal(err)
		}

		dir, found := resolveAdminWebDirFrom("", filepath.Join(exeDir, "bot.exe"), workDir)
		want := filepath.Join(exeDir, "web")
		if dir != want || found {
			t.Fatalf("got=(%q, %v), want=(%q, false)", dir, found, want)
		}
	})
}

func TestPingWebServerAndEffectivePort(t *testing.T) {
	logger.Init(logger.Config{Level: "error", Dir: t.TempDir()})
	defer func() { _ = logger.Close() }()

	if got := adminEffectivePort(0); got != config.DefaultAdminPort {
		t.Fatalf("adminEffectivePort(0) = %d, want %d", got, config.DefaultAdminPort)
	}
	if got := adminEffectivePort(-1); got != config.DefaultAdminPort {
		t.Fatalf("adminEffectivePort(-1) = %d, want %d", got, config.DefaultAdminPort)
	}
	if got := adminEffectivePort(9500); got != 9500 {
		t.Fatalf("adminEffectivePort(9500) = %d, want 9500", got)
	}

	probeSrv := newWebServer("127.0.0.1:0")
	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	w := httptest.NewRecorder()
	probeSrv.Handler.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /ping status = %d, want 200", w.Code)
	}
	var pingBody map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &pingBody); err != nil || pingBody["message"] != "pong" {
		t.Fatalf("GET /ping body = %q, err=%v", w.Body.String(), err)
	}

	// 确认回退模式不暴露管理 API。
	apiReq := httptest.NewRequest(http.MethodGet, "/api/v1/auth/status", nil)
	apiW := httptest.NewRecorder()
	probeSrv.Handler.ServeHTTP(apiW, apiReq)
	if apiW.Code != http.StatusNotFound {
		t.Fatalf("回退模式不应暴露管理 API，status = %d", apiW.Code)
	}

	// 验证 startPingWeb 使用合法回环地址监听并可优雅关闭。
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, portStr, _ := net.SplitHostPort(probe.Addr().String())
	freePort, err := strconv.Atoi(portStr)
	_ = probe.Close()
	if err != nil {
		t.Fatal(err)
	}
	if freePort <= config.MaxAdminPort {
		srv := startPingWeb(freePort)
		if srv == nil {
			t.Fatalf("startPingWeb(%d) 返回 nil", freePort)
		}
		if host, _, err := net.SplitHostPort(srv.Addr); err != nil || host != "127.0.0.1" {
			t.Fatalf("startPingWeb Addr = %q, err=%v", srv.Addr, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := srv.Shutdown(ctx); err != nil {
			t.Fatalf("startPingWeb Shutdown 失败: %v", err)
		}
	}
}

func TestStartAdminWebWiresGroupConfigInvalidator(t *testing.T) {
	logDir := t.TempDir()
	logger.Init(logger.Config{Level: "error", Dir: logDir})
	defer func() { _ = logger.Close() }()

	dataDir := t.TempDir()
	store, err := sqlite.Open(dataDir)
	if err != nil {
		t.Fatalf("打开 SQLite 失败: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// 注入固定白天时钟，避免默认静默时段（23:00-07:00）导致测试随本地时间失败。
	daytime := time.Date(2026, 11, 28, 12, 0, 0, 0, time.Local)
	ctrlSvc := control.NewControlService(
		config.ControlConfig{Mode: "mention"},
		store,
		control.WithClock(func() time.Time { return daytime }),
	)
	memSvc := memory.NewMemoryService(memory.NewWindow(), store, nil, memory.BuilderConfig{AgentName: "PlumeBot"})

	cfg := config.Config{
		Admin: config.AdminConfig{
			Enabled:         true,
			Port:            config.DefaultAdminPort,
			JWTSecret:       "test-secret-key-for-admin-web-wiring",
			TokenTTLSeconds: 3600,
			WebDir:          t.TempDir(),
		},
	}

	handler := buildAdminWebHandler(
		cfg,
		cfg,
		entity.PlatformOneBot,
		entity.PlatformOneBot,
		dataDir,
		filepath.Join(t.TempDir(), "bot.exe"),
		store,
		memSvc,
		ctrlSvc,
		nil,
		nil,
		nil,
		nil,
	)

	// 1. 注册管理员拿 token。
	regBody, _ := json.Marshal(map[string]string{"username": "admin", "password": "password123"})
	regReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/register", bytes.NewReader(regBody))
	regReq.Header.Set("Content-Type", "application/json")
	regW := httptest.NewRecorder()
	handler.ServeHTTP(regW, regReq)
	if regW.Code != http.StatusOK {
		t.Fatalf("注册失败 status=%d body=%s", regW.Code, regW.Body.String())
	}
	var regResp struct {
		Data struct {
			Token string `json:"token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(regW.Body.Bytes(), &regResp); err != nil || regResp.Data.Token == "" {
		t.Fatalf("解析 token 失败: err=%v body=%s", err, regW.Body.String())
	}

	// 2. 先让 ControlService 缓存 g1=mention。
	ctx := context.Background()
	msg := entity.Message{
		MessageID:   "m1",
		GroupID:     "g1",
		UserID:      "u1",
		MessageType: "group",
		Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: "这是一条足够长的测试群消息"}},
	}
	if dec, err := ctrlSvc.ShouldReply(ctx, msg); err != nil || dec.Reply {
		t.Fatalf("初始应为 mention 拦截, dec=%+v err=%v", dec, err)
	}

	// 3. 通过管理 HTTP 接口修改 g1 为 auto，验证主装配已注入 GroupConfigInvalidator 且 0ms 生效。
	putBody, _ := json.Marshal(map[string]any{"mode": "auto", "group_mgmt_enabled": 1})
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/groups/g1/config", bytes.NewReader(putBody))
	putReq.Header.Set("Content-Type", "application/json")
	putReq.Header.Set("Authorization", "Bearer "+regResp.Data.Token)
	putW := httptest.NewRecorder()
	handler.ServeHTTP(putW, putReq)
	if putW.Code != http.StatusOK {
		t.Fatalf("PUT 群配置失败 status=%d body=%s", putW.Code, putW.Body.String())
	}

	dec, err := ctrlSvc.ShouldReply(ctx, msg)
	if err != nil || !dec.Reply || dec.Reason != entity.DecisionReasonAutoPass {
		t.Fatalf("管理端修改配置后应即时失效缓存并切为 auto, dec=%+v err=%v", dec, err)
	}
}

func TestResolvePathEnvAndListenAdminPortOnHost(t *testing.T) {
	if got := resolveConfigPath(); got != "config.yaml" {
		t.Fatalf("默认 resolveConfigPath() = %q, want config.yaml", got)
	}
	if got := resolveDataDir(); got != "data" {
		t.Fatalf("默认 resolveDataDir() = %q, want data", got)
	}
	if got := resolvePluginsDir(); got != "./plugins" {
		t.Fatalf("默认 resolvePluginsDir() = %q, want ./plugins", got)
	}

	t.Setenv(envConfigPath, "/app/config/config.yaml")
	t.Setenv(envDataDir, "/app/data")
	t.Setenv(envPluginsDir, "/app/plugins")
	if got := resolveConfigPath(); got != "/app/config/config.yaml" {
		t.Fatalf("覆盖后 resolveConfigPath() = %q", got)
	}
	if got := resolveDataDir(); got != "/app/data" {
		t.Fatalf("覆盖后 resolveDataDir() = %q", got)
	}
	if got := resolvePluginsDir(); got != "/app/plugins" {
		t.Fatalf("覆盖后 resolvePluginsDir() = %q", got)
	}

	if got := adminEffectiveHost(""); got != config.DefaultAdminHost {
		t.Fatalf("adminEffectiveHost(\"\") = %q, want %q", got, config.DefaultAdminHost)
	}
	if got := adminEffectiveHost("0.0.0.0"); got != "0.0.0.0" {
		t.Fatalf("adminEffectiveHost(\"0.0.0.0\") = %q, want 0.0.0.0", got)
	}

	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, portStr, _ := net.SplitHostPort(probe.Addr().String())
	freePort, err := strconv.Atoi(portStr)
	_ = probe.Close()
	if err != nil {
		t.Fatal(err)
	}
	if freePort <= config.MaxAdminPort {
		l, addr := listenAdminPortOnHost("0.0.0.0", freePort, freePort+5, 1, 10*time.Millisecond)
		if l == nil {
			t.Fatalf("listenAdminPortOnHost(0.0.0.0, %d) 返回 nil", freePort)
		}
		_ = l.Close()
		host, _, splitErr := net.SplitHostPort(addr)
		if splitErr != nil || host != "0.0.0.0" {
			t.Fatalf("listenAdminPortOnHost addr = %q, err=%v", addr, splitErr)
		}
	}
}
