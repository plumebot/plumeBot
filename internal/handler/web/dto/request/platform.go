package request

// PlatformConfig 是更新指定平台连接配置（PUT /api/v1/platforms/configs/:platform）的请求体。
type PlatformConfig struct {
	SelfID            string `json:"self_id"`
	WsURL             string `json:"ws_url"`
	AccessToken       string `json:"access_token"`
	ClearAccessToken  bool   `json:"clear_access_token"`
	AppID             string `json:"app_id"`
	ClientSecret      string `json:"client_secret"`
	ClearClientSecret bool   `json:"clear_client_secret"`
	Sandbox           bool   `json:"sandbox"`
}

// AgentPlatform 是更新或绑定指定 Agent 目标平台（PUT /api/v1/agent-platforms/:agent）的请求体。
type AgentPlatform struct {
	Platform string `json:"platform"`
}
