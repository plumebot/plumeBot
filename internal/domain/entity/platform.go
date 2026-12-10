package entity

import "strings"

const (
	PlatformOneBot = "onebot"
	PlatformQQBot  = "qqbot"
)

func SupportedPlatforms() []string {
	return []string{PlatformOneBot, PlatformQQBot}
}

func IsSupportedPlatform(platform string) bool {
	switch strings.TrimSpace(platform) {
	case PlatformOneBot, PlatformQQBot:
		return true
	default:
		return false
	}
}

// AgentPlatform 表示 Agent 与 IM 平台及具名连接配置的绑定关系。
type AgentPlatform struct {
	Agent                string
	Platform             string
	ActivePlatform       string
	PlatformConfig       string
	ActivePlatformConfig string
	UpdatedAt            int64
}

type AgentPlatformSwitch struct {
	Binding            AgentPlatform
	PrevPlatform       string
	PrevPlatformConfig string
	HadRecord          bool
	Changed            bool
	ClearedSchedules   int64
}

type OneBotPlatformConfig struct {
	SelfID      string
	WsURL       string
	AccessToken string
	WebUIURL    string
	WebUIToken  string
}

type QQBotPlatformConfig struct {
	AppID        string
	ClientSecret string
	Sandbox      bool
}

type PlatformConfig struct {
	Name        string
	DisplayName string
	Platform    string
	OneBot      OneBotPlatformConfig
	QQBot       QQBotPlatformConfig
	CreatedAt   int64
	UpdatedAt   int64
}

type OneBotConfigView struct {
	SelfID            string
	WsURL             string
	AccessTokenSet    bool
	AccessTokenMasked string
	WebUIURL          string
	WebUITokenSet     bool
	WebUITokenMasked  string
}

type QQBotConfigView struct {
	AppID              string
	ClientSecretSet    bool
	ClientSecretMasked string
	Sandbox            bool
}

// PlatformConfigView 表示平台配置的脱敏展示视图，包含环境变量覆盖、运行态和引用关系。
type PlatformConfigView struct {
	Name          string
	DisplayName   string
	Platform      string
	Ready         bool
	IsRunning     bool
	BoundAgents   []string
	MissingFields []string
	EnvOverridden map[string]bool
	CreatedAt     int64
	UpdatedAt     int64
	OneBot        *OneBotConfigView
	QQBot         *QQBotConfigView
}

type PlatformConfigList struct {
	Items              []PlatformConfigView
	RuntimeConfig      string
	RuntimePlatform    string
	SupportedPlatforms []string
}

type PlatformConfigUpdate struct {
	Name              string
	DisplayName       string
	Platform          string
	SelfID            string
	WsURL             string
	AccessToken       string
	ClearAccessToken  bool
	WebUIURL          string
	WebUIToken        string
	ClearWebUIToken   bool
	AppID             string
	ClientSecret      string
	ClearClientSecret bool
	Sandbox           bool
}

type PlatformConfigUpdateResult struct {
	Config          PlatformConfigView
	RestartRequired bool
}

type AgentPlatformList struct {
	Items              []AgentPlatform
	SupportedPlatforms []string
	PlatformReadiness  map[string]bool
	ConfigReadiness    map[string]bool
}

type AgentPlatformSetResult struct {
	Binding          AgentPlatform
	ClearedSchedules int64
	RestartRequired  bool
}
