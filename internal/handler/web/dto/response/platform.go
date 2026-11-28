package response

// OneBotConfigView 是 OneBot 连接配置出参视图（仅返回状态标识与脱敏掩码，绝不明文回显）。
type OneBotConfigView struct {
	SelfID            string `json:"self_id"`
	WsURL             string `json:"ws_url"`
	AccessTokenSet    bool   `json:"access_token_set"`
	AccessTokenMasked string `json:"access_token_masked"`
}

// QQBotConfigView 是 QQ 官方机器人连接配置出参视图（仅返回状态标识与脱敏掩码，绝不明文回显）。
type QQBotConfigView struct {
	AppID              string `json:"app_id"`
	ClientSecretSet    bool   `json:"client_secret_set"`
	ClientSecretMasked string `json:"client_secret_masked"`
	Sandbox            bool   `json:"sandbox"`
}

// PlatformConfigView 是单个 IM 平台的连接配置响应视图。
type PlatformConfigView struct {
	Platform      string            `json:"platform"`
	Ready         bool              `json:"ready"`
	MissingFields []string          `json:"missing_fields"`
	EnvOverridden map[string]bool   `json:"env_overridden"`
	UpdatedAt     int64             `json:"updated_at"`
	OneBot        *OneBotConfigView `json:"onebot,omitempty"`
	QQBot         *QQBotConfigView  `json:"qqbot,omitempty"`
}

// PlatformConfigUpdateResult 是更新平台连接配置后的响应体。
type PlatformConfigUpdateResult struct {
	Config          PlatformConfigView `json:"config"`
	RestartRequired bool               `json:"restart_required"`
}

// AgentPlatform 是单个 Agent 平台绑定关系的响应视图。
type AgentPlatform struct {
	Agent          string `json:"agent"`
	Platform       string `json:"platform"`
	ActivePlatform string `json:"active_platform"`
	UpdatedAt      int64  `json:"updated_at"`
}

// AgentPlatformList 是查询全部 Agent 平台绑定关系列表的响应体。
type AgentPlatformList struct {
	Items              []AgentPlatform `json:"items"`
	SupportedPlatforms []string        `json:"supported_platforms"`
	PlatformReadiness  map[string]bool `json:"platform_readiness"`
}

// AgentPlatformSetResult 是更新指定 Agent 平台绑定后的响应体。
type AgentPlatformSetResult struct {
	Agent            string `json:"agent"`
	Platform         string `json:"platform"`
	ActivePlatform   string `json:"active_platform"`
	UpdatedAt        int64  `json:"updated_at"`
	ClearedSchedules int64  `json:"cleared_schedules"`
	RestartRequired  bool   `json:"restart_required"`
}
