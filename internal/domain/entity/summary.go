package entity

// Summary 表示一段对话历史的压缩摘要，以 (ChatID, Seq) 唯一标识。
type Summary struct {
	ChatID    string
	Seq       int64
	Text      string
	Keywords  []string
	Decisions []string
	CreatedAt int64  // Unix 秒
	EventFrom *int64 // Unix 秒，nil 表示未知
	EventTo   *int64 // Unix 秒，nil 表示未知
	Fused     bool   // true 表示二级融合摘要，回灌热链时作为截断边界
}
