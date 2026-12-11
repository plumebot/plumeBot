package qqbot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/RomiChan/websocket"
)

func newMockGatewayStack(
	t *testing.T,
	wsHandler func(w http.ResponseWriter, r *http.Request),
	handler DispatchHandler,
	gwOpts GatewayOptions,
) *Gateway {
	t.Helper()

	wsSrv := httptest.NewServer(http.HandlerFunc(wsHandler))
	t.Cleanup(wsSrv.Close)

	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http")

	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"access_token":"gw-token-abc","expires_in":7200}`)
	})
	mux.HandleFunc("/gateway", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"url":%q}`, wsURL)
	})
	apiSrv := httptest.NewServer(mux)
	t.Cleanup(apiSrv.Close)

	ts, err := NewTokenSource("app-gw", "secret-gw", TokenSourceOptions{
		TokenURL:   apiSrv.URL + "/token",
		HTTPClient: apiSrv.Client(),
	})
	if err != nil {
		t.Fatalf("NewTokenSource: %v", err)
	}
	apiClient, err := NewOpenAPIClient("app-gw", ts, OpenAPIOptions{
		BaseURL:    apiSrv.URL,
		HTTPClient: apiSrv.Client(),
	})
	if err != nil {
		t.Fatalf("NewOpenAPIClient: %v", err)
	}

	gw, err := NewGateway(apiClient, ts, handler, gwOpts)
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	t.Cleanup(func() { _ = gw.Close() })
	return gw
}

func TestGatewayIdentifyReadyAsyncHeartbeatAndGracefulDrain(t *testing.T) {
	idMap, err := OpenIDMap(filepath.Join(t.TempDir(), "data"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = idMap.Close() })

	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

	var (
		gotIdentifyIntents atomic.Int64
		gotHeartbeatACks   atomic.Int32
		gotClose1000       atomic.Bool
		identifyTokenOK    atomic.Bool
	)
	closeFrameReceived := make(chan struct{})
	var closeOnce sync.Once

	workerEntered := make(chan DispatchEvent, 1)
	allowWorkerFinish := make(chan struct{})
	var allowOnce sync.Once
	closeAllowWorker := func() {
		allowOnce.Do(func() { close(allowWorkerFinish) })
	}
	t.Cleanup(closeAllowWorker)
	var workerFinishedBeforeClose atomic.Bool

	var gw *Gateway
	gw = newMockGatewayStack(t, func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		var writeMu sync.Mutex
		sendJSON := func(v any) error {
			writeMu.Lock()
			defer writeMu.Unlock()
			return conn.WriteJSON(v)
		}

		// 1. 下发 op=10 Hello（心跳周期 30ms）
		_ = sendJSON(map[string]any{
			"op": opHello,
			"d":  map[string]any{"heartbeat_interval": 30},
		})

		// 2. 读取客户端首帧 op=2 Identify
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var frame wsPayload
		if err := json.Unmarshal(raw, &frame); err != nil || frame.Op != opIdentify {
			t.Errorf("expected op=2 Identify, got op=%d err=%v", frame.Op, err)
			return
		}
		var ident identifyPayload
		_ = json.Unmarshal(frame.D, &ident)
		gotIdentifyIntents.Store(int64(ident.Intents))
		if ident.Token == "QQBot gw-token-abc" && ident.Shard == [2]int{0, 1} {
			identifyTokenOK.Store(true)
		}

		// 3. 下发 READY（s=1）与紧随其后的慢处理业务事件（s=2）
		_ = sendJSON(map[string]any{
			"op": opDispatch,
			"s":  1,
			"t":  "READY",
			"d": map[string]any{
				"version":    1,
				"session_id": "sess-ready-001",
				"user": map[string]any{
					"id":       "bot-gateway-uid-777",
					"username": "PlumeBot",
					"bot":      true,
				},
			},
		})
		// 主动探测一次服务端 op=1 心跳请求
		_ = sendJSON(map[string]any{"op": opHeartbeat})

		_ = sendJSON(map[string]any{
			"op": opDispatch,
			"s":  2,
			"t":  "GROUP_AT_MESSAGE_CREATE",
			"d":  map[string]any{"id": "MSG_1", "content": "slow task"},
		})

		for {
			_, msgBytes, readErr := conn.ReadMessage()
			if readErr != nil {
				if ce, ok := readErr.(*websocket.CloseError); ok && ce.Code == websocket.CloseNormalClosure {
					gotClose1000.Store(true)
					closeOnce.Do(func() { close(closeFrameReceived) })
				}
				return
			}
			var in wsPayload
			if json.Unmarshal(msgBytes, &in) == nil && in.Op == opHeartbeat {
				gotHeartbeatACks.Add(1)
				_ = sendJSON(map[string]any{"op": opHeartbeatACK})
			}
		}
	}, func(_ context.Context, ev DispatchEvent) {
		if ev.Type != "GROUP_AT_MESSAGE_CREATE" {
			return
		}
		workerEntered <- ev
		<-allowWorkerFinish
		// 验证在 Run 返回并调用 idMap.Close() 之前，在途 Worker 仍可安全读写 idmap。
		if _, err := idMap.ResolveOrCreate(IDKindUser, "INFLIGHT_USER_OPENID"); err == nil {
			workerFinishedBeforeClose.Store(true)
		}
	}, GatewayOptions{
		WorkerCount:    4,
		DrainTimeout:   2 * time.Second,
		InitialBackoff: 20 * time.Millisecond,
		MaxBackoff:     100 * time.Millisecond,
	})

	runCtx, runCancel := context.WithCancel(context.Background())
	t.Cleanup(runCancel)
	runDone := make(chan error, 1)
	go func() {
		runDone <- gw.Run(runCtx)
	}()

	var captured DispatchEvent
	select {
	case captured = <-workerEntered:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async GROUP_AT_MESSAGE_CREATE dispatch")
	}

	// 验证 READY 已在读循环中同步记录 session_id、bot_user_id 与 bot_username，紧随其后的消息事件立即可见。
	if captured.SessionID != "sess-ready-001" || captured.BotUserID != "bot-gateway-uid-777" || captured.BotUsername != "PlumeBot" {
		t.Fatalf("READY state was not synchronously visible to next dispatch: %+v", captured)
	}
	if gw.SessionID() != "sess-ready-001" || gw.BotUserID() != "bot-gateway-uid-777" || gw.BotUsername() != "PlumeBot" {
		t.Fatalf("Gateway getters mismatch: session=%q botUID=%q botUsername=%q", gw.SessionID(), gw.BotUserID(), gw.BotUsername())
	}
	if gotIdentifyIntents.Load() != IntentGroupAndC2C || !identifyTokenOK.Load() {
		t.Fatalf("Identify payload mismatch: intents=%d tokenOK=%v", gotIdentifyIntents.Load(), identifyTokenOK.Load())
	}

	// Worker 故意阻塞 110ms（超过 3 个心跳周期）：验证 WS 读循环未被阻塞且心跳正常收发！
	time.Sleep(110 * time.Millisecond)
	if gotHeartbeatACks.Load() < 2 {
		t.Fatalf("expected heartbeats to continue while dispatch worker is busy, got %d heartbeats", gotHeartbeatACks.Load())
	}

	// 取消 runCtx：应立即向服务端发送 1000 Close 帧，但 Run 必须等待在途 Worker 完成后才返回！
	runCancel()

	select {
	case <-closeFrameReceived:
	case <-time.After(1 * time.Second):
		t.Fatal("expected WebSocket server to receive 1000 NormalClosure frame on ctx cancel")
	}
	if !gotClose1000.Load() {
		t.Fatal("expected CloseNormalClosure (1000)")
	}

	select {
	case err := <-runDone:
		t.Fatalf("Gateway.Run exited prematurely before in-flight worker finished (err=%v)", err)
	case <-time.After(30 * time.Millisecond):
		// 符合预期：Run 仍在等待在途 Worker 排空。
	}

	closeAllowWorker()

	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Gateway.Run returned unexpected error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Gateway.Run to exit after worker finished")
	}

	if !workerFinishedBeforeClose.Load() {
		t.Fatal("expected in-flight worker to finish accessing idMap before Run returned")
	}
	if err := idMap.Close(); err != nil {
		t.Fatalf("idMap.Close failed after Run drained: %v", err)
	}
}

func TestGatewayReconnectResumeInvalidSessionAndHeartbeatTimeout(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

	var connSeq atomic.Int32
	var mu sync.Mutex
	var authOps []int
	var resumedSessionID string
	var resumedSeq int64
	var invalidBackoffTimes []time.Time

	allStagesDone := make(chan struct{})
	var doneOnce sync.Once

	gw := newMockGatewayStack(t, func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		idx := connSeq.Add(1)
		_ = conn.WriteJSON(map[string]any{
			"op": opHello,
			"d":  map[string]any{"heartbeat_interval": 25},
		})

		_, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var auth wsPayload
		if err := json.Unmarshal(raw, &auth); err != nil {
			return
		}

		mu.Lock()
		authOps = append(authOps, auth.Op)
		mu.Unlock()

		switch idx {
		case 1:
			// 第 1 次连接：收到 op=2 Identify → 下发 READY (s=5) → 下发 op=7 Reconnect 要求客户端 Resume。
			_ = conn.WriteJSON(map[string]any{
				"op": opDispatch,
				"s":  5,
				"t":  "READY",
				"d": map[string]any{
					"version":    1,
					"session_id": "sess-stage-1",
					"user":       map[string]any{"id": "bot-u-1", "username": "Bot", "bot": true},
				},
			})
			_ = conn.WriteJSON(map[string]any{"op": opReconnect})
			time.Sleep(50 * time.Millisecond)

		case 2:
			// 第 2 次连接：应收到 op=6 Resume（携带 sess-stage-1 与 seq=5），随后测试心跳超时断线（不回 op=11 ACK）。
			if auth.Op == opResume {
				var rp resumePayload
				_ = json.Unmarshal(auth.D, &rp)
				mu.Lock()
				resumedSessionID = rp.SessionID
				resumedSeq = rp.Seq
				mu.Unlock()
			}
			_ = conn.WriteJSON(map[string]any{
				"op": opDispatch,
				"s":  6,
				"t":  "RESUMED",
				"d":  map[string]any{},
			})
			// 故意静默不回任何 op=11 Heartbeat ACK，等待客户端连续两个心跳周期未收 ACK 主动断开！
			for {
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
			}

		case 3:
			// 第 3 次连接：心跳超时断线后客户端仍应发 op=6 Resume (seq=6)；服务端回 op=9 Invalid Session！
			mu.Lock()
			invalidBackoffTimes = append(invalidBackoffTimes, time.Now())
			mu.Unlock()
			_ = conn.WriteJSON(map[string]any{"op": opInvalidSession, "d": false})
			time.Sleep(50 * time.Millisecond)

		case 4:
			// 第 4 次连接：op=9 清空会话后客户端必须重新发 op=2 Identify；再回一次 op=9 验证退避递增！
			mu.Lock()
			invalidBackoffTimes = append(invalidBackoffTimes, time.Now())
			mu.Unlock()
			_ = conn.WriteJSON(map[string]any{"op": opInvalidSession, "d": false})
			time.Sleep(50 * time.Millisecond)

		case 5:
			// 第 5 次连接：再次 op=2 Identify 成功建立新会话。
			mu.Lock()
			invalidBackoffTimes = append(invalidBackoffTimes, time.Now())
			mu.Unlock()
			_ = conn.WriteJSON(map[string]any{
				"op": opDispatch,
				"s":  1,
				"t":  "READY",
				"d": map[string]any{
					"version":    1,
					"session_id": "sess-stage-final",
					"user":       map[string]any{"id": "bot-u-2", "username": "Bot", "bot": true},
				},
			})
			doneOnce.Do(func() { close(allStagesDone) })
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
		}
	}, nil, GatewayOptions{
		InitialBackoff: 35 * time.Millisecond,
		MaxBackoff:     140 * time.Millisecond,
		ReconnectDelay: 10 * time.Millisecond,
	})

	runCtx, runCancel := context.WithCancel(context.Background())
	t.Cleanup(runCancel)
	runDone := make(chan error, 1)
	go func() {
		runDone <- gw.Run(runCtx)
	}()

	select {
	case <-allStagesDone:
	case <-time.After(4 * time.Second):
		runCancel()
		t.Fatal("timed out waiting for gateway state machine transitions")
	}

	waitForGatewayState(t, time.Second, func() bool {
		return gw.SessionID() == "sess-stage-final" && gw.BotUserID() == "bot-u-2"
	})

	runCancel()
	if err := <-runDone; err != nil {
		t.Fatalf("Gateway.Run returned error: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()

	wantOps := []int{opIdentify, opResume, opResume, opIdentify, opIdentify}
	if len(authOps) < len(wantOps) {
		t.Fatalf("expected at least %d connections, got %v", len(wantOps), authOps)
	}
	for i, want := range wantOps {
		if authOps[i] != want {
			t.Fatalf("connection %d expected auth op=%d, got %d (full=%v)", i+1, want, authOps[i], authOps)
		}
	}
	if resumedSessionID != "sess-stage-1" || resumedSeq != 5 {
		t.Fatalf("connection 2 Resume payload mismatch: session=%q seq=%d", resumedSessionID, resumedSeq)
	}
	if len(invalidBackoffTimes) == 3 {
		gap1 := invalidBackoffTimes[1].Sub(invalidBackoffTimes[0])
		gap2 := invalidBackoffTimes[2].Sub(invalidBackoffTimes[1])
		if gap1 < 25*time.Millisecond || gap2 < 55*time.Millisecond {
			t.Fatalf("expected exponential backoff ~35ms then ~70ms on consecutive InvalidSession, got gap1=%v gap2=%v", gap1, gap2)
		}
	}
}

func waitForGatewayState(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for gateway state condition", timeout)
}

func TestGatewayCloseCodes4004And4006AndMalformedReady(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

	var (
		connSeq     atomic.Int32
		tokenSeq    atomic.Int32
		mu          sync.Mutex
		authOps     []int
		identTokens []string
	)
	finalReady := make(chan struct{})
	var finalOnce sync.Once

	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		idx := connSeq.Add(1)
		_ = conn.WriteJSON(map[string]any{
			"op": opHello,
			"d":  map[string]any{"heartbeat_interval": 100},
		})

		_, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var auth wsPayload
		if err := json.Unmarshal(raw, &auth); err != nil {
			return
		}
		var tokUsed string
		if auth.Op == opIdentify {
			var idp identifyPayload
			_ = json.Unmarshal(auth.D, &idp)
			tokUsed = idp.Token
		} else if auth.Op == opResume {
			var rp resumePayload
			_ = json.Unmarshal(auth.D, &rp)
			tokUsed = rp.Token
		}
		mu.Lock()
		authOps = append(authOps, auth.Op)
		identTokens = append(identTokens, tokUsed)
		mu.Unlock()

		switch idx {
		case 1:
			// 连接 1：READY 缺少 session_id，客户端必须主动断开并清空会话重连。
			_ = conn.WriteJSON(map[string]any{
				"op": opDispatch,
				"s":  1,
				"t":  "READY",
				"d": map[string]any{
					"version":    1,
					"session_id": "",
					"user":       map[string]any{"id": "bot-bad"},
				},
			})
			for {
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
			}

		case 2:
			// 连接 2：正常 READY 后服务端以 Close 4006 断开，客户端应清空会话避免死循环 Resume。
			_ = conn.WriteJSON(map[string]any{
				"op": opDispatch,
				"s":  2,
				"t":  "READY",
				"d": map[string]any{
					"version":    1,
					"session_id": "sess-4006",
					"user":       map[string]any{"id": "bot-u-1"},
				},
			})
			time.Sleep(15 * time.Millisecond)
			_ = conn.WriteControl(
				websocket.CloseMessage,
				websocket.FormatCloseMessage(wsCloseInvalidSession, "invalid session"),
				time.Now().Add(time.Second),
			)

		case 3:
			// 连接 3：服务端以 Close 4004 鉴权失败断开，客户端应 Invalidate token 并重刷后再 Identify。
			_ = conn.WriteControl(
				websocket.CloseMessage,
				websocket.FormatCloseMessage(wsCloseAuthFailed, "auth failed"),
				time.Now().Add(time.Second),
			)

		case 4:
			// 连接 4：使用刷新后的新 token 建立会话。
			_ = conn.WriteJSON(map[string]any{
				"op": opDispatch,
				"s":  3,
				"t":  "READY",
				"d": map[string]any{
					"version":    1,
					"session_id": "sess-close-final",
					"user":       map[string]any{"id": "bot-u-final"},
				},
			})
			finalOnce.Do(func() { close(finalReady) })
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
		}
	}))
	t.Cleanup(wsSrv.Close)

	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http")

	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		n := tokenSeq.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"access_token":"gw-tok-%d","expires_in":7200}`, n)
	})
	mux.HandleFunc("/gateway", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"url":%q}`, wsURL)
	})
	apiSrv := httptest.NewServer(mux)
	t.Cleanup(apiSrv.Close)

	ts, err := NewTokenSource("app-close", "sec-close", TokenSourceOptions{
		TokenURL:   apiSrv.URL + "/token",
		HTTPClient: apiSrv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	apiClient, err := NewOpenAPIClient("app-close", ts, OpenAPIOptions{
		BaseURL:    apiSrv.URL,
		HTTPClient: apiSrv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}

	var dispatched atomic.Int32
	gw, err := NewGateway(apiClient, ts, func(_ context.Context, _ DispatchEvent) {
		dispatched.Add(1)
	}, GatewayOptions{
		InitialBackoff: 15 * time.Millisecond,
		MaxBackoff:     50 * time.Millisecond,
		ReconnectDelay: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gw.Close() })

	runCtx, runCancel := context.WithCancel(context.Background())
	defer runCancel()
	runDone := make(chan error, 1)
	go func() {
		runDone <- gw.Run(runCtx)
	}()

	select {
	case <-finalReady:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for close-code recovery flow")
	}

	waitForGatewayState(t, time.Second, func() bool {
		return gw.SessionID() == "sess-close-final" && gw.BotUserID() == "bot-u-final"
	})

	runCancel()
	if err := <-runDone; err != nil {
		t.Fatalf("Gateway.Run returned error: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()

	wantOps := []int{opIdentify, opIdentify, opIdentify, opIdentify}
	if len(authOps) != len(wantOps) {
		t.Fatalf("expected 4 connections with Identify, got ops=%v tokens=%v", authOps, identTokens)
	}
	for i, want := range wantOps {
		if authOps[i] != want {
			t.Fatalf("conn %d expected op=%d, got %d", i+1, want, authOps[i])
		}
	}
	if identTokens[0] != "QQBot gw-tok-1" || identTokens[3] != "QQBot gw-tok-2" {
		t.Fatalf("expected token refresh after 4004 close, got tokens=%v", identTokens)
	}
	if tokenSeq.Load() != 2 {
		t.Fatalf("expected 2 token requests (initial + after 4004), got %d", tokenSeq.Load())
	}
	if dispatched.Load() != 0 {
		t.Fatalf("expected READY/RESUMED control events not to be dispatched to worker, got %d", dispatched.Load())
	}
}

func TestGatewayCloseInterruptsBlockedGatewayURL(t *testing.T) {
	inGateway := make(chan struct{})
	var gwOnce sync.Once

	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"access_token":"gw-tok-block","expires_in":7200}`)
	})
	mux.HandleFunc("/gateway", func(w http.ResponseWriter, r *http.Request) {
		gwOnce.Do(func() { close(inGateway) })
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			_, _ = fmt.Fprint(w, `{"url":"ws://127.0.0.1:1/unused"}`)
		}
	})
	apiSrv := httptest.NewServer(mux)
	t.Cleanup(apiSrv.Close)

	ts, err := NewTokenSource("app-blk", "sec-blk", TokenSourceOptions{
		TokenURL:   apiSrv.URL + "/token",
		HTTPClient: apiSrv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	apiClient, err := NewOpenAPIClient("app-blk", ts, OpenAPIOptions{
		BaseURL:    apiSrv.URL,
		HTTPClient: apiSrv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}

	gw, err := NewGateway(apiClient, ts, nil)
	if err != nil {
		t.Fatal(err)
	}

	runDone := make(chan error, 1)
	go func() {
		runDone <- gw.Run(context.Background())
	}()

	select {
	case <-inGateway:
	case <-time.After(2 * time.Second):
		_ = gw.Close()
		t.Fatal("timed out waiting for GatewayURL request")
	}

	if err := gw.Close(); err != nil {
		t.Fatalf("gw.Close failed: %v", err)
	}

	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Gateway.Run returned error after Close: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("Gateway.Close did not promptly interrupt blocked GatewayURL call")
	}
}

func TestGatewayURLCacheReuseAndSafetyInvalidation(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

	var (
		clockMu sync.Mutex
		curNow  = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curNow
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		curNow = curNow.Add(d)
		clockMu.Unlock()
	}

	// 预先构造一个立即关闭的测试端口，模拟缓存/下发失效节点触发 DialContext 握手报错。
	deadSrv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadWSURL := "ws" + strings.TrimPrefix(deadSrv.URL, "http")
	deadSrv.Close()

	var (
		gwCalls    atomic.Int32
		ws1ConnSeq atomic.Int32
		ws2ConnSeq atomic.Int32
		urlMu      sync.Mutex
		nextGWURL  string
	)
	setNextGWURL := func(u string) {
		urlMu.Lock()
		nextGWURL = u
		urlMu.Unlock()
	}

	recoveredOnWS2 := make(chan struct{})
	var recoveredOnce sync.Once

	wsSrv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		ws2ConnSeq.Add(1)
		_ = conn.WriteJSON(map[string]any{"op": opHello, "d": map[string]any{"heartbeat_interval": 200}})
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var auth wsPayload
		if json.Unmarshal(raw, &auth) != nil || auth.Op != opIdentify {
			t.Errorf("wsSrv2 expected op=2 Identify after opInvalidSession, got op=%d", auth.Op)
			return
		}
		_ = conn.WriteJSON(map[string]any{
			"op": opDispatch,
			"s":  1,
			"t":  "READY",
			"d": map[string]any{
				"version":    1,
				"session_id": "sess-cache-v2",
				"user":       map[string]any{"id": "bot-v2", "bot": true},
			},
		})
		recoveredOnce.Do(func() { close(recoveredOnWS2) })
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
	t.Cleanup(wsSrv2.Close)
	wsURL2 := "ws" + strings.TrimPrefix(wsSrv2.URL, "http")

	wsSrv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		stage := ws1ConnSeq.Add(1)
		_ = conn.WriteJSON(map[string]any{"op": opHello, "d": map[string]any{"heartbeat_interval": 200}})
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var auth wsPayload
		if err := json.Unmarshal(raw, &auth); err != nil {
			return
		}

		switch stage {
		case 1:
			if auth.Op != opIdentify || gwCalls.Load() != 1 {
				t.Errorf("stage 1 expected Identify with gwCalls=1, got op=%d gwCalls=%d", auth.Op, gwCalls.Load())
			}
			_ = conn.WriteJSON(map[string]any{
				"op": opDispatch,
				"s":  1,
				"t":  "READY",
				"d": map[string]any{
					"version":    1,
					"session_id": "sess-cache-1",
					"user":       map[string]any{"id": "bot-v1", "bot": true},
				},
			})
			time.Sleep(15 * time.Millisecond)
			// 5m 仍在 15m TTL 内，模拟闪断：下轮重连应直接命中缓存不查 /gateway。
			advance(5 * time.Minute)
			return

		case 2:
			if auth.Op != opResume || gwCalls.Load() != 1 {
				t.Errorf("stage 2 expected cached Resume with gwCalls=1, got op=%d gwCalls=%d", auth.Op, gwCalls.Load())
			}
			_ = conn.WriteJSON(map[string]any{"op": opDispatch, "s": 2, "t": "RESUMED", "d": map[string]any{}})
			time.Sleep(15 * time.Millisecond)
			// 推进至 +20m（超过 15m TTL），但下发 op=7 Reconnect：快速 Resume 仍应复用缓存不查 /gateway。
			advance(15 * time.Minute)
			_ = conn.WriteJSON(map[string]any{"op": opReconnect})
			time.Sleep(30 * time.Millisecond)
			return

		case 3:
			if auth.Op != opResume || gwCalls.Load() != 1 {
				t.Errorf("stage 3 expected opReconnect fast Resume with gwCalls=1, got op=%d gwCalls=%d", auth.Op, gwCalls.Load())
			}
			_ = conn.WriteJSON(map[string]any{"op": opDispatch, "s": 3, "t": "RESUMED", "d": map[string]any{}})
			time.Sleep(15 * time.Millisecond)
			// 推进至 +25m 后非 opReconnect 闪断：超过 15m TTL，下轮重连必须重新拉取 /gateway。
			advance(5 * time.Minute)
			return

		case 4:
			if auth.Op != opResume || gwCalls.Load() != 2 {
				t.Errorf("stage 4 expected TTL-expired refetch with gwCalls=2, got op=%d gwCalls=%d", auth.Op, gwCalls.Load())
			}
			_ = conn.WriteJSON(map[string]any{"op": opDispatch, "s": 4, "t": "RESUMED", "d": map[string]any{}})
			time.Sleep(15 * time.Millisecond)
			// 仍在刷新后的 15m TTL 内（+1m），下轮先命中缓存连回 wsSrv1，并由 stage 5 触发 !sessionHealthy 失效护栏。
			advance(1 * time.Minute)
			setNextGWURL(deadWSURL)
			return

		case 5:
			if gwCalls.Load() != 2 {
				t.Errorf("stage 5 expected cached connect with gwCalls=2, got gwCalls=%d", gwCalls.Load())
			}
			// 未下发 READY/RESUMED 即返回 opInvalidSession（!sessionHealthy），必须立即清空 gwURL 缓存。
			_ = conn.WriteJSON(map[string]any{"op": opInvalidSession, "d": false})
			time.Sleep(30 * time.Millisecond)
			return
		}
	}))
	t.Cleanup(wsSrv1.Close)
	wsURL1 := "ws" + strings.TrimPrefix(wsSrv1.URL, "http")
	setNextGWURL(wsURL1)

	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"access_token":"gw-cache-tok","expires_in":7200}`)
	})
	mux.HandleFunc("/gateway", func(w http.ResponseWriter, _ *http.Request) {
		n := gwCalls.Add(1)
		urlMu.Lock()
		u := nextGWURL
		// 第 3 次返回失效地址触发 DialContext 报错清缓存后，第 4 次切到健康的 wsSrv2。
		if n == 3 {
			nextGWURL = wsURL2
		}
		urlMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"url":%q}`, u)
	})
	apiSrv := httptest.NewServer(mux)
	t.Cleanup(apiSrv.Close)

	ts, err := NewTokenSource("app-cache", "sec-cache", TokenSourceOptions{
		TokenURL:   apiSrv.URL + "/token",
		HTTPClient: apiSrv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	apiClient, err := NewOpenAPIClient("app-cache", ts, OpenAPIOptions{
		BaseURL:    apiSrv.URL,
		HTTPClient: apiSrv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}

	gw, err := NewGateway(apiClient, ts, nil, GatewayOptions{
		InitialBackoff:     15 * time.Millisecond,
		MaxBackoff:         60 * time.Millisecond,
		ReconnectDelay:     10 * time.Millisecond,
		GatewayURLCacheTTL: 15 * time.Minute,
		Now:                nowFn,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gw.Close() })

	runCtx, runCancel := context.WithCancel(context.Background())
	defer runCancel()
	runDone := make(chan error, 1)
	go func() {
		runDone <- gw.Run(runCtx)
	}()

	select {
	case <-recoveredOnWS2:
	case <-time.After(4 * time.Second):
		runCancel()
		t.Fatalf("timed out waiting for recovery on wsSrv2 (gwCalls=%d ws1Conns=%d ws2Conns=%d)",
			gwCalls.Load(), ws1ConnSeq.Load(), ws2ConnSeq.Load())
	}

	waitForGatewayState(t, time.Second, func() bool {
		return gw.SessionID() == "sess-cache-v2"
	})

	runCancel()
	if err := <-runDone; err != nil {
		t.Fatalf("Gateway.Run returned error: %v", err)
	}

	if got := gwCalls.Load(); got != 4 {
		t.Fatalf("expected exactly 4 /gateway calls (initial + TTL expired + after !sessionHealthy + after Dial error), got %d", got)
	}
	if ws1ConnSeq.Load() != 5 || ws2ConnSeq.Load() != 1 {
		t.Fatalf("unexpected connection distribution: ws1=%d ws2=%d", ws1ConnSeq.Load(), ws2ConnSeq.Load())
	}
}

func TestGatewayHostsTokenAutoRefreshLifecycle(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

	var (
		tokenCalls atomic.Int32
		connSeq    atomic.Int32
		mu         sync.Mutex
		tokensSeen []string
		tsPtr      atomic.Pointer[TokenSource]
	)
	preRefreshed := make(chan struct{})
	var preOnce sync.Once
	resumedWithNewToken := make(chan struct{})
	var resumedOnce sync.Once

	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		idx := connSeq.Add(1)
		_ = conn.WriteJSON(map[string]any{"op": opHello, "d": map[string]any{"heartbeat_interval": 200}})
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var auth wsPayload
		if err := json.Unmarshal(raw, &auth); err != nil {
			return
		}
		var tok string
		if auth.Op == opIdentify {
			var p identifyPayload
			_ = json.Unmarshal(auth.D, &p)
			tok = p.Token
		} else if auth.Op == opResume {
			var p resumePayload
			_ = json.Unmarshal(auth.D, &p)
			tok = p.Token
		}
		mu.Lock()
		tokensSeen = append(tokensSeen, tok)
		mu.Unlock()

		if idx == 1 {
			_ = conn.WriteJSON(map[string]any{
				"op": opDispatch,
				"s":  1,
				"t":  "READY",
				"d": map[string]any{
					"version":    1,
					"session_id": "sess-autorefresh-1",
					"user":       map[string]any{"id": "bot-ar", "bot": true},
				},
			})
			select {
			case <-preRefreshed:
			case <-time.After(2 * time.Second):
				return
			}
			// 确认预刷新协程已将新凭证写入内存缓存后再下发 op=7 Reconnect，消除定时竞态。
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				if src := tsPtr.Load(); src != nil {
					if cachedTok, err := src.Token(r.Context()); err == nil && cachedTok == "gw-ar-2" {
						break
					}
				}
				time.Sleep(2 * time.Millisecond)
			}
			_ = conn.WriteJSON(map[string]any{"op": opReconnect})
			for {
				if _, _, err := conn.ReadMessage(); err != nil {
					return
				}
			}
		}

		_ = conn.WriteJSON(map[string]any{"op": opDispatch, "s": 2, "t": "RESUMED", "d": map[string]any{}})
		resumedOnce.Do(func() { close(resumedWithNewToken) })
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
		n := tokenCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_, _ = fmt.Fprint(w, `{"access_token":"gw-ar-1","expires_in":4}`)
			return
		}
		preOnce.Do(func() { close(preRefreshed) })
		_, _ = fmt.Fprintf(w, `{"access_token":"gw-ar-%d","expires_in":7200}`, n)
	})
	mux.HandleFunc("/gateway", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"url":%q}`, wsURL)
	})
	apiSrv := httptest.NewServer(mux)
	t.Cleanup(apiSrv.Close)

	ts, err := NewTokenSource("app-ar", "sec-ar", TokenSourceOptions{
		TokenURL:               apiSrv.URL + "/token",
		HTTPClient:             apiSrv.Client(),
		PreRefreshMinTTL:       1 * time.Second,
		PreRefreshLead:         3950 * time.Millisecond,
		PreRefreshRetryBackoff: 20 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	tsPtr.Store(ts)
	apiClient, err := NewOpenAPIClient("app-ar", ts, OpenAPIOptions{
		BaseURL:    apiSrv.URL,
		HTTPClient: apiSrv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}

	gw, err := NewGateway(apiClient, ts, nil, GatewayOptions{
		InitialBackoff: 15 * time.Millisecond,
		MaxBackoff:     50 * time.Millisecond,
		ReconnectDelay: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gw.Close() })

	runCtx, runCancel := context.WithCancel(context.Background())
	defer runCancel()
	runDone := make(chan error, 1)
	go func() {
		runDone <- gw.Run(runCtx)
	}()

	select {
	case <-resumedWithNewToken:
	case <-time.After(3 * time.Second):
		runCancel()
		t.Fatalf("timed out waiting for Resume with pre-refreshed token (tokenCalls=%d)", tokenCalls.Load())
	}

	if err := gw.Close(); err != nil {
		t.Fatalf("gw.Close failed: %v", err)
	}
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Gateway.Run returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Gateway.Run did not exit cleanly after Close")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(tokensSeen) < 2 || tokensSeen[0] != "QQBot gw-ar-1" || tokensSeen[1] != "QQBot gw-ar-2" {
		t.Fatalf("expected Identify with gw-ar-1 and Resume with pre-refreshed gw-ar-2, got %v", tokensSeen)
	}
	if tokenCalls.Load() != 2 {
		t.Fatalf("expected exactly 2 token calls (initial + background pre-refresh), got %d", tokenCalls.Load())
	}
}

func TestGatewayFastResumeResetsAfterTokenError(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

	var (
		clockMu    sync.Mutex
		curNow     = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
		gwCalls    atomic.Int32
		tokenCalls atomic.Int32
		ws1Conns   atomic.Int32
		ws2Conns   atomic.Int32
		gwPtr      atomic.Pointer[Gateway]
		urlMu      sync.Mutex
		nextGWURL  string
	)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curNow
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		curNow = curNow.Add(d)
		clockMu.Unlock()
	}
	setNextGWURL := func(u string) {
		urlMu.Lock()
		nextGWURL = u
		urlMu.Unlock()
	}

	resumedOnWS2 := make(chan struct{})
	var resumedOnce sync.Once

	wsSrv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		ws2Conns.Add(1)
		_ = conn.WriteJSON(map[string]any{"op": opHello, "d": map[string]any{"heartbeat_interval": 200}})
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var auth wsPayload
		if json.Unmarshal(raw, &auth) != nil || auth.Op != opResume {
			t.Errorf("wsSrv2 expected op=6 Resume after token backoff refetch, got op=%d", auth.Op)
			return
		}
		_ = conn.WriteJSON(map[string]any{"op": opDispatch, "s": 2, "t": "RESUMED", "d": map[string]any{}})
		resumedOnce.Do(func() { close(resumedOnWS2) })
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
	t.Cleanup(wsSrv2.Close)
	wsURL2 := "ws" + strings.TrimPrefix(wsSrv2.URL, "http")

	wsSrv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()

		if ws1Conns.Add(1) > 1 {
			t.Errorf("wsSrv1 must not be dialed again after token failure resets resumeFastPath")
			return
		}
		_ = conn.WriteJSON(map[string]any{"op": opHello, "d": map[string]any{"heartbeat_interval": 200}})
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var auth wsPayload
		if json.Unmarshal(raw, &auth) != nil || auth.Op != opIdentify {
			t.Errorf("wsSrv1 expected op=2 Identify, got op=%d", auth.Op)
			return
		}
		_ = conn.WriteJSON(map[string]any{
			"op": opDispatch,
			"s":  1,
			"t":  "READY",
			"d": map[string]any{
				"version":    1,
				"session_id": "sess-fast-reset",
				"user":       map[string]any{"id": "bot-fr", "bot": true},
			},
		})
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if g := gwPtr.Load(); g != nil && g.SessionID() == "sess-fast-reset" {
				break
			}
			time.Sleep(2 * time.Millisecond)
		}
		// 推进 20 分钟使 gwURL 缓存超过 15m TTL 且首枚 token 过期，下发 op=7 触发快速重连路径。
		advance(20 * time.Minute)
		setNextGWURL(wsURL2)
		_ = conn.WriteJSON(map[string]any{"op": opReconnect})
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}))
	t.Cleanup(wsSrv1.Close)
	wsURL1 := "ws" + strings.TrimPrefix(wsSrv1.URL, "http")
	setNextGWURL(wsURL1)

	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, _ *http.Request) {
		n := tokenCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch n {
		case 1:
			_, _ = fmt.Fprint(w, `{"access_token":"fast-tok-1","expires_in":600}`)
		case 2:
			// 模拟 opReconnect 后快速重连阶段获取凭证失败进入退避。
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprint(w, `{"code":500,"message":"transient token failure"}`)
		default:
			_, _ = fmt.Fprintf(w, `{"access_token":"fast-tok-%d","expires_in":7200}`, n)
		}
	})
	mux.HandleFunc("/gateway", func(w http.ResponseWriter, _ *http.Request) {
		gwCalls.Add(1)
		urlMu.Lock()
		u := nextGWURL
		urlMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"url":%q}`, u)
	})
	apiSrv := httptest.NewServer(mux)
	t.Cleanup(apiSrv.Close)

	ts, err := NewTokenSource("app-fr", "sec-fr", TokenSourceOptions{
		TokenURL:   apiSrv.URL + "/token",
		HTTPClient: apiSrv.Client(),
		Now:        nowFn,
	})
	if err != nil {
		t.Fatal(err)
	}
	apiClient, err := NewOpenAPIClient("app-fr", ts, OpenAPIOptions{
		BaseURL:    apiSrv.URL,
		HTTPClient: apiSrv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}

	gw, err := NewGateway(apiClient, ts, nil, GatewayOptions{
		InitialBackoff:     15 * time.Millisecond,
		MaxBackoff:         50 * time.Millisecond,
		ReconnectDelay:     10 * time.Millisecond,
		GatewayURLCacheTTL: 15 * time.Minute,
		Now:                nowFn,
	})
	if err != nil {
		t.Fatal(err)
	}
	gwPtr.Store(gw)
	t.Cleanup(func() { _ = gw.Close() })

	runCtx, runCancel := context.WithCancel(context.Background())
	defer runCancel()
	runDone := make(chan error, 1)
	go func() {
		runDone <- gw.Run(runCtx)
	}()

	select {
	case <-resumedOnWS2:
	case <-time.After(3 * time.Second):
		runCancel()
		t.Fatalf("timed out waiting for wsSrv2 Resume (gwCalls=%d tokenCalls=%d ws1=%d ws2=%d)",
			gwCalls.Load(), tokenCalls.Load(), ws1Conns.Load(), ws2Conns.Load())
	}

	runCancel()
	if err := <-runDone; err != nil {
		t.Fatalf("Gateway.Run returned error: %v", err)
	}

	if got := gwCalls.Load(); got != 2 {
		t.Fatalf("expected 2 /gateway calls (initial + refetch after token backoff reset), got %d", got)
	}
	if got := tokenCalls.Load(); got != 3 {
		t.Fatalf("expected 3 /token calls (initial + failed fast-resume + recovered), got %d", got)
	}
	if ws1Conns.Load() != 1 || ws2Conns.Load() != 1 {
		t.Fatalf("unexpected connection distribution: ws1=%d ws2=%d", ws1Conns.Load(), ws2Conns.Load())
	}
}
