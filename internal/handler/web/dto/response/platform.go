package response

type OneBotConfigView struct {
	SelfID            string `json:"self_id"`
	WsURL             string `json:"ws_url"`
	AccessTokenSet    bool   `json:"access_token_set"`
	AccessTokenMasked string `json:"access_token_masked"`
	WebUIURL          string `json:"webui_url"`
	WebUITokenSet     bool   `json:"webui_token_set"`
	WebUITokenMasked  string `json:"webui_token_masked"`
}

type QQBotConfigView struct {
	AppID              string `json:"app_id"`
	ClientSecretSet    bool   `json:"client_secret_set"`
	ClientSecretMasked string `json:"client_secret_masked"`
	Sandbox            bool   `json:"sandbox"`
}

type PlatformConfigView struct {
	Name          string            `json:"name"`
	DisplayName   string            `json:"display_name"`
	Platform      string            `json:"platform"`
	Ready         bool              `json:"ready"`
	IsRunning     bool              `json:"is_running"`
	BoundAgents   []string          `json:"bound_agents"`
	MissingFields []string          `json:"missing_fields"`
	EnvOverridden map[string]bool   `json:"env_overridden"`
	CreatedAt     int64             `json:"created_at"`
	UpdatedAt     int64             `json:"updated_at"`
	OneBot        *OneBotConfigView `json:"onebot,omitempty"`
	QQBot         *QQBotConfigView  `json:"qqbot,omitempty"`
}

type PlatformConfigList struct {
	Items              []PlatformConfigView `json:"items"`
	RuntimeConfig      string               `json:"runtime_config"`
	RuntimePlatform    string               `json:"runtime_platform"`
	SupportedPlatforms []string             `json:"supported_platforms"`
}

type PlatformConfigUpdateResult struct {
	Config          PlatformConfigView `json:"config"`
	RestartRequired bool               `json:"restart_required"`
}

type AgentPlatform struct {
	Agent                string `json:"agent"`
	Platform             string `json:"platform"`
	ActivePlatform       string `json:"active_platform"`
	PlatformConfig       string `json:"platform_config"`
	ActivePlatformConfig string `json:"active_platform_config"`
	UpdatedAt            int64  `json:"updated_at"`
}

type AgentPlatformList struct {
	Items              []AgentPlatform `json:"items"`
	SupportedPlatforms []string        `json:"supported_platforms"`
	PlatformReadiness  map[string]bool `json:"platform_readiness"`
	ConfigReadiness    map[string]bool `json:"config_readiness"`
}

type AgentPlatformSetResult struct {
	Agent                string `json:"agent"`
	Platform             string `json:"platform"`
	ActivePlatform       string `json:"active_platform"`
	PlatformConfig       string `json:"platform_config"`
	ActivePlatformConfig string `json:"active_platform_config"`
	UpdatedAt            int64  `json:"updated_at"`
	ClearedSchedules     int64  `json:"cleared_schedules"`
	RestartRequired      bool   `json:"restart_required"`
}

type QRSessionView struct {
	SessionID  string `json:"session_id"`
	Platform   string `json:"platform"`
	ConfigName string `json:"config_name"`
	Mode       string `json:"mode"`
	Status     string `json:"status"`
	Message    string `json:"message"`
	QRImage    string `json:"qr_image"`
	QRURL      string `json:"qr_url,omitempty"`
	ExpiresAt  int64  `json:"expires_at"`
}

type QRSessionPollView struct {
	SessionID       string              `json:"session_id"`
	Platform        string              `json:"platform"`
	ConfigName      string              `json:"config_name"`
	Status          string              `json:"status"`
	Message         string              `json:"message"`
	ExpiresAt       int64               `json:"expires_at"`
	AccountHint     string              `json:"account_hint,omitempty"`
	Config          *PlatformConfigView `json:"config,omitempty"`
	RestartRequired bool                `json:"restart_required"`
}
