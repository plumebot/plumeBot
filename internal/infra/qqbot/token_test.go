package qqbot

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTokenSourceExpiresInFormatsAndEarlyRenewal(t *testing.T) {
	var callCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("expected POST, got %s", r.Method)
		}
		var req tokenRequestPayload
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request failed: %v", err)
		}
		if req.AppID != "app-1001" || req.ClientSecret != "super-secret-xyz" {
			t.Errorf("unexpected credentials payload: %+v", req)
		}

		n := callCount.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			// 第一次返回字符串形态 expires_in
			_, _ = fmt.Fprint(w, `{"access_token":"tok-str-1","expires_in":"7200"}`)
			return
		}
		// 第二次返回数字形态 expires_in
		_, _ = fmt.Fprint(w, `{"access_token":"tok-num-2","expires_in":3600}`)
	}))
	defer srv.Close()

	var clockMu sync.Mutex
	curNow := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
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

	ts, err := NewTokenSource("app-1001", "super-secret-xyz", TokenSourceOptions{
		TokenURL:   srv.URL,
		HTTPClient: srv.Client(),
		Now:        nowFn,
	})
	if err != nil {
		t.Fatalf("NewTokenSource failed: %v", err)
	}

	ctx := t.Context()
	tok1, err := ts.Token(ctx)
	if err != nil || tok1 != "tok-str-1" {
		t.Fatalf("first Token mismatch: got %q err=%v", tok1, err)
	}
	if callCount.Load() != 1 {
		t.Fatalf("expected 1 HTTP call, got %d", callCount.Load())
	}

	// 推进到 7139s（距过期仍有 61s > 60s 阈值），命中缓存不重刷。
	advance(7139 * time.Second)
	tokCached, err := ts.Token(ctx)
	if err != nil || tokCached != "tok-str-1" {
		t.Fatalf("expected cached token at +7139s, got %q err=%v", tokCached, err)
	}
	if callCount.Load() != 1 {
		t.Fatalf("expected still 1 HTTP call, got %d", callCount.Load())
	}

	// 再推进 1s 到达 +7140s（提前 60s 阈值边界），自动触发续期并兼容数字 expires_in。
	advance(1 * time.Second)
	tok2, err := ts.Token(ctx)
	if err != nil || tok2 != "tok-num-2" {
		t.Fatalf("expected refreshed token at +7140s, got %q err=%v", tok2, err)
	}
	if callCount.Load() != 2 {
		t.Fatalf("expected 2 HTTP calls, got %d", callCount.Load())
	}
}

func TestTokenSourceSingleflightAndSafeInvalidate(t *testing.T) {
	var callCount atomic.Int32
	inHandler := make(chan struct{})
	releaseHandler := make(chan struct{})
	var once sync.Once

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := callCount.Add(1)
		if n == 1 {
			once.Do(func() { close(inHandler) })
			<-releaseHandler
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"access_token":"flight-tok-%d","expires_in":"7200"}`, n)
	}))
	defer srv.Close()

	ts, err := NewTokenSource("app-sf", "secret-sf", TokenSourceOptions{
		TokenURL:   srv.URL,
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}

	const callers = 16
	var wg sync.WaitGroup
	gotTokens := make([]string, callers)
	errs := make([]error, callers)

	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			gotTokens[idx], errs[idx] = ts.Token(t.Context())
		}(i)
	}

	allDone := make(chan struct{})
	go func() {
		wg.Wait()
		close(allDone)
	}()

	select {
	case <-inHandler:
		// 给其余并发协程充足时间排队进入 inflight 等待。
		time.Sleep(20 * time.Millisecond)
		close(releaseHandler)
	case <-allDone:
		close(releaseHandler)
	case <-time.After(3 * time.Second):
		close(releaseHandler)
		t.Fatal("timed out waiting for singleflight request to enter handler")
	}
	<-allDone

	if got := callCount.Load(); got != 1 {
		t.Fatalf("expected singleflight to issue exactly 1 HTTP request, got %d", got)
	}
	for i := 0; i < callers; i++ {
		if errs[i] != nil {
			t.Fatalf("caller %d error: %v", i, errs[i])
		}
		if gotTokens[i] != "flight-tok-1" {
			t.Fatalf("caller %d token mismatch: %q", i, gotTokens[i])
		}
	}

	// 传入不匹配的旧 token 调用 Invalidate 不应误清当前有效 token。
	ts.Invalidate("stale-other-token")
	stillValid, err := ts.Token(t.Context())
	if err != nil || stillValid != "flight-tok-1" || callCount.Load() != 1 {
		t.Fatalf("Invalidate with mismatched token should be no-op: tok=%q calls=%d err=%v", stillValid, callCount.Load(), err)
	}

	// 传入当前匹配 token 调用 Invalidate 应立即清空并触发重刷。
	ts.Invalidate("flight-tok-1")
	refreshed, err := ts.Token(t.Context())
	if err != nil || refreshed != "flight-tok-2" || callCount.Load() != 2 {
		t.Fatalf("Invalidate with matching token should refresh: tok=%q calls=%d err=%v", refreshed, callCount.Load(), err)
	}
}

func TestTokenSourceValidationAndZeroCredentialLeak(t *testing.T) {
	if _, err := NewTokenSource("", "secret"); err == nil {
		t.Fatal("expected error when app_id is empty")
	}
	if _, err := NewTokenSource("app", ""); err == nil {
		t.Fatal("expected error when client_secret is empty")
	}

	const secret = "TOP_SECRET_VALUE_999"
	const leakedToken = "LEAKED_ACCESS_TOKEN_888"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprintf(w, `{"code":40001,"message":"bad secret %s and token %s","access_token":"%s"}`,
			secret, leakedToken, leakedToken)
	}))
	defer srv.Close()

	ts, err := NewTokenSource("app-sec", secret, TokenSourceOptions{
		TokenURL:   srv.URL,
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = ts.Token(t.Context())
	if err == nil {
		t.Fatal("expected error on HTTP 400")
	}
	if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), leakedToken) {
		t.Fatalf("sensitive credential leaked in error string: %s", err.Error())
	}
}

func TestTokenSourceShortExpiresInClampsMinimumTTL(t *testing.T) {
	var callCount atomic.Int32
	var oversized atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if oversized.Load() {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, strings.Repeat("x", maxTokenRespBytes+32))
			return
		}
		n := callCount.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_, _ = fmt.Fprint(w, `{"access_token":"short-tok-30","expires_in":30}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"access_token":"short-tok-60","expires_in":60}`)
	}))
	defer srv.Close()

	var clockMu sync.Mutex
	curNow := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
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

	ts, err := NewTokenSource("app-short", "sec-short", TokenSourceOptions{
		TokenURL:   srv.URL,
		HTTPClient: srv.Client(),
		Now:        nowFn,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := t.Context()
	// 1. expires_in=30 (<=60s) 仍应保留 min(30/2, 5s)=5s 缓存窗口，避免立即失效。
	tok1, err := ts.Token(ctx)
	if err != nil || tok1 != "short-tok-30" {
		t.Fatalf("first Token mismatch: tok=%q err=%v", tok1, err)
	}
	advance(4 * time.Second)
	tok1Cached, err := ts.Token(ctx)
	if err != nil || tok1Cached != "short-tok-30" || callCount.Load() != 1 {
		t.Fatalf("expected short-ttl token cached within 4s: tok=%q calls=%d err=%v", tok1Cached, callCount.Load(), err)
	}

	// 2. 超过 5s 后触发重刷，返回 expires_in=60s，同样保留 5s 最小缓存窗口。
	advance(2 * time.Second)
	tok2, err := ts.Token(ctx)
	if err != nil || tok2 != "short-tok-60" || callCount.Load() != 2 {
		t.Fatalf("expected refreshed token at +6s: tok=%q calls=%d err=%v", tok2, callCount.Load(), err)
	}
	tok2Cached, err := ts.Token(ctx)
	if err != nil || tok2Cached != "short-tok-60" || callCount.Load() != 2 {
		t.Fatalf("expected expires_in=60 token cached immediately: tok=%q calls=%d err=%v", tok2Cached, callCount.Load(), err)
	}

	// 3. 响应体超限时显式报错。
	ts.Invalidate("short-tok-60")
	oversized.Store(true)
	_, err = ts.Token(ctx)
	if err == nil || !strings.Contains(err.Error(), "超过上限") {
		t.Fatalf("expected oversized response error, got %v", err)
	}
}
