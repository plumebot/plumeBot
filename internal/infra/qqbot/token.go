package qqbot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"plumebot/pkg/logger"
)

const (
	DefaultTokenURL = "https://bots.qq.com/app/getAppAccessToken"

	tokenRefreshSkew        = 60 * time.Second
	defaultTokenHTTPTimeout = 10 * time.Second
	maxTokenRespBytes       = 64 << 10 // 64 KiB
)

// TokenSourceOptions 配置 TokenSource 的可选参数。
type TokenSourceOptions struct {
	TokenURL   string
	HTTPClient *http.Client
	Now        func() time.Time
}

type tokenFlight struct {
	done  chan struct{}
	token string
	err   error
}

// TokenSource 管理 QQBot AppAccessToken 的缓存、单飞刷新与提前续期。
type TokenSource struct {
	appID        string
	clientSecret string
	tokenURL     string
	httpClient   *http.Client
	nowFn        func() time.Time

	mu          sync.Mutex
	accessToken string
	expiresAt   time.Time
	inflight    *tokenFlight
}

func NewTokenSource(appID, clientSecret string, opts ...TokenSourceOptions) (*TokenSource, error) {
	appID = strings.TrimSpace(appID)
	clientSecret = strings.TrimSpace(clientSecret)
	if appID == "" {
		return nil, errors.New("qqbot: 未配置 qqbot.app_id（请在 config.yaml 中填写或设置环境变量 PLUMEBOT_QQBOT_APPID）")
	}
	if clientSecret == "" {
		return nil, errors.New("qqbot: 未配置 qqbot.client_secret（请在 config.yaml 中填写或设置环境变量 PLUMEBOT_QQBOT_SECRET）")
	}

	var opt TokenSourceOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	tokenURL := strings.TrimSpace(opt.TokenURL)
	if tokenURL == "" {
		tokenURL = DefaultTokenURL
	}
	httpClient := opt.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultTokenHTTPTimeout}
	}
	nowFn := opt.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return &TokenSource{
		appID:        appID,
		clientSecret: clientSecret,
		tokenURL:     tokenURL,
		httpClient:   httpClient,
		nowFn:        nowFn,
	}, nil
}

func (t *TokenSource) AppID() string {
	return t.appID
}

// Token 返回有效的 access_token，过期前自动单飞刷新。
func (t *TokenSource) Token(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}

	t.mu.Lock()
	now := t.nowFn()
	if t.accessToken != "" && now.Before(t.expiresAt) {
		tok := t.accessToken
		t.mu.Unlock()
		return tok, nil
	}

	if t.inflight != nil {
		flight := t.inflight
		t.mu.Unlock()
		return waitTokenFlight(ctx, flight)
	}

	flight := &tokenFlight{done: make(chan struct{})}
	t.inflight = flight
	t.mu.Unlock()

	go t.refreshFlight(flight)

	return waitTokenFlight(ctx, flight)
}

// Invalidate 仅在缓存凭证与 failedToken 一致时将其清空。
func (t *TokenSource) Invalidate(failedToken string) {
	failedToken = strings.TrimSpace(failedToken)
	if failedToken == "" {
		return
	}
	t.mu.Lock()
	if t.accessToken == failedToken {
		t.accessToken = ""
		t.expiresAt = time.Time{}
	}
	t.mu.Unlock()
}

func waitTokenFlight(ctx context.Context, flight *tokenFlight) (string, error) {
	select {
	case <-flight.done:
		return flight.token, flight.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (t *TokenSource) refreshFlight(flight *tokenFlight) {
	timeout := t.httpClient.Timeout
	if timeout <= 0 {
		timeout = defaultTokenHTTPTimeout
	}
	reqCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	tok, expiresIn, err := t.requestToken(reqCtx)

	t.mu.Lock()
	if err == nil {
		now := t.nowFn()
		ttl := time.Duration(expiresIn) * time.Second
		effectiveTTL := ttl - tokenRefreshSkew
		if effectiveTTL <= 0 {
			effectiveTTL = min(ttl/2, 5*time.Second)
			if effectiveTTL <= 0 {
				effectiveTTL = ttl
			}
		}
		t.accessToken = tok
		t.expiresAt = now.Add(effectiveTTL)
		logger.Debug("QQBot access_token 刷新成功",
			logger.S("app_id", t.appID),
			logger.I64("expires_in", expiresIn))
	} else {
		logger.Warn("QQBot 获取 access_token 失败",
			logger.S("app_id", t.appID),
			logger.Err(err))
	}
	flight.token = tok
	flight.err = err
	t.inflight = nil
	close(flight.done)
	t.mu.Unlock()
}

type tokenRequestPayload struct {
	AppID        string `json:"appId"`
	ClientSecret string `json:"clientSecret"`
}

type tokenResponsePayload struct {
	AccessToken string    `json:"access_token"`
	ExpiresIn   flexInt64 `json:"expires_in"`
	Code        int       `json:"code"`
	Message     string    `json:"message"`
}

func (t *TokenSource) requestToken(ctx context.Context) (token string, expiresIn int64, err error) {
	bodyBytes, err := json.Marshal(tokenRequestPayload{
		AppID:        t.appID,
		ClientSecret: t.clientSecret,
	})
	if err != nil {
		return "", 0, errors.New("qqbot token: 序列化凭证请求失败")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.tokenURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return "", 0, errors.New("qqbot token: 构造凭证请求失败")
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := t.httpClient.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("qqbot token: 请求凭证端点失败: %s", redactSensitive(err.Error(), t.clientSecret, ""))
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxTokenRespBytes+1))
	if err != nil {
		return "", 0, fmt.Errorf("qqbot token: 读取凭证响应失败 (status=%d)", resp.StatusCode)
	}
	if int64(len(raw)) > maxTokenRespBytes {
		return "", 0, fmt.Errorf("qqbot token: 凭证响应体超过上限 (%d bytes, status=%d)", maxTokenRespBytes, resp.StatusCode)
	}

	var parsed tokenResponsePayload
	unmarshalErr := json.Unmarshal(raw, &parsed)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(parsed.Message)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return "", 0, fmt.Errorf("qqbot token: 获取凭证失败 (status=%d, code=%d): %s",
			resp.StatusCode, parsed.Code, redactSensitive(msg, t.clientSecret, parsed.AccessToken))
	}
	if unmarshalErr != nil {
		return "", 0, errors.New("qqbot token: 解析凭证响应 JSON 失败")
	}
	if parsed.Code != 0 {
		return "", 0, fmt.Errorf("qqbot token: 服务端拒绝签发凭证 (code=%d): %s",
			parsed.Code, redactSensitive(strings.TrimSpace(parsed.Message), t.clientSecret, parsed.AccessToken))
	}

	tok := strings.TrimSpace(parsed.AccessToken)
	if tok == "" {
		return "", 0, errors.New("qqbot token: 响应缺少 access_token")
	}
	if int64(parsed.ExpiresIn) <= 0 {
		return "", 0, fmt.Errorf("qqbot token: 响应 expires_in 非法 (%d)", int64(parsed.ExpiresIn))
	}
	return tok, int64(parsed.ExpiresIn), nil
}

// flexInt64 兼容 expires_in 为数字或数字字符串两种 JSON 格式。
type flexInt64 int64

func (f *flexInt64) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		var unquoted string
		if err := json.Unmarshal(b, &unquoted); err != nil {
			return err
		}
		s = strings.TrimSpace(unquoted)
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return fmt.Errorf("invalid expires_in %q: %w", s, err)
	}
	*f = flexInt64(v)
	return nil
}

func redactSensitive(text string, secrets ...string) string {
	out := text
	for _, sec := range secrets {
		if sec != "" && strings.Contains(out, sec) {
			out = strings.ReplaceAll(out, sec, "[REDACTED]")
		}
	}
	return out
}
