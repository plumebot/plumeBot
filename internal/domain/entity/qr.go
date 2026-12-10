package entity

// QRConnectStatus 表示二维码连接会话状态。
type QRConnectStatus string

const (
	QRStatusPending         QRConnectStatus = "pending"
	QRStatusScanned         QRConnectStatus = "scanned"
	QRStatusSucceeded       QRConnectStatus = "succeeded"
	QRStatusExpired         QRConnectStatus = "expired"
	QRStatusError           QRConnectStatus = "error"
	QRStatusAlreadyLoggedIn QRConnectStatus = "already_logged_in"
)

// QRConnectStartRequest 描述发起扫码连接的请求参数。
type QRConnectStartRequest struct {
	Mode        string // "update" | "create"
	ConfigName  string
	DisplayName string
	Platform    string
	Sandbox     bool
	WebUIURL    string
	WebUIToken  string
}

// QRConnectTarget 为下发给平台扫码适配器的连接目标参数。
type QRConnectTarget struct {
	ConfigName string
	Sandbox    bool
	WebUIURL   string
	WebUIToken string
}

// QRStartResult 为扫码适配器初始化后返回的结果。
type QRStartResult struct {
	QRImage   string
	QRURL     string
	ExpiresAt int64
	Message   string
	Handle    any
}

// QRPollResult 为单次轮询扫码适配器后返回的结果。
type QRPollResult struct {
	Status       QRConnectStatus
	Message      string
	AccountHint  string
	AppID        string
	ClientSecret string
	SelfID       string
	WebUIURL     string
	WebUIToken   string
}

// QRSessionView 为发起扫码后返回给调用方的会话视图。
type QRSessionView struct {
	SessionID  string
	Platform   string
	ConfigName string
	Mode       string
	Status     QRConnectStatus
	Message    string
	QRImage    string
	QRURL      string
	ExpiresAt  int64
}

// QRSessionPollView 为轮询扫码状态返回的脱敏视图（绝不含明文密钥）。
type QRSessionPollView struct {
	SessionID       string
	Platform        string
	ConfigName      string
	Status          QRConnectStatus
	Message         string
	ExpiresAt       int64
	AccountHint     string
	Config          *PlatformConfigView
	RestartRequired bool
}
