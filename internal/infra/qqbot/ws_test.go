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

	// 验证 READY 已在读循环中同步记录 session_id 与 bot_user_id，紧随其后的消息事件立即可见。
	if captured.SessionID != "sess-ready-001" || captured.BotUserID != "bot-gateway-uid-777" {
		t.Fatalf("READY state was not synchronously visible to next dispatch: %+v", captured)
	}
	if gw.SessionID() != "sess-ready-001" || gw.BotUserID() != "bot-gateway-uid-777" {
		t.Fatalf("Gateway getters mismatch: session=%q botUID=%q", gw.SessionID(), gw.BotUserID())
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

	close(allowWorkerFinish)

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

	// 等待 READY 同步写入完成。
	time.Sleep(15 * time.Millisecond)
	if gw.SessionID() != "sess-stage-final" || gw.BotUserID() != "bot-u-2" {
		t.Fatalf("unexpected final gateway state: session=%q botUID=%q", gw.SessionID(), gw.BotUserID())
	}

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
