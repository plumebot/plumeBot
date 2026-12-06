package entity

// AuthResult 表示管理员注册或登录后的令牌结果。
type AuthResult struct {
	Token     string
	TokenType string
	Username  string
	ExpiresAt int64 // Unix 秒
}

// SessionOverview 表示活跃会话的概览信息。
type SessionOverview struct {
	Key         string // 群号或 "private:"+用户ID
	DisplayName string
	Remark      string
	Count       int
	LastTS      int64 // Unix 秒，空窗口为 0
	LastRender  string
}

// SessionMessage 表示会话窗口内单条消息的展示视图。
type SessionMessage struct {
	MessageID string
	Sender    string
	SendAt    int64 // Unix 秒
	Self      bool
	Render    string
}

// SessionSummary 表示会话摘要热链的单条展示视图。
type SessionSummary struct {
	Text      string
	Keywords  []string
	Decisions []string
	CreatedAt int64 // Unix 秒
}
