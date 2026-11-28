package qqbot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"plumebot/pkg/logger"
)

const (
	// ProdOpenAPIBaseURL 是腾讯 QQ 官方机器人正式环境 REST v2 基础地址。
	ProdOpenAPIBaseURL = "https://api.sgroup.qq.com"
	// SandboxOpenAPIBaseURL 是腾讯 QQ 官方机器人沙箱环境 REST v2 基础地址。
	SandboxOpenAPIBaseURL = "https://sandbox.api.sgroup.qq.com"

	defaultOpenAPITimeout = 15 * time.Second
	maxOpenAPIRespBytes   = 4 << 20 // 4 MiB
)

// APIError 表示腾讯 QQ 开放平台 OpenAPI v2 返回的结构化业务或 HTTP 错误。
type APIError struct {
	StatusCode int
	Code       int
	Message    string
	TraceID    string
}

func (e *APIError) Error() string {
	var parts []string
	parts = append(parts, fmt.Sprintf("status=%d", e.StatusCode))
	if e.Code != 0 {
		parts = append(parts, fmt.Sprintf("code=%d", e.Code))
	}
	if e.Message != "" {
		parts = append(parts, "message="+e.Message)
	}
	if e.TraceID != "" {
		parts = append(parts, "trace_id="+e.TraceID)
	}
	return "qqbot openapi: " + strings.Join(parts, " ")
}

// OpenAPIOptions 配置 OpenAPIClient 的运行环境与可选测试桩。
type OpenAPIOptions struct {
	Sandbox    bool
	BaseURL    string // 非空时覆盖正式/沙箱地址（供本地 httptest 使用）
	HTTPClient *http.Client
}

// OpenAPIClient 封装腾讯 QQ 官方机器人 OpenAPI v2 轻量 HTTP 客户端（统一鉴权头 + 401 自动失效重刷重试）。
type OpenAPIClient struct {
	appID       string
	baseURL     string
	tokenSource *TokenSource
	httpClient  *http.Client
}

// NewOpenAPIClient 构造 OpenAPI v2 客户端。
func NewOpenAPIClient(appID string, tokenSource *TokenSource, opts ...OpenAPIOptions) (*OpenAPIClient, error) {
	appID = strings.TrimSpace(appID)
	if appID == "" && tokenSource != nil {
		appID = tokenSource.AppID()
	}
	if appID == "" {
		return nil, errors.New("qqbot openapi: app_id 不能为空")
	}
	if tokenSource == nil {
		return nil, errors.New("qqbot openapi: tokenSource 不能为空")
	}

	var opt OpenAPIOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	baseURL := strings.TrimSpace(opt.BaseURL)
	if baseURL == "" {
		if opt.Sandbox {
			baseURL = SandboxOpenAPIBaseURL
		} else {
			baseURL = ProdOpenAPIBaseURL
		}
	}
	baseURL = strings.TrimRight(baseURL, "/")

	httpClient := opt.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultOpenAPITimeout}
	}

	return &OpenAPIClient{
		appID:       appID,
		baseURL:     baseURL,
		tokenSource: tokenSource,
		httpClient:  httpClient,
	}, nil
}

// BaseURL 返回当前客户端生效的基础地址（正式或沙箱）。
func (c *OpenAPIClient) BaseURL() string {
	return c.baseURL
}

// Get 发送 GET 请求并反序列化响应 JSON。
func (c *OpenAPIClient) Get(ctx context.Context, path string, respOut any) error {
	return c.Do(ctx, http.MethodGet, path, nil, respOut)
}

// Post 发送 POST 请求并反序列化响应 JSON。
func (c *OpenAPIClient) Post(ctx context.Context, path string, reqBody, respOut any) error {
	return c.Do(ctx, http.MethodPost, path, reqBody, respOut)
}

// Patch 发送 PATCH 请求并反序列化响应 JSON。
func (c *OpenAPIClient) Patch(ctx context.Context, path string, reqBody, respOut any) error {
	return c.Do(ctx, http.MethodPatch, path, reqBody, respOut)
}

// Delete 发送 DELETE 请求并反序列化响应 JSON。
func (c *OpenAPIClient) Delete(ctx context.Context, path string, reqBody, respOut any) error {
	return c.Do(ctx, http.MethodDelete, path, reqBody, respOut)
}

type gatewayResponse struct {
	URL string `json:"url"`
}

// GatewayURL 调用 GET /gateway 获取官方下发的 WebSocket 接入点地址。
func (c *OpenAPIClient) GatewayURL(ctx context.Context) (string, error) {
	var out gatewayResponse
	if err := c.Get(ctx, "/gateway", &out); err != nil {
		return "", err
	}
	u := strings.TrimSpace(out.URL)
	if u == "" {
		return "", errors.New("qqbot openapi: /gateway 响应缺少 url 字段")
	}
	return u, nil
}

type apiErrorEnvelope struct {
	Code    int    `json:"code"`
	ErrCode int    `json:"err_code"`
	Message string `json:"message"`
	Msg     string `json:"msg"`
	TraceID string `json:"trace_id"`
}

// Do 执行一次 OpenAPI v2 请求；若服务端返回 HTTP 401，自动调用 TokenSource.Invalidate 并重刷凭证重试 1 次。
func (c *OpenAPIClient) Do(ctx context.Context, method, path string, reqBody, respOut any) error {
	var bodyBytes []byte
	if reqBody != nil {
		var err error
		bodyBytes, err = json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("qqbot openapi: 序列化请求体失败: %w", err)
		}
	}

	targetURL := c.resolveURL(path)

	for attempt := 0; attempt < 2; attempt++ {
		tok, err := c.tokenSource.Token(ctx)
		if err != nil {
			return err
		}

		var bodyReader io.Reader
		if bodyBytes != nil {
			bodyReader = bytes.NewReader(bodyBytes)
		}

		req, err := http.NewRequestWithContext(ctx, method, targetURL, bodyReader)
		if err != nil {
			return fmt.Errorf("qqbot openapi: 构造请求失败: %w", err)
		}
		req.Header.Set("Authorization", "QQBot "+tok)
		req.Header.Set("X-Union-Appid", c.appID)
		req.Header.Set("Content-Type", "application/json")

		resp, err := c.httpClient.Do(req)
		if err != nil {
			return fmt.Errorf("qqbot openapi: 请求 %s %s 失败: %s",
				method, normalizeLogPath(path), redactSensitive(err.Error(), tok))
		}

		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxOpenAPIRespBytes+1))
		_ = resp.Body.Close()
		if readErr != nil {
			return fmt.Errorf("qqbot openapi: 读取响应失败 (status=%d): %w", resp.StatusCode, readErr)
		}
		if int64(len(raw)) > maxOpenAPIRespBytes {
			return fmt.Errorf("qqbot openapi: 响应体超过上限 (%d bytes, status=%d)", maxOpenAPIRespBytes, resp.StatusCode)
		}

		if resp.StatusCode == http.StatusUnauthorized && attempt == 0 {
			c.tokenSource.Invalidate(tok)
			logger.Warn("QQBot OpenAPI 返回 401，已失效旧 token 并重试",
				logger.S("method", method),
				logger.S("path", normalizeLogPath(path)))
			continue
		}

		traceID := strings.TrimSpace(resp.Header.Get("X-Tps-trace-id"))
		if apiErr := parseAPIError(resp.StatusCode, raw, traceID, tok); apiErr != nil {
			return apiErr
		}

		if respOut != nil && len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, respOut); err != nil {
				return fmt.Errorf("qqbot openapi: 解析响应 JSON 失败: %w", err)
			}
		}
		return nil
	}

	return errors.New("qqbot openapi: 请求重试超限")
}

func (c *OpenAPIClient) resolveURL(path string) string {
	path = strings.TrimSpace(path)
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		return path
	}
	if path == "" {
		return c.baseURL
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return c.baseURL + path
}

func normalizeLogPath(path string) string {
	path = strings.TrimSpace(path)
	if idx := strings.IndexByte(path, '?'); idx >= 0 {
		return path[:idx]
	}
	return path
}

func parseAPIError(statusCode int, raw []byte, headerTraceID, activeToken string) *APIError {
	var env apiErrorEnvelope
	hasJSON := len(bytes.TrimSpace(raw)) > 0 && json.Unmarshal(raw, &env) == nil

	code := env.Code
	if code == 0 && env.ErrCode != 0 {
		code = env.ErrCode
	}

	isHTTPError := statusCode < 200 || statusCode >= 300
	if !isHTTPError && (!hasJSON || code == 0) {
		return nil
	}

	msg := strings.TrimSpace(env.Message)
	if msg == "" {
		msg = strings.TrimSpace(env.Msg)
	}
	if msg == "" && isHTTPError {
		trimmed := strings.TrimSpace(string(raw))
		trimmed = truncateUTF8(trimmed, 256)
		if trimmed != "" && !hasJSON {
			msg = trimmed
		} else {
			msg = http.StatusText(statusCode)
		}
	}
	msg = redactSensitive(msg, activeToken)

	traceID := headerTraceID
	if traceID == "" {
		traceID = strings.TrimSpace(env.TraceID)
	}

	return &APIError{
		StatusCode: statusCode,
		Code:       code,
		Message:    msg,
		TraceID:    traceID,
	}
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.ToValidUTF8(s[:cut], "") + "..."
}
