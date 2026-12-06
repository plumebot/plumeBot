package entity

// ChatGroupMeta 表示群聊的展示名称、管理员备注与最近活跃元信息。
type ChatGroupMeta struct {
	GroupID      string
	Name         string
	Remark       string
	LastActiveAt int64
	UpdatedAt    int64
}

// ChatMemberMeta 表示群内或私聊成员的展示昵称、管理员备注与最近活跃元信息。
type ChatMemberMeta struct {
	GroupID      string
	UserID       string
	DisplayName  string
	Remark       string
	LastActiveAt int64
	UpdatedAt    int64
}

// GroupSummary 表示管理台群目录的聚合摘要条目。
type GroupSummary struct {
	GroupID          string
	Name             string
	Remark           string
	Configured       bool
	Mode             string
	EnergyMax        int
	GroupMgmtEnabled int
	HasProfile       bool
	ProfilePreview   string
	TopicsPreview    []string
	JargonTotal      int
	JargonPending    int
	FactMemberCount  int
	FactCount        int
	HasBotState      bool
	LastActiveAt     int64
}

// PrivateSessionState 表示存在运行态记录的私聊会话摘要。
type PrivateSessionState struct {
	SessionKey   string
	UserID       string
	DisplayName  string
	Remark       string
	LastActiveAt int64
}

// GroupSummaryList 表示群目录聚合列表及私聊统计摘要。
type GroupSummaryList struct {
	Items                  []GroupSummary
	Total                  int
	PrivateFactMemberCount int
	PrivateFactCount       int
	PrivateStateSessions   []PrivateSessionState
}

// FactMemberSummary 表示某群或私聊下有事实记录的成员摘要。
type FactMemberSummary struct {
	GroupID      string
	UserID       string
	DisplayName  string
	Remark       string
	FactCount    int
	FactPreview  string
	LastActiveAt int64
}
