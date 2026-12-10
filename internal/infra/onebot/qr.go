package onebot

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	defaultOneBotQRTimeout    = 10 * time.Second
	defaultOneBotQRSessionTTL = 5 * time.Minute
	maxOneBotQRRespBytes      = 2 << 20
)

// QRConnectOptions 配置 NapCat WebUI 扫码登录适配器。
type QRConnectOptions struct {
	HTTPClient *http.Client
	SessionTTL time.Duration
}

// QRConnectProvider 实现基于 NapCat WebUI HTTP API 的扫码登录适配器。
type QRConnectProvider struct {
	httpClient *http.Client
	sessionTTL time.Duration
}

func NewQRConnectProvider(opts ...QRConnectOptions) *QRConnectProvider {
	var opt QRConnectOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	httpClient := opt.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultOneBotQRTimeout}
	}
	ttl := opt.SessionTTL
	if ttl <= 0 {
		ttl = defaultOneBotQRSessionTTL
	}
	return &QRConnectProvider{
		httpClient: httpClient,
		sessionTTL: ttl,
	}
}

func (p *QRConnectProvider) Platform() string {
	return entity.PlatformOneBot
}

type onebotQRHandle struct {
	mu         sync.Mutex
	webuiURL   string
	webuiToken string
	cred       string
}

func (h *onebotQRHandle) clearCred() {
	h.mu.Lock()
	h.cred = ""
	h.webuiToken = ""
	h.mu.Unlock()
}

func (p *QRConnectProvider) Start(ctx context.Context, target entity.QRConnectTarget) (entity.QRStartResult, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(target.WebUIURL), "/")
	if !isValidWebUIURL(baseURL) {
		return entity.QRStartResult{}, entity.ValidationErrorf("NapCat WebUI 地址非法或未配置（需为 http:// 或 https:// 地址）")
	}

	cred, err := p.loginWebUI(ctx, baseURL, strings.TrimSpace(target.WebUIToken))
	if err != nil {
		return entity.QRStartResult{}, err
	}

	qrImage, qrURL, alreadyLoggedIn, uin, nick, err := p.fetchQRCode(ctx, baseURL, cred)
	if err != nil {
		return entity.QRStartResult{}, err
	}
	if alreadyLoggedIn {
		return entity.QRStartResult{
			ExpiresAt: time.Now().Add(p.sessionTTL).Unix(),
			Message:   formatLoggedInHint(uin, nick),
			Handle: &onebotQRHandle{
				webuiURL:   baseURL,
				webuiToken: strings.TrimSpace(target.WebUIToken),
				cred:       cred,
			},
		}, nil
	}

	return entity.QRStartResult{
		QRImage:   qrImage,
		QRURL:     qrURL,
		ExpiresAt: time.Now().Add(p.sessionTTL).Unix(),
		Message:   "请使用手机 QQ 扫描二维码登录 NapCat",
		Handle: &onebotQRHandle{
			webuiURL:   baseURL,
			webuiToken: strings.TrimSpace(target.WebUIToken),
			cred:       cred,
		},
	}, nil
}

func (p *QRConnectProvider) Poll(ctx context.Context, handle any) (entity.QRPollResult, error) {
	h, ok := handle.(*onebotQRHandle)
	if !ok || h == nil {
		return entity.QRPollResult{}, errors.New("onebot qr: 无效的扫码会话句柄")
	}
	h.mu.Lock()
	baseURL := h.webuiURL
	cred := h.cred
	wuToken := h.webuiToken
	h.mu.Unlock()
	if baseURL == "" || cred == "" {
		return entity.QRPollResult{}, errors.New("onebot qr: 扫码会话已失效")
	}

	var statusResp struct {
		Code    int    `json:"code"`
		Status  any    `json:"status"`
		Message string `json:"message"`
		Data    struct {
			IsLogin bool   `json:"isLogin"`
			Uin     string `json:"uin"`
			Nick    string `json:"nick"`
			Qrcode  string `json:"qrcodeurl"`
		} `json:"data"`
	}
	if err := p.postJSON(ctx, baseURL+"/api/QQLogin/CheckLoginStatus", cred, map[string]any{}, &statusResp); err != nil {
		return entity.QRPollResult{}, err
	}

	if !statusResp.Data.IsLogin {
		return entity.QRPollResult{
			Status:  entity.QRStatusPending,
			Message: "等待手机 QQ 扫码并确认登录 NapCat…",
		}, nil
	}

	uin := strings.TrimSpace(statusResp.Data.Uin)
	nick := strings.TrimSpace(statusResp.Data.Nick)
	if uin == "" {
		uin, nick = p.fetchLoginInfoFallback(ctx, baseURL, cred)
	}
	h.clearCred()

	return entity.QRPollResult{
		Status:      entity.QRStatusSucceeded,
		Message:     formatLoggedInHint(uin, nick),
		AccountHint: formatLoggedInHint(uin, nick),
		SelfID:      uin,
		WebUIURL:    baseURL,
		WebUIToken:  wuToken,
	}, nil
}

func (p *QRConnectProvider) Cleanup(handle any) {
	if h, ok := handle.(*onebotQRHandle); ok && h != nil {
		h.clearCred()
	}
}

func (p *QRConnectProvider) loginWebUI(ctx context.Context, baseURL, token string) (string, error) {
	sum := sha256.Sum256([]byte(token + ".napcat"))
	hashHex := hex.EncodeToString(sum[:])

	var resp struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Credential string `json:"Credential"`
			Token      string `json:"token"`
		} `json:"data"`
	}
	if err := p.postJSON(ctx, baseURL+"/api/auth/login", "", map[string]string{"hash": hashHex}, &resp); err != nil {
		return "", fmt.Errorf("onebot qr: NapCat WebUI 登录失败: %w", err)
	}
	cred := strings.TrimSpace(resp.Data.Credential)
	if cred == "" {
		cred = strings.TrimSpace(resp.Data.Token)
	}
	if cred == "" {
		msg := strings.TrimSpace(resp.Message)
		if msg == "" {
			msg = "未返回鉴权凭证，请检查 WebUI Token"
		}
		return "", fmt.Errorf("onebot qr: NapCat WebUI 鉴权失败: %s", msg)
	}
	return cred, nil
}

func (p *QRConnectProvider) fetchQRCode(ctx context.Context, baseURL, cred string) (qrImage, qrURL string, already bool, uin, nick string, err error) {
	var resp struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Image   string `json:"image"`
			Qrcode  string `json:"qrcode"`
			URL     string `json:"url"`
			IsLogin bool   `json:"isLogin"`
			Uin     string `json:"uin"`
			Nick    string `json:"nick"`
		} `json:"data"`
	}
	if err := p.postJSON(ctx, baseURL+"/api/QQLogin/GetQQLoginQrcode", cred, map[string]any{}, &resp); err != nil {
		return "", "", false, "", "", fmt.Errorf("onebot qr: 获取 NapCat 二维码失败: %w", err)
	}
	if resp.Data.IsLogin {
		return "", "", true, strings.TrimSpace(resp.Data.Uin), strings.TrimSpace(resp.Data.Nick), nil
	}

	img := strings.TrimSpace(resp.Data.Image)
	rawURL := strings.TrimSpace(resp.Data.Qrcode)
	if rawURL == "" {
		rawURL = strings.TrimSpace(resp.Data.URL)
	}
	if img != "" {
		if !strings.HasPrefix(img, "data:image/") {
			img = "data:image/png;base64," + img
		}
		return img, rawURL, false, "", "", nil
	}
	if rawURL != "" {
		generated, genErr := qrcode.EncodePNGDataURL(rawURL, 260)
		if genErr != nil {
			return "", "", false, "", "", fmt.Errorf("onebot qr: 生成二维码图像失败: %w", genErr)
		}
		return generated, rawURL, false, "", "", nil
	}

	msg := strings.TrimSpace(resp.Message)
	if msg == "" {
		msg = "NapCat 未返回二维码数据"
	}
	return "", "", false, "", "", errors.New("onebot qr: " + msg)
}

func (p *QRConnectProvider) fetchLoginInfoFallback(ctx context.Context, baseURL, cred string) (string, string) {
	var resp struct {
		Data struct {
			Uin  string `json:"uin"`
			Nick string `json:"nick"`
		} `json:"data"`
	}
	if err := p.postJSON(ctx, baseURL+"/api/QQLogin/GetQQLoginInfo", cred, map[string]any{}, &resp); err != nil {
		return "", ""
	}
	return strings.TrimSpace(resp.Data.Uin), strings.TrimSpace(resp.Data.Nick)
}

func (p *QRConnectProvider) postJSON(ctx context.Context, targetURL, bearer string, reqBody any, dst any) error {
	rawReq, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(rawReq))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxOneBotQRRespBytes))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.Unmarshal(body, dst)
}

func isValidWebUIURL(raw string) bool {
	if raw == "" || strings.ContainsAny(raw, " \t\r\n") {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func formatLoggedInHint(uin, nick string) string {
	switch {
	case nick != "" && uin != "":
		return fmt.Sprintf("%s (%s)", nick, uin)
	case uin != "":
		return uin
	default:
		return "NapCat QQ 已登录"
	}
}
