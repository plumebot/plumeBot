package request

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

type AgentPlatform struct {
	Platform string `json:"platform"`
}
