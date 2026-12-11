package qqbot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RomiChan/websocket"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/handler"
	"plumebot/internal/infra/sqlite"
	"plumebot/internal/service/agent"
	"plumebot/internal/service/control"
	"plumebot/internal/service/event"
	"plumebot/internal/service/memory"
	"plumebot/internal/service/plugin"
	"plumebot/pkg/config"
)

type fakeE2EAgent struct {
	mu      sync.Mutex
	prompts [][]entity.ChatMessage
	replyFn func([]entity.ChatMessage) string
}

func (a *fakeE2EAgent) Generate(_ context.Context, msgs []entity.ChatMessage) (string, error) {
	a.mu.Lock()
	a.prompts = append(a.prompts, msgs)
	fn := a.replyFn
	a.mu.Unlock()
	if fn != nil {
		return fn(msgs), nil
	}
	return "ok", nil
}

type fakeE2ESummarizer struct{}

func (fakeE2ESummarizer) Summarize(_ context.Context, _, _ string) (string, error) {
	return "", nil
}

func TestNewValidationDoesNotCreateIDMapOnMissingCredentials(t *testing.T) {
	dataDir := t.TempDir()
	_, err := New(config.QQBotConfig{AppID: "", ClientSecret: ""}, dataDir, nil)
	if err == nil || !strings.Contains(err.Error(), "qqbot.app_id") {
		t.Fatalf("expected app_id error, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dataDir, IDMapDBFileName)); !os.IsNotExist(statErr) {
		t.Fatalf("failed credential validation must not create qqbot_idmap.db, statErr=%v", statErr)
	}
}

func TestQQBotClientEndToEndMockLifecycle(t *testing.T) {
	var mu sync.Mutex
	var postedMsgs []sendMessageRequest
	replySentCh := make(chan sendMessageRequest, 4)

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	wsReady := make(chan struct{})
	var wsConnMu sync.Mutex
	var serverWS *websocket.Conn

	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		wsConnMu.Lock()
		serverWS = conn
		wsConnMu.Unlock()

		_ = conn.WriteJSON(map[string]any{
			"op": opHello,
			"d":  map[string]any{"heartbeat_interval": 200},
		})
		_, authRaw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var auth wsPayload
		if json.Unmarshal(authRaw, &auth) != nil || auth.Op != opIdentify {
			return
		}
		_ = conn.WriteJSON(map[string]any{
			"op": opDispatch,
			"s":  1,
			"t":  "READY",
			"d": map[string]any{
				"version":    1,
				"session_id": "sess-e2e-1",
				"user":       map[string]any{"id": "GW_BOT_888", "bot": true},
			},
		})
		close(wsReady)

		for {
			_, msgBytes, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var in wsPayload
			if json.Unmarshal(msgBytes, &in) == nil && in.Op == opHeartbeat {
				_ = conn.WriteJSON(map[string]any{"op": opHeartbeatACK})
			}
		}
	}))
	t.Cleanup(wsSrv.Close)
	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http")

	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"access_token":"tok-e2e-1","expires_in":7200}`)
	})
	mux.HandleFunc("/gateway", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"url":%q}`, wsURL)
	})
	mux.HandleFunc("/v2/groups/GRP_E2E_1/messages", func(w http.ResponseWriter, r *http.Request) {
		var req sendMessageRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		postedMsgs = append(postedMsgs, req)
		mu.Unlock()
		replySentCh <- req
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"resp-e2e"}`)
	})
	apiSrv := httptest.NewServer(mux)
	t.Cleanup(apiSrv.Close)

	dataDir := t.TempDir()
	store, err := sqlite.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	client, err := New(config.QQBotConfig{
		AppID:        "APP_E2E_1",
		ClientSecret: "SEC_E2E_1",
		Sandbox:      false,
	}, dataDir, store, ClientOptions{
		TokenOptions: &TokenSourceOptions{
			TokenURL:   apiSrv.URL + "/token",
			HTTPClient: apiSrv.Client(),
		},
		OpenAPIOptions: &OpenAPIOptions{
			BaseURL:    apiSrv.URL,
			HTTPClient: apiSrv.Client(),
		},
		GatewayOptions: &GatewayOptions{
			WorkerCount:    4,
			DrainTimeout:   2 * time.Second,
			InitialBackoff: 10 * time.Millisecond,
			MaxBackoff:     50 * time.Millisecond,
		},
	})
	if err != nil {
		t.Fatalf("New client failed: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	if client.Platform() != entity.PlatformQQBot {
		t.Fatalf("Platform = %q", client.Platform())
	}
	selfID := client.SelfID()
	if selfID != "80000000001" {
		t.Fatalf("first SelfID = %q, want 80000000001", selfID)
	}
	if err := client.Run(context.Background()); err == nil {
		t.Fatal("Run before BindHandlers should return error")
	}

	// 组装完整核心业务链（EventService / MemoryService / ControlService / FakeAgent），核心代码 0 改动。
	var agentCalls atomic.Int32
	var promptSeen string
	fakeAg := &fakeE2EAgent{
		replyFn: func(msgs []entity.ChatMessage) string {
			agentCalls.Add(1)
			var b strings.Builder
			for _, m := range msgs {
				for _, p := range m.Parts {
					b.WriteString(p.Text)
				}
				b.WriteByte('\n')
			}
			promptSeen = b.String()
			return "[" + selfID + "(PlumeBot)]: 你好小明"
		},
	}
	agentSvc := agent.NewAgentService(fakeAg)
	memSvc := memory.NewMemoryService(
		memory.NewWindow(),
		store,
		fakeE2ESummarizer{},
		memory.BuilderConfig{AgentName: "PlumeBot", DefaultPersona: "测试人设"},
		nil,
	)
	ctrlSvc := control.NewControlService(config.ControlConfig{Mode: "mention"}, store)
	pluginSvc := plugin.NewPluginService(nil)
	evSvc := event.NewEventService(agentSvc, memSvc, pluginSvc, ctrlSvc, config.MiddlewareConfig{
		SensitiveWords: []string{"违禁词测试"},
	}, selfID, "PlumeBot")

	client.BindHandlers(handler.NewMessageHandler(evSvc), handler.NewNoticeHandler(evSvc))

	runCtx, runCancel := context.WithCancel(context.Background())
	defer runCancel()
	runDone := make(chan error, 1)
	go func() {
		runDone <- client.Run(runCtx)
	}()

	select {
	case <-wsReady:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for WS READY")
	}

	// 1. 下发群聊 @ 消息，验证全链路：800... 映射 + 昵称渲染 + 出站剥除前缀 + 不拼接 <@openid> + msg_id/msg_seq。
	wsConnMu.Lock()
	ws := serverWS
	wsConnMu.Unlock()
	if err := ws.WriteJSON(map[string]any{
		"op": opDispatch,
		"s":  2,
		"t":  EventGroupAtMessageCreate,
		"d": map[string]any{
			"id":           "IN_E2E_MSG_1",
			"content":      " 今天天气怎样",
			"timestamp":    "2026-11-28T10:00:00Z",
			"group_openid": "GRP_E2E_1",
			"author": map[string]any{
				"member_openid":   "USR_E2E_X",
				"member_nickname": "小明",
				"member_role":     "member",
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	select {
	case out := <-replySentCh:
		if out.MsgID != "IN_E2E_MSG_1" || out.MsgSeq != 1 {
			t.Fatalf("unexpected passive reply header: %+v", out)
		}
		if out.Content != "你好小明" || strings.Contains(out.Content, "USR_E2E_X") {
			t.Fatalf("unexpected outbound content: %q", out.Content)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for E2E outbound reply")
	}

	if !strings.Contains(promptSeen, "(小明)]: 今天天气怎样") || strings.Contains(promptSeen, "USR_E2E_X") {
		t.Fatalf("prompt should contain 800...(小明) without raw openid leak, got:\n%s", promptSeen)
	}

	// 1b. 重复投递相同 RawMsgID 的网关帧（模拟网关重推或 Resume 补发）：应幂等短路，不触发第二次推理或发送。
	if err := ws.WriteJSON(map[string]any{
		"op": opDispatch,
		"s":  99,
		"t":  EventGroupAtMessageCreate,
		"d": map[string]any{
			"id":           "IN_E2E_MSG_1",
			"content":      " 今天天气怎样",
			"timestamp":    "2026-11-28T10:00:00Z",
			"group_openid": "GRP_E2E_1",
			"author": map[string]any{
				"member_openid":   "USR_E2E_X",
				"member_nickname": "小明",
				"member_role":     "member",
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// 2. 下发命中敏感词的消息，验证连接器发送固定文案被动回复。
	if err := ws.WriteJSON(map[string]any{
		"op": opDispatch,
		"s":  3,
		"t":  EventGroupAtMessageCreate,
		"d": map[string]any{
			"id":           "IN_E2E_MSG_2",
			"content":      "包含违禁词测试",
			"group_openid": "GRP_E2E_1",
			"author": map[string]any{
				"member_openid": "USR_E2E_X",
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	select {
	case out := <-replySentCh:
		if out.MsgID != "IN_E2E_MSG_2" || out.MsgSeq != 1 || out.Content != sensitiveWordReply {
			t.Fatalf("unexpected sensitive fixed reply: %+v", out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for sensitive fixed reply")
	}

	// 3. 验证 SessionContext 注入与 Close 幂等排空。
	grpShort, err := client.idmap.ResolveOrCreate(IDKindGroup, "GRP_E2E_1")
	if err != nil {
		t.Fatal(err)
	}
	sctx := client.SessionContext(context.Background(), entity.Session{GroupID: grpShort})
	if s, ok := domain.SenderFrom(sctx); !ok || s == nil {
		t.Fatal("SessionContext should inject Sender")
	}
	if gm, ok := domain.GroupManagerFrom(sctx); !ok || gm == nil {
		t.Fatal("SessionContext should inject GroupManager")
	}

	if err := client.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("second Close should be idempotent, got %v", err)
	}
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Run after Close returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not exit after Close")
	}
	if err := client.Run(context.Background()); !errors.Is(err, entity.ErrClosed) {
		t.Fatalf("Run after Close should return ErrClosed, got %v", err)
	}
	if agentCalls.Load() != 1 {
		t.Fatalf("duplicate RawMsgID should be deduplicated, expected 1 agent call, got %d", agentCalls.Load())
	}
	mu.Lock()
	totalPosted := len(postedMsgs)
	mu.Unlock()
	if totalPosted != 2 {
		t.Fatalf("expected 2 total outbound replies (1 agent + 1 sensitive), got %d", totalPosted)
	}
}

func TestMsgIDDedupRingEvictionAndEmptyBypass(t *testing.T) {
	var nilDedup *msgIDDedup
	if nilDedup.SeenOrAdd("m1") {
		t.Fatal("nil dedup should return false")
	}

	d := newMsgIDDedup(3)
	if d.SeenOrAdd("") || d.SeenOrAdd("") {
		t.Fatal("empty raw msg_id should never be deduplicated")
	}
	for _, id := range []string{"m1", "m2", "m3"} {
		if d.SeenOrAdd(id) {
			t.Fatalf("first SeenOrAdd(%q) should be false", id)
		}
	}
	if !d.SeenOrAdd("m1") || !d.SeenOrAdd("m2") {
		t.Fatal("duplicate m1/m2 within capacity should return true")
	}
	// 插入 m4 淘汰最旧的 m1；m2/m3 仍保留。
	if d.SeenOrAdd("m4") {
		t.Fatal("first SeenOrAdd(m4) should be false")
	}
	if !d.SeenOrAdd("m2") || !d.SeenOrAdd("m3") || !d.SeenOrAdd("m4") {
		t.Fatal("m2/m3/m4 should still be present after evicting m1")
	}
	// 再次插入 m1 应视为新消息（并淘汰 m2）。
	if d.SeenOrAdd("m1") {
		t.Fatal("evicted m1 should return false when seen again")
	}
	if d.SeenOrAdd("m2") {
		t.Fatal("evicted m2 should return false when seen again")
	}
}

func TestNewClientOpenAPIOptionsSandboxOverride(t *testing.T) {
	cfg := config.QQBotConfig{
		AppID:        "app-sb",
		ClientSecret: "sec-sb",
		Sandbox:      true,
	}

	cDefault, err := New(cfg, t.TempDir(), nil)
	if err != nil {
		t.Fatalf("New default sandbox client failed: %v", err)
	}
	defer cDefault.Close()
	if cDefault.api.BaseURL() != SandboxOpenAPIBaseURL {
		t.Fatalf("expected sandbox base URL %q, got %q", SandboxOpenAPIBaseURL, cDefault.api.BaseURL())
	}

	cOverride, err := New(cfg, t.TempDir(), nil, ClientOptions{
		OpenAPIOptions: &OpenAPIOptions{Sandbox: false},
	})
	if err != nil {
		t.Fatalf("New override client failed: %v", err)
	}
	defer cOverride.Close()
	if cOverride.api.BaseURL() != ProdOpenAPIBaseURL {
		t.Fatalf("OpenAPIOptions{Sandbox:false} should override cfg.Sandbox=true, got %q", cOverride.api.BaseURL())
	}
}

func TestQQBotClientGroupMessageCreateMentionE2E(t *testing.T) {
	replySentCh := make(chan sendMessageRequest, 4)

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	wsReady := make(chan struct{})
	var wsConnMu sync.Mutex
	var serverWS *websocket.Conn

	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		wsConnMu.Lock()
		serverWS = conn
		wsConnMu.Unlock()

		_ = conn.WriteJSON(map[string]any{
			"op": opHello,
			"d":  map[string]any{"heartbeat_interval": 200},
		})
		_, authRaw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var auth wsPayload
		if json.Unmarshal(authRaw, &auth) != nil || auth.Op != opIdentify {
			return
		}
		_ = conn.WriteJSON(map[string]any{
			"op": opDispatch,
			"s":  1,
			"t":  "READY",
			"d": map[string]any{
				"version":    1,
				"session_id": "sess-full-e2e",
				"user":       map[string]any{"id": "GW_BOT_888", "username": "PlumeBot", "bot": true},
			},
		})
		close(wsReady)

		for {
			_, msgBytes, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var in wsPayload
			if json.Unmarshal(msgBytes, &in) == nil && in.Op == opHeartbeat {
				_ = conn.WriteJSON(map[string]any{"op": opHeartbeatACK})
			}
		}
	}))
	t.Cleanup(wsSrv.Close)
	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http")

	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"access_token":"tok-full-e2e","expires_in":7200}`)
	})
	mux.HandleFunc("/gateway", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"url":%q}`, wsURL)
	})
	mux.HandleFunc("/v2/groups/GRP_FULL_E2E/messages", func(w http.ResponseWriter, r *http.Request) {
		var req sendMessageRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		replySentCh <- req
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"resp-full-e2e"}`)
	})
	apiSrv := httptest.NewServer(mux)
	t.Cleanup(apiSrv.Close)

	dataDir := t.TempDir()
	store, err := sqlite.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	client, err := New(config.QQBotConfig{
		AppID:        "APP_FULL_E2E",
		ClientSecret: "SEC_FULL_E2E",
	}, dataDir, store, ClientOptions{
		TokenOptions: &TokenSourceOptions{
			TokenURL:   apiSrv.URL + "/token",
			HTTPClient: apiSrv.Client(),
		},
		OpenAPIOptions: &OpenAPIOptions{
			BaseURL:    apiSrv.URL,
			HTTPClient: apiSrv.Client(),
		},
		GatewayOptions: &GatewayOptions{
			WorkerCount:    2,
			DrainTimeout:   2 * time.Second,
			InitialBackoff: 10 * time.Millisecond,
			MaxBackoff:     50 * time.Millisecond,
		},
	})
	if err != nil {
		t.Fatalf("New client failed: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	var agentCalls atomic.Int32
	var promptSeen string
	var promptMu sync.Mutex
	fakeAg := &fakeE2EAgent{
		replyFn: func(msgs []entity.ChatMessage) string {
			agentCalls.Add(1)
			var b strings.Builder
			for _, m := range msgs {
				for _, p := range m.Parts {
					b.WriteString(p.Text)
				}
				b.WriteByte('\n')
			}
			promptMu.Lock()
			promptSeen = b.String()
			promptMu.Unlock()
			return "我在呢"
		},
	}
	agentSvc := agent.NewAgentService(fakeAg)
	memSvc := memory.NewMemoryService(
		memory.NewWindow(),
		store,
		fakeE2ESummarizer{},
		memory.BuilderConfig{AgentName: "PlumeBot", DefaultPersona: "测试人设"},
		nil,
	)
	ctrlSvc := control.NewControlService(config.ControlConfig{Mode: "mention"}, store)
	pluginSvc := plugin.NewPluginService(nil)
	evSvc := event.NewEventService(agentSvc, memSvc, pluginSvc, ctrlSvc, config.MiddlewareConfig{}, client.SelfID(), "PlumeBot")

	client.BindHandlers(handler.NewMessageHandler(evSvc), handler.NewNoticeHandler(evSvc))

	runCtx, runCancel := context.WithCancel(context.Background())
	defer runCancel()
	runDone := make(chan error, 1)
	go func() {
		runDone <- client.Run(runCtx)
	}()

	select {
	case <-wsReady:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for WS READY")
	}

	wsConnMu.Lock()
	ws := serverWS
	wsConnMu.Unlock()

	// 1. 全量群聊 @bot（is_you: true，群维度 member_openid 与 appID/GW_BOT_888 不同）：应触发 AI 回复且不生成 [@800...]。
	if err := ws.WriteJSON(map[string]any{
		"op": opDispatch,
		"s":  2,
		"t":  EventGroupMessageCreate,
		"d": map[string]any{
			"id":           "FULL_MSG_AT_BOT",
			"content":      "<@BOT_GRP_OPENID_99> 你好呀",
			"timestamp":    "2026-12-11T10:00:00+08:00",
			"group_openid": "GRP_FULL_E2E",
			"author": map[string]any{
				"member_openid":   "USR_FULL_E2E",
				"member_nickname": "小红",
			},
			"mentions": []map[string]any{
				{
					"member_openid": "BOT_GRP_OPENID_99",
					"username":      "PlumeBot",
					"bot":           true,
					"is_you":        true,
				},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	select {
	case out := <-replySentCh:
		if out.MsgID != "FULL_MSG_AT_BOT" || out.Content != "我在呢" {
			t.Fatalf("unexpected outbound reply: %+v", out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for GROUP_MESSAGE_CREATE @bot reply")
	}

	promptMu.Lock()
	gotPrompt := promptSeen
	promptMu.Unlock()
	if !strings.Contains(gotPrompt, "(小红)]: 你好呀") ||
		strings.Contains(gotPrompt, "[@800") ||
		strings.Contains(gotPrompt, "BOT_GRP_OPENID_99") {
		t.Fatalf("prompt should strip @bot without [@800...] or raw openid, got:\n%s", gotPrompt)
	}

	if recs, err := client.idmap.LookupByOpenID("BOT_GRP_OPENID_99"); err != nil || len(recs) != 0 {
		t.Fatalf("BOT_GRP_OPENID_99 should not be stored in idmap, recs=%+v err=%v", recs, err)
	}

	// 2. 下发普通群消息与 @其他机器人（is_you: false）：mention 模式下不应触发 AI 回复。
	for _, ev := range []map[string]any{
		{
			"op": opDispatch,
			"s":  3,
			"t":  EventGroupMessageCreate,
			"d": map[string]any{
				"id":           "FULL_MSG_PLAIN",
				"content":      "普通群聊消息",
				"group_openid": "GRP_FULL_E2E",
				"author":       map[string]any{"member_openid": "USR_FULL_E2E"},
			},
		},
		{
			"op": opDispatch,
			"s":  4,
			"t":  EventGroupMessageCreate,
			"d": map[string]any{
				"id":           "FULL_MSG_OTHER_BOT",
				"content":      "<@OTHER_BOT_99> 你好",
				"group_openid": "GRP_FULL_E2E",
				"author":       map[string]any{"member_openid": "USR_FULL_E2E"},
				"mentions": []map[string]any{
					{"member_openid": "OTHER_BOT_99", "username": "OtherBot", "bot": true, "is_you": false},
				},
			},
		},
	} {
		if err := ws.WriteJSON(ev); err != nil {
			t.Fatal(err)
		}
	}

	if err := client.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Run after Close returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not exit after Close")
	}

	if agentCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 agent call, got %d", agentCalls.Load())
	}
}
