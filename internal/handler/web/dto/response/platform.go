package response

type OneBotConfigView struct {
	SelfID            string `json:"self_id"`
	WsURL             string `json:"ws_url"`
	AccessTokenSet    bool   `json:"access_token_set"`
	AccessTokenMasked string `json:"access_token_masked"`
}

type QQBotConfigView struct {
	AppID              string `json:"app_id"`
	ClientSecretSet    bool   `json:"client_secret_set"`
	ClientSecretMasked string `json:"client_secret_masked"`
	Sandbox            bool   `json:"sandbox"`
}

type PlatformConfigView struct {
	Platform      string            `json:"platform"`
	Ready         bool              `json:"ready"`
	MissingFields []string          `json:"missing_fields"`
	EnvOverridden map[string]bool   `json:"env_overridden"`
	UpdatedAt     int64             `json:"updated_at"`
	OneBot        *OneBotConfigView `json:"onebot,omitempty"`
	QQBot         *QQBotConfigView  `json:"qqbot,omitempty"`
}

type PlatformConfigUpdateResult struct {
	Config          PlatformConfigView `json:"config"`
	RestartRequired bool               `json:"restart_required"`
}

type AgentPlatform struct {
	Agent          string `json:"agent"`
	Platform       string `json:"platform"`
	ActivePlatform string `json:"active_platform"`
	UpdatedAt      int64  `json:"updated_at"`
}

type AgentPlatformList struct {
	Items              []AgentPlatform `json:"items"`
	SupportedPlatforms []string        `json:"supported_platforms"`
	PlatformReadiness  map[string]bool `json:"platform_readiness"`
}

type AgentPlatformSetResult struct {
	Agent            string `json:"agent"`
	Platform         string `json:"platform"`
	ActivePlatform   string `json:"active_platform"`
	UpdatedAt        int64  `json:"updated_at"`
	ClearedSchedules int64  `json:"cleared_schedules"`
	RestartRequired  bool   `json:"restart_required"`
}
