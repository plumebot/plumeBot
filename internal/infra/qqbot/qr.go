package qqbot

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/qrcode"
)

const (
	defaultQRAPIBaseURL     = "https://q.qq.com"
	defaultQRConnectBaseURL = "https://q.qq.com/qqbot/openclaw/connect.html"
	defaultQRSource         = "plumebot"
	defaultQRTimeout        = 10 * time.Second
	defaultQRSessionTTL     = 5 * time.Minute
	maxQRResponseBytes      = 2 << 20

	bindStatusNone      = 0
	bindStatusPending   = 1
	bindStatusCompleted = 2
	bindStatusExpired   = 3
)

// QRConnectOptions 配置 QQBot 官方扫码绑定适配器。
type QRConnectOptions struct {
	BaseURL        string
	ConnectBaseURL string
	Source         string
	HTTPClient     *http.Client
	SessionTTL     time.Duration
}

// QRConnectProvider 实现 QQ 官方机器人的扫码绑定协议（q.qq.com/lite + AES-256-GCM）。
type QRConnectProvider struct {
	baseURL        string
	connectBaseURL string
	source         string
	httpClient     *http.Client
	sessionTTL     time.Duration
}

func NewQRConnectProvider(opts ...QRConnectOptions) *QRConnectProvider {
	var opt QRConnectOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	baseURL := strings.TrimRight(strings.TrimSpace(opt.BaseURL), "/")
	if baseURL == "" {
		baseURL = defaultQRAPIBaseURL
	}
	connectURL := strings.TrimSpace(opt.ConnectBaseURL)
	if connectURL == "" {
		connectURL = defaultQRConnectBaseURL
	}
	source := strings.TrimSpace(opt.Source)
	if source == "" {
		source = defaultQRSource
	}
	httpClient := opt.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultQRTimeout}
	}
	ttl := opt.SessionTTL
	if ttl <= 0 {
		ttl = defaultQRSessionTTL
	}
	return &QRConnectProvider{
		baseURL:        baseURL,
		connectBaseURL: connectURL,
		source:         source,
		httpClient:     httpClient,
		sessionTTL:     ttl,
	}
}

func (p *QRConnectProvider) Platform() string {
	return entity.PlatformQQBot
}

type qqQRHandle struct {
	mu     sync.Mutex
	taskID string
	key    []byte
}

func (h *qqQRHandle) zeroKeyLocked() {
	if len(h.key) > 0 {
		clear(h.key)
		h.key = nil
	}
}

type createBindTaskReq struct {
	Key string `json:"key"`
}

type createBindTaskResp struct {
	RetCode int    `json:"retcode"`
	Msg     string `json:"msg"`
	Data    struct {
		TaskID string `json:"task_id"`
	} `json:"data"`
}

type pollBindResultReq struct {
	TaskID string `json:"task_id"`
}

type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	trimmed := strings.TrimSpace(string(b))
	if trimmed == "" || trimmed == "null" {
		*f = ""
		return nil
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = flexString(strings.TrimSpace(s))
		return nil
	}
	*f = flexString(trimmed)
	return nil
}

type pollBindResultResp struct {
	RetCode int    `json:"retcode"`
	Msg     string `json:"msg"`
	Data    struct {
		Status           int        `json:"status"`
		BotAppID         flexString `json:"bot_appid"`
		BotEncryptSecret string     `json:"bot_encrypt_secret"`
		UserOpenID       string     `json:"user_openid"`
	} `json:"data"`
}

func (p *QRConnectProvider) Start(ctx context.Context, _ entity.QRConnectTarget) (entity.QRStartResult, error) {
	keyBytes := make([]byte, 32)
	if _, err := rand.Read(keyBytes); err != nil {
		return entity.QRStartResult{}, fmt.Errorf("qqbot qr: 生成临时密钥失败: %w", err)
	}
	keyB64 := base64.StdEncoding.EncodeToString(keyBytes)

	var resp createBindTaskResp
	if err := p.postJSON(ctx, p.baseURL+"/lite/create_bind_task", createBindTaskReq{Key: keyB64}, &resp); err != nil {
		clear(keyBytes)
		return entity.QRStartResult{}, err
	}
	if resp.RetCode != 0 {
		clear(keyBytes)
		msg := strings.TrimSpace(resp.Msg)
		if msg == "" {
			msg = fmt.Sprintf("retcode=%d", resp.RetCode)
		}
		return entity.QRStartResult{}, fmt.Errorf("qqbot qr: 创建绑定任务失败: %s", msg)
	}
	taskID := strings.TrimSpace(resp.Data.TaskID)
	if taskID == "" {
		clear(keyBytes)
		return entity.QRStartResult{}, errors.New("qqbot qr: 响应缺少 task_id")
	}

	connectURL := fmt.Sprintf("%s?task_id=%s&source=%s&_wv=2",
		p.connectBaseURL, url.QueryEscape(taskID), url.QueryEscape(p.source))
	qrImage, err := qrcode.EncodePNGDataURL(connectURL, 260)
	if err != nil {
		clear(keyBytes)
		return entity.QRStartResult{}, fmt.Errorf("qqbot qr: 本地生成二维码失败: %w", err)
	}

	return entity.QRStartResult{
		QRImage:   qrImage,
		QRURL:     connectURL,
		ExpiresAt: time.Now().Add(p.sessionTTL).Unix(),
		Message:   "请使用手机 QQ 扫描二维码并确认绑定机器人",
		Handle: &qqQRHandle{
			taskID: taskID,
			key:    keyBytes,
		},
	}, nil
}

func (p *QRConnectProvider) Poll(ctx context.Context, handle any) (entity.QRPollResult, error) {
	h, ok := handle.(*qqQRHandle)
	if !ok || h == nil {
		return entity.QRPollResult{}, errors.New("qqbot qr: 无效的扫码会话句柄")
	}

	h.mu.Lock()
	taskID := h.taskID
	hasKey := len(h.key) == 32
	h.mu.Unlock()
	if taskID == "" || !hasKey {
		return entity.QRPollResult{}, errors.New("qqbot qr: 扫码会话已失效")
	}

	var resp pollBindResultResp
	if err := p.postJSON(ctx, p.baseURL+"/lite/poll_bind_result", pollBindResultReq{TaskID: taskID}, &resp); err != nil {
		return entity.QRPollResult{}, err
	}
	if resp.RetCode != 0 {
		msg := strings.TrimSpace(resp.Msg)
		if msg == "" {
			msg = fmt.Sprintf("retcode=%d", resp.RetCode)
		}
		return entity.QRPollResult{
			Status:  entity.QRStatusError,
			Message: "轮询绑定状态失败: " + msg,
		}, nil
	}

	switch resp.Data.Status {
	case bindStatusNone:
		return entity.QRPollResult{
			Status:  entity.QRStatusPending,
			Message: "等待手机 QQ 扫描二维码…",
		}, nil
	case bindStatusPending:
		return entity.QRPollResult{
			Status:  entity.QRStatusScanned,
			Message: "已扫码，请在手机 QQ 上确认授权…",
		}, nil
	case bindStatusExpired:
		h.mu.Lock()
		h.zeroKeyLocked()
		h.mu.Unlock()
		return entity.QRPollResult{
			Status:  entity.QRStatusExpired,
			Message: "二维码已过期，请重新生成",
		}, nil
	case bindStatusCompleted:
		appID := strings.TrimSpace(string(resp.Data.BotAppID))
		if appID == "" || strings.TrimSpace(resp.Data.BotEncryptSecret) == "" {
			return entity.QRPollResult{}, errors.New("qqbot qr: 绑定成功响应缺少凭证字段")
		}
		h.mu.Lock()
		keyCopy := append([]byte(nil), h.key...)
		h.zeroKeyLocked()
		h.mu.Unlock()
		defer clear(keyCopy)

		secret, err := decryptAESGCMBase64(resp.Data.BotEncryptSecret, keyCopy)
		if err != nil {
			return entity.QRPollResult{}, fmt.Errorf("qqbot qr: 解密 bot_encrypt_secret 失败: %w", err)
		}
		if strings.TrimSpace(secret) == "" {
			return entity.QRPollResult{}, errors.New("qqbot qr: 解密后的密钥为空")
		}
		return entity.QRPollResult{
			Status:       entity.QRStatusSucceeded,
			Message:      "QQ 官方机器人扫码绑定成功",
			AccountHint:  appID,
			AppID:        appID,
			ClientSecret: secret,
		}, nil
	default:
		return entity.QRPollResult{
			Status:  entity.QRStatusPending,
			Message: "等待手机 QQ 扫码确认…",
		}, nil
	}
}

func (p *QRConnectProvider) Cleanup(handle any) {
	if h, ok := handle.(*qqQRHandle); ok && h != nil {
		h.mu.Lock()
		h.zeroKeyLocked()
		h.mu.Unlock()
	}
}

func (p *QRConnectProvider) postJSON(ctx context.Context, targetURL string, reqBody any, dst any) error {
	rawReq, err := json.Marshal(reqBody)
	if err != nil {
		return fmt.Errorf("qqbot qr: 序列化请求失败: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(rawReq))
	if err != nil {
		return fmt.Errorf("qqbot qr: 构造请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("qqbot qr: 请求失败: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxQRResponseBytes))
	if err != nil {
		return fmt.Errorf("qqbot qr: 读取响应失败: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("qqbot qr: 上游返回 HTTP %d", resp.StatusCode)
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return fmt.Errorf("qqbot qr: 解析响应 JSON 失败: %w", err)
	}
	return nil
}

func decryptAESGCMBase64(encryptedB64 string, key []byte) (string, error) {
	if len(key) != 32 {
		return "", errors.New("密钥长度必须为 32 字节")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encryptedB64))
	if err != nil {
		return "", err
	}
	if len(raw) < 12+16 {
		return "", errors.New("密文长度不足")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	plain, err := gcm.Open(nil, raw[:12], raw[12:], nil)
	if err != nil {
		return "", err
	}
	defer clear(plain)
	return string(plain), nil
}
