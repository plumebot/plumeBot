package entity

// BotState 表示 bot 在某个会话的运行态 JSON。
type BotState struct {
	GroupID string // 群号或 "private:"+用户ID
	State   string
}
