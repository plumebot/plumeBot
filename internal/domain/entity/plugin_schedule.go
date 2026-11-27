package entity

// PluginSchedule 是插件声明并由宿主持久化的一次性定时计划（协议 v2，架构 §8.6）。
type PluginSchedule struct {
	Plugin    string // 插件名（plugin.json 的 name）
	ID        string // 插件内唯一计划 ID（ScheduleOp.ID）
	FireAt    int64  // 到期触发时间（Unix 秒）
	GroupID   string // 绑定的目标群 ID（私聊为空）
	UserID    string // 创建计划时的触发者 QQ 号
	CreatedAt int64  // 创建/覆盖时间（Unix 秒）
}
