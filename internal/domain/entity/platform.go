package entity

import "strings"

const (
	PlatformOneBot = "onebot"
	PlatformQQBot  = "qqbot"
)

// SupportedPlatforms 返回当前支持的 IM 平台标识列表（按固定展示顺序）。
func SupportedPlatforms() []string {
	return []string{PlatformOneBot, PlatformQQBot}
}

// IsSupportedPlatform 检查平台标识是否为受支持的枚举值（忽略首尾空白）。
func IsSupportedPlatform(platform string) bool {
	switch strings.TrimSpace(platform) {
	case PlatformOneBot, PlatformQQBot:
		return true
	default:
		return false
	}
}

// AgentPlatform 表示一个 Agent 与 IM 平台的 1:1 绑定关系。
// ActivePlatform 记录最近一次成功启动生效的平台标识（空表示尚未完成首次启动确认），
// 用于在重启后兜底清理运行期切换平台与进程退出之间新增的跨平台残留定时计划。
type AgentPlatform struct {
	Agent          string
	Platform       string
	ActivePlatform string
	UpdatedAt      int64
}

// AgentPlatformSwitch 描述一次单事务平台绑定切换的结果。
type AgentPlatformSwitch struct {
	Binding          AgentPlatform
	PrevPlatform     string
	HadRecord        bool
	Changed          bool
	ClearedSchedules int64
}

// OneBotPlatformConfig 表示持久化在 platform_configs 中的 OneBot 连接参数（纯结构，无 json tag）。
type OneBotPlatformConfig struct {
	SelfID      string
	WsURL       string
	AccessToken string
}

// QQBotPlatformConfig 表示持久化在 platform_configs 中的 QQ 官方机器人连接参数（纯结构，无 json tag）。
type QQBotPlatformConfig struct {
	AppID        string
	ClientSecret string
	Sandbox      bool
}

// PlatformConfig 表示 platform_configs 表的单条平台连接配置实体。
type PlatformConfig struct {
	Platform  string
	OneBot    OneBotPlatformConfig
	QQBot     QQBotPlatformConfig
	UpdatedAt int64
}

// OneBotConfigView 是管理端展示用的 OneBot 连接配置视图（凭证已脱敏，不含明文 AccessToken）。
type OneBotConfigView struct {
	SelfID            string
	WsURL             string
	AccessTokenSet    bool
	AccessTokenMasked string
}

// QQBotConfigView 是管理端展示用的 QQ 官方机器人连接配置视图（凭证已脱敏，不含明文 ClientSecret）。
type QQBotConfigView struct {
	AppID              string
	ClientSecretSet    bool
	ClientSecretMasked string
	Sandbox            bool
}

// PlatformConfigView 是管理端平台连接配置的聚合视图（叠加环境变量覆盖态与就绪检查结果）。
type PlatformConfigView struct {
	Platform      string
	Ready         bool
	MissingFields []string
	EnvOverridden map[string]bool
	UpdatedAt     int64
	OneBot        *OneBotConfigView
	QQBot         *QQBotConfigView
}

// PlatformConfigUpdate 是管理端更新指定平台连接配置的入参载体。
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

// PlatformConfigUpdateResult 是更新平台连接配置后的返回结果。
type PlatformConfigUpdateResult struct {
	Config          PlatformConfigView
	RestartRequired bool
}

// AgentPlatformList 是管理端查询全部 Agent 平台绑定关系时的汇总视图。
type AgentPlatformList struct {
	Items              []AgentPlatform
	SupportedPlatforms []string
	PlatformReadiness  map[string]bool
}

// AgentPlatformSetResult 是管理端切换 Agent 平台绑定后的返回结果。
type AgentPlatformSetResult struct {
	Binding          AgentPlatform
	ClearedSchedules int64
	RestartRequired  bool
}
