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
	// DefaultTokenURL 是腾讯 QQ 官方机器人获取 AppAccessToken 的标准端点。
	DefaultTokenURL = "https://bots.qq.com/app/getAppAccessToken"

	// tokenRefreshSkew 为凭证提前续期时间窗（提前 60 秒视为过期）。
	tokenRefreshSkew = 60 * time.Second

	defaultTokenHTTPTimeout = 10 * time.Second
	maxTokenRespBytes       = 64 << 10 // 64 KiB
)

// TokenSourceOptions 配置 TokenSource 的可选参数（主要供测试注入自定义端点、HTTP 客户端与时钟）。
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

// TokenSource 负责管理 QQ 官方机器人 AppAccessToken 的获取、单飞并发刷新、提前 60s 自动续期与 401 失效重刷。
// 安全约束：clientSecret 与 accessToken 严禁写入任何日志或错误文本。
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

// NewTokenSource 创建凭证管理器并校验必填密钥。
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

// AppID 返回当前机器人绑定的 AppID。
func (t *TokenSource) AppID() string {
	return t.appID
}

// Token 返回当前有效的 access_token；若未获取或距离过期不足 60s，则通过单飞机制自动刷新。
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

// Invalidate 标记指定的失效 token 过期；仅当缓存中的当前 token 仍等于 failedToken 时才清空，防止并发 401 误清已刷新的新凭证。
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

// flexInt64 兼容官方接口 expires_in 可能返回 JSON 数字（7200）或数字字符串（"7200"）的两种形态。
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

// redactSensitive 将潜在出现在底层异常字符串中的敏感凭证脱敏替换，确保日志与报错零泄露。
func redactSensitive(text string, secrets ...string) string {
	out := text
	for _, sec := range secrets {
		if sec != "" && strings.Contains(out, sec) {
			out = strings.ReplaceAll(out, sec, "[REDACTED]")
		}
	}
	return out
}
