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

	tokenRefreshSkew              = 60 * time.Second
	tokenPreRefreshSkew           = 120 * time.Second
	minTokenPreRefreshTTL         = 180 * time.Second
	defaultPreRefreshRetryInitial = 5 * time.Second
	defaultPreRefreshRetryMax     = 30 * time.Second
	defaultTokenHTTPTimeout       = 10 * time.Second
	maxTokenRespBytes             = 64 << 10 // 64 KiB
)

// TokenSourceOptions 配置 TokenSource 的可选参数。
type TokenSourceOptions struct {
	TokenURL               string
	HTTPClient             *http.Client
	Now                    func() time.Time
	PreRefreshLead         time.Duration
	PreRefreshMinTTL       time.Duration
	PreRefreshRetryBackoff time.Duration
}

type tokenFlight struct {
	done  chan struct{}
	token string
	err   error
}

// TokenSource 管理 QQBot AppAccessToken 的缓存、单飞刷新与提前续期。
type TokenSource struct {
	appID                  string
	clientSecret           string
	tokenURL               string
	httpClient             *http.Client
	ownsHTTPClient         bool
	nowFn                  func() time.Time
	preRefreshLead         time.Duration
	preRefreshMinTTL       time.Duration
	preRefreshRetryInitial time.Duration
	preRefreshRetryMax     time.Duration
	refreshNotifyCh        chan struct{}

	mu             sync.Mutex
	accessToken    string
	expiresAt      time.Time
	preRefreshAt   time.Time
	tokenGen       uint64
	autoRefreshing bool
	inflight       *tokenFlight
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
	ownsHTTPClient := false
	if httpClient == nil {
		httpClient = newDefaultHTTPClient(defaultTokenHTTPTimeout)
		ownsHTTPClient = true
	}
	nowFn := opt.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	preRefreshLead := opt.PreRefreshLead
	if preRefreshLead <= 0 {
		preRefreshLead = tokenPreRefreshSkew
	}
	preRefreshMinTTL := opt.PreRefreshMinTTL
	if preRefreshMinTTL <= 0 {
		preRefreshMinTTL = minTokenPreRefreshTTL
	}
	retryInitial := opt.PreRefreshRetryBackoff
	if retryInitial <= 0 {
		retryInitial = defaultPreRefreshRetryInitial
	}
	retryMax := defaultPreRefreshRetryMax
	if retryMax < retryInitial {
		retryMax = retryInitial
	}

	return &TokenSource{
		appID:                  appID,
		clientSecret:           clientSecret,
		tokenURL:               tokenURL,
		httpClient:             httpClient,
		ownsHTTPClient:         ownsHTTPClient,
		nowFn:                  nowFn,
		preRefreshLead:         preRefreshLead,
		preRefreshMinTTL:       preRefreshMinTTL,
		preRefreshRetryInitial: retryInitial,
		preRefreshRetryMax:     retryMax,
		refreshNotifyCh:        make(chan struct{}, 1),
	}, nil
}

func (t *TokenSource) AppID() string {
	return t.appID
}

// CloseIdleConnections 关闭内部默认 HTTP 连接池中的空闲连接。
func (t *TokenSource) CloseIdleConnections() {
	if t != nil && t.ownsHTTPClient && t.httpClient != nil {
		t.httpClient.CloseIdleConnections()
	}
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
		t.preRefreshAt = time.Time{}
		t.tokenGen++
		t.notifyRefreshScheduleLocked()
	}
	t.mu.Unlock()
}

// RunAutoRefresh 在后台静默预刷新即将过期的凭证，随 ctx 取消退出。
func (t *TokenSource) RunAutoRefresh(ctx context.Context) {
	t.mu.Lock()
	if t.autoRefreshing {
		t.mu.Unlock()
		return
	}
	t.autoRefreshing = true
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		t.autoRefreshing = false
		t.mu.Unlock()
	}()

	timer := time.NewTimer(time.Hour)
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	defer timer.Stop()

	var observedGen uint64
	var retryBackoff time.Duration

	for {
		if ctx.Err() != nil {
			return
		}

		t.mu.Lock()
		select {
		case <-t.refreshNotifyCh:
		default:
		}
		if t.accessToken == "" || t.preRefreshAt.IsZero() {
			t.mu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-t.refreshNotifyCh:
				continue
			}
		}

		gen := t.tokenGen
		preAt := t.preRefreshAt
		expAt := t.expiresAt
		now := t.nowFn()
		if !now.Before(expAt) {
			t.preRefreshAt = time.Time{}
			t.mu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-t.refreshNotifyCh:
				continue
			}
		}
		if gen != observedGen {
			observedGen = gen
			retryBackoff = 0
		}
		waitDur := preAt.Sub(now)
		t.mu.Unlock()

		if waitDur > 0 {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(waitDur)
			select {
			case <-ctx.Done():
				return
			case <-t.refreshNotifyCh:
				continue
			case <-timer.C:
			}
		}

		err := t.proactiveRefreshOnce(ctx, gen)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			continue
		}

		if retryBackoff <= 0 {
			retryBackoff = t.preRefreshRetryInitial
		} else {
			retryBackoff = nextBackoff(retryBackoff, t.preRefreshRetryMax)
		}

		t.mu.Lock()
		if t.tokenGen == gen && t.accessToken != "" {
			nextAt := t.nowFn().Add(retryBackoff)
			if nextAt.Before(t.expiresAt) {
				t.preRefreshAt = nextAt
			} else {
				t.preRefreshAt = time.Time{}
			}
		}
		t.mu.Unlock()
	}
}

func (t *TokenSource) proactiveRefreshOnce(ctx context.Context, expectedGen uint64) error {
	t.mu.Lock()
	if t.tokenGen != expectedGen || t.accessToken == "" {
		t.mu.Unlock()
		return nil
	}
	if !t.nowFn().Before(t.expiresAt) {
		t.preRefreshAt = time.Time{}
		t.mu.Unlock()
		return nil
	}
	if t.inflight != nil {
		flight := t.inflight
		t.mu.Unlock()
		_, err := waitTokenFlight(ctx, flight)
		return err
	}

	flight := &tokenFlight{done: make(chan struct{})}
	t.inflight = flight
	t.mu.Unlock()

	go t.refreshFlight(flight)
	_, err := waitTokenFlight(ctx, flight)
	return err
}

func (t *TokenSource) calcPreRefreshAt(now time.Time, ttl time.Duration, expiresAt time.Time) time.Time {
	if ttl <= t.preRefreshMinTTL {
		return time.Time{}
	}
	preRefreshTTL := ttl - t.preRefreshLead
	if preRefreshTTL <= 0 {
		return time.Time{}
	}
	candidate := now.Add(preRefreshTTL)
	if !candidate.Before(expiresAt) {
		return time.Time{}
	}
	return candidate
}

func (t *TokenSource) notifyRefreshScheduleLocked() {
	if t.refreshNotifyCh == nil {
		return
	}
	select {
	case t.refreshNotifyCh <- struct{}{}:
	default:
	}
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
		t.preRefreshAt = t.calcPreRefreshAt(now, ttl, t.expiresAt)
		t.tokenGen++
		t.notifyRefreshScheduleLocked()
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
