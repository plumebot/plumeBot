package qqbot

import (
	"context"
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

func TestTokenSourceAutoRefreshSilentRenewalAndFallback(t *testing.T) {
	t.Run("后台静默预刷新在过期前无感更新凭证", func(t *testing.T) {
		var callCount atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			n := callCount.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if n == 1 {
				_, _ = fmt.Fprint(w, `{"access_token":"pre-tok-1","expires_in":2}`)
				return
			}
			_, _ = fmt.Fprintf(w, `{"access_token":"pre-tok-%d","expires_in":7200}`, n)
		}))
		defer srv.Close()

		ts, err := NewTokenSource("app-pre", "sec-pre", TokenSourceOptions{
			TokenURL:               srv.URL,
			HTTPClient:             srv.Client(),
			PreRefreshMinTTL:       1 * time.Second,
			PreRefreshLead:         1950 * time.Millisecond,
			PreRefreshRetryBackoff: 20 * time.Millisecond,
		})
		if err != nil {
			t.Fatal(err)
		}

		bgCtx, bgCancel := context.WithCancel(context.Background())
		bgDone := make(chan struct{})
		go func() {
			defer close(bgDone)
			ts.RunAutoRefresh(bgCtx)
		}()
		t.Cleanup(func() {
			bgCancel()
			<-bgDone
		})

		tok1, err := ts.Token(t.Context())
		if err != nil || tok1 != "pre-tok-1" || callCount.Load() != 1 {
			t.Fatalf("initial Token mismatch: tok=%q calls=%d err=%v", tok1, callCount.Load(), err)
		}

		deadline := time.Now().Add(1 * time.Second)
		for time.Now().Before(deadline) {
			tok, tokErr := ts.Token(t.Context())
			if tokErr != nil {
				t.Fatalf("unexpected Token error during pre-refresh: %v", tokErr)
			}
			if tok == "pre-tok-2" {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}

		tok2, err := ts.Token(t.Context())
		if err != nil || tok2 != "pre-tok-2" {
			t.Fatalf("expected silent pre-refreshed token pre-tok-2, got %q err=%v (calls=%d)", tok2, err, callCount.Load())
		}
		if callCount.Load() != 2 {
			t.Fatalf("expected exactly 2 HTTP calls (initial + pre-refresh), got %d", callCount.Load())
		}

		bgCancel()
		select {
		case <-bgDone:
		case <-time.After(500 * time.Millisecond):
			t.Fatal("RunAutoRefresh did not exit promptly on ctx cancel")
		}
	})

	t.Run("预刷新瞬时失败按退避重试并在有效期内恢复", func(t *testing.T) {
		var callCount atomic.Int32
		failedOnce := make(chan struct{})
		var failOnce sync.Once
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			n := callCount.Add(1)
			w.Header().Set("Content-Type", "application/json")
			switch n {
			case 1:
				_, _ = fmt.Fprint(w, `{"access_token":"retry-tok-1","expires_in":2}`)
			case 2:
				failOnce.Do(func() { close(failedOnce) })
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = fmt.Fprint(w, `{"code":500,"message":"transient failure"}`)
			default:
				_, _ = fmt.Fprint(w, `{"access_token":"retry-tok-2","expires_in":7200}`)
			}
		}))
		defer srv.Close()

		ts, err := NewTokenSource("app-retry", "sec-retry", TokenSourceOptions{
			TokenURL:               srv.URL,
			HTTPClient:             srv.Client(),
			PreRefreshMinTTL:       1 * time.Second,
			PreRefreshLead:         1960 * time.Millisecond,
			PreRefreshRetryBackoff: 25 * time.Millisecond,
		})
		if err != nil {
			t.Fatal(err)
		}

		bgCtx, bgCancel := context.WithCancel(context.Background())
		bgDone := make(chan struct{})
		go func() {
			defer close(bgDone)
			ts.RunAutoRefresh(bgCtx)
		}()
		t.Cleanup(func() {
			bgCancel()
			<-bgDone
		})

		tok1, err := ts.Token(t.Context())
		if err != nil || tok1 != "retry-tok-1" {
			t.Fatalf("initial Token mismatch: tok=%q err=%v", tok1, err)
		}

		select {
		case <-failedOnce:
		case <-time.After(1 * time.Second):
			t.Fatal("timed out waiting for first pre-refresh failure")
		}

		// 预刷新失败期间前台读取仍应命中旧有效凭证且不报错。
		stillValid, err := ts.Token(t.Context())
		if err != nil || stillValid == "" {
			t.Fatalf("expected valid cached token during transient pre-refresh failure, got tok=%q err=%v", stillValid, err)
		}

		deadline := time.Now().Add(1 * time.Second)
		for time.Now().Before(deadline) {
			tok, tokErr := ts.Token(t.Context())
			if tokErr != nil {
				t.Fatalf("unexpected Token error: %v", tokErr)
			}
			if tok == "retry-tok-2" {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}

		tok2, err := ts.Token(t.Context())
		if err != nil || tok2 != "retry-tok-2" || callCount.Load() != 3 {
			t.Fatalf("expected backoff retry recovery to retry-tok-2 in 3 calls, got tok=%q calls=%d err=%v", tok2, callCount.Load(), err)
		}
	})

	t.Run("预刷新持续失败越过expiresAt后停止后台轮询并落回同步兜底", func(t *testing.T) {
		var (
			clockMu         sync.Mutex
			curNow          = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
			callCount       atomic.Int32
			failAll         atomic.Bool
			thirdAttemptSaw = make(chan struct{})
			thirdOnce       sync.Once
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

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			n := callCount.Add(1)
			w.Header().Set("Content-Type", "application/json")
			if n == 1 {
				_, _ = fmt.Fprint(w, `{"access_token":"fb-tok-1","expires_in":300}`)
				return
			}
			if n == 3 {
				// 第 2 次后台预刷新尝试瞬间将可控时钟推进至 expiresAt，触发越界停表护栏。
				advance(240 * time.Second)
				thirdOnce.Do(func() { close(thirdAttemptSaw) })
			}
			if failAll.Load() {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = fmt.Fprint(w, `{"code":502,"message":"upstream down"}`)
				return
			}
			_, _ = fmt.Fprint(w, `{"access_token":"fb-tok-sync","expires_in":7200}`)
		}))
		defer srv.Close()

		ts, err := NewTokenSource("app-fb", "sec-fb", TokenSourceOptions{
			TokenURL:               srv.URL,
			HTTPClient:             srv.Client(),
			Now:                    nowFn,
			PreRefreshMinTTL:       180 * time.Second,
			PreRefreshLead:         299970 * time.Millisecond,
			PreRefreshRetryBackoff: 30 * time.Millisecond,
		})
		if err != nil {
			t.Fatal(err)
		}

		bgCtx, bgCancel := context.WithCancel(context.Background())
		bgDone := make(chan struct{})
		go func() {
			defer close(bgDone)
			ts.RunAutoRefresh(bgCtx)
		}()
		t.Cleanup(func() {
			bgCancel()
			<-bgDone
		})

		failAll.Store(true)
		tok1, err := ts.Token(t.Context())
		if err != nil || tok1 != "fb-tok-1" {
			t.Fatalf("initial Token mismatch: tok=%q err=%v", tok1, err)
		}

		select {
		case <-thirdAttemptSaw:
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for bounded pre-refresh attempts (calls=%d)", callCount.Load())
		}

		deadline := time.Now().Add(1 * time.Second)
		for time.Now().Before(deadline) {
			ts.mu.Lock()
			stopped := ts.preRefreshAt.IsZero() && ts.inflight == nil
			ts.mu.Unlock()
			if stopped {
				break
			}
			time.Sleep(2 * time.Millisecond)
		}
		ts.mu.Lock()
		stopped := ts.preRefreshAt.IsZero() && ts.inflight == nil
		ts.mu.Unlock()
		if !stopped {
			t.Fatal("expected preRefreshAt cleared and no inflight request after crossing expiresAt")
		}
		if got := callCount.Load(); got != 3 {
			t.Fatalf("expected exactly 3 calls (initial + 2 failed pre-refresh attempts), got %d", got)
		}

		// 再静默等待超过 2 个退避周期，确认越过 expiresAt 后不再空转重试。
		time.Sleep(70 * time.Millisecond)
		if got := callCount.Load(); got != 3 {
			t.Fatalf("expected background pre-refresh to stop after expiresAt, calls grew from 3 to %d", got)
		}

		// 服务端恢复后，前台 Token(ctx) 触发同步兜底刷新成功。
		failAll.Store(false)
		tokSync, err := ts.Token(t.Context())
		if err != nil || tokSync != "fb-tok-sync" {
			t.Fatalf("expected sync fallback token fb-tok-sync, got tok=%q err=%v", tokSync, err)
		}
		if got := callCount.Load(); got != 4 {
			t.Fatalf("expected 1 sync fallback call (total=4), got %d", got)
		}
	})

	t.Run("短TTL不高于阈值时不安排后台预刷新", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"access_token":"short-no-pre","expires_in":180}`)
		}))
		defer srv.Close()

		ts, err := NewTokenSource("app-nopre", "sec-nopre", TokenSourceOptions{
			TokenURL:   srv.URL,
			HTTPClient: srv.Client(),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ts.Token(t.Context()); err != nil {
			t.Fatal(err)
		}
		ts.mu.Lock()
		preAt := ts.preRefreshAt
		ts.mu.Unlock()
		if !preAt.IsZero() {
			t.Fatalf("expected zero preRefreshAt for ttl=180s <= 180s threshold, got %v", preAt)
		}
	})

	t.Run("并发重复调用RunAutoRefresh安全短路", func(t *testing.T) {
		ts, err := NewTokenSource("app-dup", "sec-dup")
		if err != nil {
			t.Fatal(err)
		}

		bgCtx, bgCancel := context.WithCancel(context.Background())
		firstDone := make(chan struct{})
		go func() {
			defer close(firstDone)
			ts.RunAutoRefresh(bgCtx)
		}()
		t.Cleanup(func() {
			bgCancel()
			<-firstDone
		})

		deadline := time.Now().Add(1 * time.Second)
		for time.Now().Before(deadline) {
			ts.mu.Lock()
			running := ts.autoRefreshing
			ts.mu.Unlock()
			if running {
				break
			}
			time.Sleep(2 * time.Millisecond)
		}

		dupDone := make(chan struct{})
		go func() {
			defer close(dupDone)
			ts.RunAutoRefresh(bgCtx)
		}()
		select {
		case <-dupDone:
		case <-time.After(500 * time.Millisecond):
			t.Fatal("duplicate RunAutoRefresh should return immediately")
		}
	})
}
