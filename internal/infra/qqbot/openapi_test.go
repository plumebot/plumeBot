package qqbot

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestOpenAPIClientBaseURLAndHeaders(t *testing.T) {
	ts, err := NewTokenSource("app-1", "sec-1")
	if err != nil {
		t.Fatal(err)
	}

	prodClient, err := NewOpenAPIClient("app-1", ts)
	if err != nil {
		t.Fatal(err)
	}
	if prodClient.BaseURL() != ProdOpenAPIBaseURL {
		t.Fatalf("expected prod URL %q, got %q", ProdOpenAPIBaseURL, prodClient.BaseURL())
	}

	sandboxClient, err := NewOpenAPIClient("app-1", ts, OpenAPIOptions{Sandbox: true})
	if err != nil {
		t.Fatal(err)
	}
	if sandboxClient.BaseURL() != SandboxOpenAPIBaseURL {
		t.Fatalf("expected sandbox URL %q, got %q", SandboxOpenAPIBaseURL, sandboxClient.BaseURL())
	}
}

func TestOpenAPIClient401RetryAndStructuredAPIError(t *testing.T) {
	var tokenCalls atomic.Int32
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := tokenCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"access_token":"access-v%d","expires_in":7200}`, n)
	}))
	defer tokenSrv.Close()

	var apiCalls atomic.Int32
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Union-Appid"); got != "app-2026" {
			t.Errorf("expected X-Union-Appid=app-2026, got %q", got)
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("expected Content-Type=application/json, got %q", got)
		}

		switch r.URL.Path {
		case "/gateway":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"url":"wss://api.sgroup.qq.com/websocket"}`)

		case "/v2/groups/G1/messages":
			bodyBytes, _ := io.ReadAll(r.Body)
			var body map[string]any
			_ = json.Unmarshal(bodyBytes, &body)
			if body["content"] != "hello retry" {
				t.Errorf("request body lost on attempt: %s", string(bodyBytes))
			}

			n := apiCalls.Add(1)
			auth := r.Header.Get("Authorization")
			if n == 1 {
				if auth != "QQBot access-v1" {
					t.Errorf("attempt 1 expected Authorization 'QQBot access-v1', got %q", auth)
				}
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = fmt.Fprint(w, `{"code":11244,"message":"token expired"}`)
				return
			}
			if auth != "QQBot access-v2" {
				t.Errorf("attempt 2 expected Authorization 'QQBot access-v2', got %q", auth)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"id":"msg-ok-1"}`)

		case "/v2/groups/G1/members":
			w.Header().Set("X-Tps-trace-id", "trace-xyz-901")
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(w, `{"code":11253,"message":"no permission to read members"}`)

		case "/v2/always-401":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = fmt.Fprint(w, `{"err_code":40100,"message":"still unauthorized access-v3"}`)

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer apiSrv.Close()

	ts, err := NewTokenSource("app-2026", "secret-2026", TokenSourceOptions{
		TokenURL:   tokenSrv.URL,
		HTTPClient: tokenSrv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}

	client, err := NewOpenAPIClient("app-2026", ts, OpenAPIOptions{
		BaseURL:    apiSrv.URL,
		HTTPClient: apiSrv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := t.Context()

	// 1. GatewayURL 正常获取。
	gwURL, err := client.GatewayURL(ctx)
	if err != nil || gwURL != "wss://api.sgroup.qq.com/websocket" {
		t.Fatalf("GatewayURL mismatch: url=%q err=%v", gwURL, err)
	}

	// 2. POST 首次 401 自动失效旧 token、重刷并完整保留请求体成功重试。
	var sendResp struct {
		ID string `json:"id"`
	}
	err = client.Post(ctx, "/v2/groups/G1/messages", map[string]any{"content": "hello retry"}, &sendResp)
	if err != nil {
		t.Fatalf("Post with 401 auto-retry failed: %v", err)
	}
	if sendResp.ID != "msg-ok-1" {
		t.Fatalf("unexpected response ID: %q", sendResp.ID)
	}
	if apiCalls.Load() != 2 || tokenCalls.Load() != 2 {
		t.Fatalf("expected 2 apiCalls and 2 tokenCalls, got api=%d token=%d", apiCalls.Load(), tokenCalls.Load())
	}

	// 3. 结构化 APIError 解析（11253 权限码 + X-Tps-trace-id）。
	err = client.Get(ctx, "/v2/groups/G1/members", nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected *APIError, got %T (%v)", err, err)
	}
	if apiErr.StatusCode != http.StatusForbidden || apiErr.Code != 11253 || apiErr.TraceID != "trace-xyz-901" {
		t.Fatalf("unexpected APIError fields: %+v", apiErr)
	}

	// 4. 连续 401 最多只重试 1 次，且错误文本绝不泄露重刷后的 token。
	err = client.Get(ctx, "/v2/always-401", nil)
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnauthorized || apiErr.Code != 40100 {
		t.Fatalf("expected 401 APIError with code=40100, got %v", err)
	}
	if strings.Contains(err.Error(), "access-v3") {
		t.Fatalf("token leaked in APIError: %s", err.Error())
	}
}

func TestOpenAPIClientUTF8ErrorTruncationAndMaxBytes(t *testing.T) {
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"access_token":"tok-utf8","expires_in":7200}`)
	}))
	defer tokenSrv.Close()

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/utf8-err":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = fmt.Fprint(w, strings.Repeat("网", 120))
		case "/v2/oversized":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, strings.Repeat("a", maxOpenAPIRespBytes+64))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer apiSrv.Close()

	ts, err := NewTokenSource("app-utf8", "sec-utf8", TokenSourceOptions{
		TokenURL:   tokenSrv.URL,
		HTTPClient: tokenSrv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	client, err := NewOpenAPIClient("app-utf8", ts, OpenAPIOptions{
		BaseURL:    apiSrv.URL,
		HTTPClient: apiSrv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := t.Context()

	err = client.Get(ctx, "/v2/utf8-err", nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected *APIError, got %T (%v)", err, err)
	}
	if !utf8.ValidString(apiErr.Message) {
		t.Fatalf("truncated error message contains invalid UTF-8: %q", apiErr.Message)
	}
	if !strings.HasSuffix(apiErr.Message, "...") || len(apiErr.Message) > 259 {
		t.Fatalf("unexpected truncated message format/length (%d): %q", len(apiErr.Message), apiErr.Message)
	}

	err = client.Get(ctx, "/v2/oversized", nil)
	if err == nil || !strings.Contains(err.Error(), "超过上限") {
		t.Fatalf("expected oversized response error, got %v", err)
	}
}

type roundTripWithCloseIdle struct {
	closeIdleCalled atomic.Bool
}

func (r *roundTripWithCloseIdle) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader("{}")),
		Header:     make(http.Header),
	}, nil
}

func (r *roundTripWithCloseIdle) CloseIdleConnections() {
	r.closeIdleCalled.Store(true)
}

func TestDefaultHTTPTransportPooling(t *testing.T) {
	ts, err := NewTokenSource("app-pool", "sec-pool")
	if err != nil {
		t.Fatal(err)
	}
	if ts.httpClient == nil || ts.httpClient.Timeout != defaultTokenHTTPTimeout || !ts.ownsHTTPClient {
		t.Fatalf("unexpected TokenSource default httpClient: %+v owns=%v", ts.httpClient, ts.ownsHTTPClient)
	}
	tsTr, ok := ts.httpClient.Transport.(*http.Transport)
	if !ok || tsTr == nil {
		t.Fatalf("expected TokenSource default transport to be *http.Transport, got %T", ts.httpClient.Transport)
	}
	if tsTr == http.DefaultTransport {
		t.Fatal("TokenSource default transport must be cloned, not global http.DefaultTransport")
	}
	if tsTr.IdleConnTimeout != 5*time.Minute || tsTr.MaxIdleConnsPerHost != 4 || !tsTr.ForceAttemptHTTP2 {
		t.Fatalf("unexpected TokenSource transport pool settings: idle=%v maxPerHost=%d h2=%v",
			tsTr.IdleConnTimeout, tsTr.MaxIdleConnsPerHost, tsTr.ForceAttemptHTTP2)
	}

	api, err := NewOpenAPIClient("app-pool", ts)
	if err != nil {
		t.Fatal(err)
	}
	if api.httpClient == nil || api.httpClient.Timeout != defaultOpenAPITimeout || !api.ownsHTTPClient {
		t.Fatalf("unexpected OpenAPIClient default httpClient: %+v owns=%v", api.httpClient, api.ownsHTTPClient)
	}
	apiTr, ok := api.httpClient.Transport.(*http.Transport)
	if !ok || apiTr == nil {
		t.Fatalf("expected OpenAPIClient default transport to be *http.Transport, got %T", api.httpClient.Transport)
	}
	if apiTr == http.DefaultTransport || apiTr == tsTr {
		t.Fatal("OpenAPIClient default transport must be an independently cloned *http.Transport")
	}
	if apiTr.IdleConnTimeout != 5*time.Minute || apiTr.MaxIdleConnsPerHost != 4 || !apiTr.ForceAttemptHTTP2 {
		t.Fatalf("unexpected OpenAPIClient transport pool settings: idle=%v maxPerHost=%d h2=%v",
			apiTr.IdleConnTimeout, apiTr.MaxIdleConnsPerHost, apiTr.ForceAttemptHTTP2)
	}
	api.CloseIdleConnections()
	ts.CloseIdleConnections()

	// 外部注入的 HTTPClient 不归组件所有，CloseIdleConnections 不得越权关闭其连接池。
	customRT := &roundTripWithCloseIdle{}
	customClient := &http.Client{Transport: customRT}
	extTS, err := NewTokenSource("app-ext", "sec-ext", TokenSourceOptions{HTTPClient: customClient})
	if err != nil {
		t.Fatal(err)
	}
	extAPI, err := NewOpenAPIClient("app-ext", extTS, OpenAPIOptions{HTTPClient: customClient})
	if err != nil {
		t.Fatal(err)
	}
	if extTS.ownsHTTPClient || extAPI.ownsHTTPClient {
		t.Fatalf("expected ownsHTTPClient=false for injected clients, got ts=%v api=%v", extTS.ownsHTTPClient, extAPI.ownsHTTPClient)
	}
	extAPI.CloseIdleConnections()
	extTS.CloseIdleConnections()
	if customRT.closeIdleCalled.Load() {
		t.Fatal("CloseIdleConnections must not close externally injected HTTPClient transport")
	}
}
