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

// AgentPlatform 表示 Agent 与 IM 平台的绑定关系，ActivePlatform 记录上次成功启动的平台。
type AgentPlatform struct {
	Agent          string
	Platform       string
	ActivePlatform string
	UpdatedAt      int64
}

type AgentPlatformSwitch struct {
	Binding          AgentPlatform
	PrevPlatform     string
	HadRecord        bool
	Changed          bool
	ClearedSchedules int64
}

type OneBotPlatformConfig struct {
	SelfID      string
	WsURL       string
	AccessToken string
}

type QQBotPlatformConfig struct {
	AppID        string
	ClientSecret string
	Sandbox      bool
}

type PlatformConfig struct {
	Platform  string
	OneBot    OneBotPlatformConfig
	QQBot     QQBotPlatformConfig
	UpdatedAt int64
}

type OneBotConfigView struct {
	SelfID            string
	WsURL             string
	AccessTokenSet    bool
	AccessTokenMasked string
}

type QQBotConfigView struct {
	AppID              string
	ClientSecretSet    bool
	ClientSecretMasked string
	Sandbox            bool
}

// PlatformConfigView 表示平台配置的脱敏展示视图，包含环境变量覆盖和就绪态。
type PlatformConfigView struct {
	Platform      string
	Ready         bool
	MissingFields []string
	EnvOverridden map[string]bool
	UpdatedAt     int64
	OneBot        *OneBotConfigView
	QQBot         *QQBotConfigView
}

type PlatformConfigUpdate struct {
	Platform          string
	SelfID            string
	WsURL             string
	AccessToken       string
	ClearAccessToken  bool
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
}

type AgentPlatformSetResult struct {
	Binding          AgentPlatform
	ClearedSchedules int64
	RestartRequired  bool
}
