package entity

// PluginSchedule 表示插件声明的一次性定时计划。
type PluginSchedule struct {
	Plugin    string
	ID        string
	FireAt    int64 // Unix 秒
	GroupID   string
	UserID    string
	CreatedAt int64 // Unix 秒
}
