package entity

// Summary 表示一段对话历史的压缩摘要（P3-003 窗口压缩产出）。
// ChatID 为会话键（群聊=GroupID，私聊="private:"+UserID），与窗口一致。
// Seq 为会话内递增序号，既是排序依据，也是归档落库的幂等键（(chat_id, seq) 唯一）。
type Summary struct {
	ChatID    string   // 会话键
	Seq       int64    // 会话内递增序号
	Text      string   // 摘要文本
	Keywords  []string // 关键词标签（索引/召回用）
	Decisions []string // 关键决定/共识
	CreatedAt int64    // 生成时间（Unix 秒）
	EventFrom *int64   // 覆盖对话的最早事件时间；nil = 旧摘要或无法确定
	EventTo   *int64   // 覆盖对话的最晚事件时间；nil = 旧摘要或无法确定
	Fused     bool     // 是否为二级融合产出的综合摘要（全部→1；回灌热链时作为截断屏障，避免已被融合的前序一级摘要重复回灌）
}
