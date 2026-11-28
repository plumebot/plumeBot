package entity

const (
	PlatformOneBot = "onebot"
	PlatformQQBot  = "qqbot"
)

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
