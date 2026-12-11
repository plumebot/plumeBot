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
	PrivateSessions        []PrivateSessionSummary
}

const (
	DirectoryTargetGroup   = "group"
	DirectoryTargetPrivate = "private"
	DirectoryTargetMember  = "member"
)

// DirectorySyncRequest 表示管理员手动触发的名称同步请求。
type DirectorySyncRequest struct {
	TargetType string // group | private | member
	GroupID    string
	UserID     string
}

// DirectorySyncResult 表示手动同步平台名称后的最新目录元数据。
type DirectorySyncResult struct {
	TargetType string
	GroupID    string
	UserID     string
	Name       string
	Remark     string
	UpdatedAt  int64
}

// PrivateSessionSummary 表示已知私聊会话的目录摘要（聚合目录表、运行态、成员事实、归档摘要与活跃窗口）。
type PrivateSessionSummary struct {
	SessionKey   string
	UserID       string
	DisplayName  string
	Remark       string
	HasBotState  bool
	LastActiveAt int64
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
