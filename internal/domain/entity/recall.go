package entity

// RecallQuery 是历史召回的归一化查询。From/To 为 Unix 秒，范围左闭右开。
type RecallQuery struct {
	Text            string
	From            *int64
	To              *int64
	Limit           int
	MaxMessages     int
	Candidates      int
	MinSimilarity   *float64
	IndexGeneration int // 服务端锁定的索引代；0 由存储读取当前代
}

// RecallScope 是服务端按当前会话和权限算出的可检索会话集合，不接收模型直接提供的范围。
type RecallScope struct {
	SessionKeys []string
}

const (
	RecallSourceMessage      = "message" // 旧索引：单条原始消息
	RecallSourceSummary      = "summary" // 旧索引：归档摘要
	RecallSourceMessageChunk = "message_chunk"
	RecallSourceSummaryChunk = "summary_chunk"

	RecallIndexLegacy     = 1
	RecallIndexChunks     = 2
	RecallBucketSeconds   = 600 // 与 SQLite 005 迁移的桶边界一致
	RecallChunkGapSeconds = 120 // 与 SQLite 005 迁移的跨桶重建范围一致
)

// RecallSource 是待构建索引的消息桶或归档摘要；旧索引中的 Message 用于兼容。
type RecallSource struct {
	Kind             string
	ID               int64 // SQLite rowid；不用可能重复/空的 OneBot message_id
	SessionKey       string
	Version          int64
	Message          *Message
	Summary          *Summary
	BucketStart      int64
	UnknownMessageID int64 // 非零时独立索引时间未确认的一条消息
}

// RecallChunkMessage 是消息桶构建时读取的一条原始消息及其版本。
type RecallChunkMessage struct {
	ID      int64
	Version int64
	Message Message
}

// RecallMessageSpan 定位文档 Text 中一条消息的正文，按 Unicode rune、左闭右开计数。
type RecallMessageSpan struct {
	MessageID int64
	Version   int64
	FromRune  int
	ToRune    int
}

// RecallDocument 是可独立做词法/向量检索的有界内容片段。
type RecallDocument struct {
	ID           int64
	Kind         string
	SourceID     int64
	SegmentNo    int
	SessionKey   string
	Version      int64
	Text         string
	ContentHash  string
	FromRune     int
	ToRune       int
	EventFrom    *int64
	EventTo      *int64
	MessageSpans []RecallMessageSpan
}

// RecallMessage 是召回结果中可供模型引用的消息视图。
type RecallMessage struct {
	ID        int64
	Timestamp int64
	UserID    string
	Text      string
}

// RecallCandidate 是单个词法/向量分支返回的候选；Rank 越小越相关。
type RecallCandidate struct {
	Document RecallDocument
	Rank     int
	Score    float64
	Messages []RecallMessage // 原文候选的邻接上下文；摘要候选为空
}

// RecallCoverage 描述索引或精确时间范围尚未覆盖的部分。
type RecallCoverage struct {
	Indexing         bool
	UnknownTime      bool
	BoundaryExcluded bool
	HasReadyVectors  bool
	IndexGeneration  int
}

// RecallItem 是可展示的历史证据；Kind 区分原始对话与摘要。
type RecallItem struct {
	Kind      string
	Messages  []RecallMessage
	Text      string
	EventFrom *int64
	EventTo   *int64
}

// RecallMode 表示本次选定的检索分支；未选定或校验失败时为 none。
type RecallMode string

const (
	RecallModeNone    RecallMode = "none"
	RecallModeKeyword RecallMode = "keyword"
	RecallModeVector  RecallMode = "vector"
)

// RecallStatus 表示召回业务结果，不等同于工具调用的执行状态。
type RecallStatus string

const (
	RecallStatusHit         RecallStatus = "hit"
	RecallStatusEmpty       RecallStatus = "empty"
	RecallStatusSkipped     RecallStatus = "skipped"
	RecallStatusUnavailable RecallStatus = "unavailable"
)

// RecallDiagnostics 仅供诊断：固定代码与候选数不包含正文、标识或原始错误。
type RecallDiagnostics struct {
	Mode              RecallMode
	Status            RecallStatus
	Reason            string
	FallbackReason    string
	Issues            []string
	KeywordCandidates int
	VectorCandidates  int
	IndexGeneration   int
}

// RecallResult 是工具可展示的召回结果。
type RecallResult struct {
	Items       []RecallItem
	Partial     bool
	Reasons     []string
	Diagnostics RecallDiagnostics
}

// RecallVector 是一个文档在特定模型空间中的向量。
type RecallVector struct {
	DocumentID     int64
	ContentVersion int64
	ModelKey       string
	Values         []float32
}
