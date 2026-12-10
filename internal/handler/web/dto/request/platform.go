package request

type PlatformConfig struct {
	Name              string `json:"name"`
	DisplayName       string `json:"display_name"`
	Platform          string `json:"platform"`
	SelfID            string `json:"self_id"`
	WsURL             string `json:"ws_url"`
	AccessToken       string `json:"access_token"`
	ClearAccessToken  bool   `json:"clear_access_token"`
	WebUIURL          string `json:"webui_url"`
	WebUIToken        string `json:"webui_token"`
	ClearWebUIToken   bool   `json:"clear_webui_token"`
	AppID             string `json:"app_id"`
	ClientSecret      string `json:"client_secret"`
	ClearClientSecret bool   `json:"clear_client_secret"`
	Sandbox           bool   `json:"sandbox"`
}

type AgentPlatform struct {
	Platform       string `json:"platform"`
	PlatformConfig string `json:"platform_config"`
}

type QRConnectStart struct {
	Mode        string `json:"mode"`
	Name        string `json:"name"`
	DisplayName string `json:"display_name"`
	Platform    string `json:"platform"`
	Sandbox     bool   `json:"sandbox"`
	WebUIURL    string `json:"webui_url"`
	WebUIToken  string `json:"webui_token"`
}
