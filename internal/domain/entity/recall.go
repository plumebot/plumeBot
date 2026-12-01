package entity

// RecallQuery 表示历史召回查询，From/To 为左闭右开的 Unix 秒区间。
type RecallQuery struct {
	Text            string
	From            *int64
	To              *int64
	Limit           int
	MaxMessages     int
	Candidates      int
	MinSimilarity   *float64
	IndexGeneration int // 0 表示由存储读取当前代
}

// RecallScope 表示服务端计算出的可检索会话范围。
type RecallScope struct {
	SessionKeys []string
}

const (
	RecallSourceMessage      = "message"
	RecallSourceSummary      = "summary"
	RecallSourceMessageChunk = "message_chunk"
	RecallSourceSummaryChunk = "summary_chunk"

	RecallIndexLegacy     = 1
	RecallIndexChunks     = 2
	RecallBucketSeconds   = 600
	RecallChunkGapSeconds = 120
)

// RecallSource 表示待构建召回索引的消息桶或归档摘要。
type RecallSource struct {
	Kind             string
	ID               int64 // SQLite rowid
	SessionKey       string
	Version          int64
	Message          *Message
	Summary          *Summary
	BucketStart      int64
	UnknownMessageID int64 // 非零时独立索引时间未确认的消息
}

type RecallChunkMessage struct {
	ID      int64
	Version int64
	Message Message
}

// RecallMessageSpan 按 Unicode rune 左闭右开区间定位文档中的单条消息。
type RecallMessageSpan struct {
	MessageID int64
	Version   int64
	FromRune  int
	ToRune    int
}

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

type RecallMessage struct {
	ID        int64
	Timestamp int64
	UserID    string
	Text      string
}

type RecallCandidate struct {
	Document RecallDocument
	Rank     int // 越小越相关
	Score    float64
	Messages []RecallMessage
}

type RecallCoverage struct {
	Indexing         bool
	UnknownTime      bool
	BoundaryExcluded bool
	HasReadyVectors  bool
	IndexGeneration  int
}

type RecallItem struct {
	Kind      string
	Messages  []RecallMessage
	Text      string
	EventFrom *int64
	EventTo   *int64
}

type RecallMode string

const (
	RecallModeNone    RecallMode = "none"
	RecallModeKeyword RecallMode = "keyword"
	RecallModeVector  RecallMode = "vector"
)

type RecallStatus string

const (
	RecallStatusHit         RecallStatus = "hit"
	RecallStatusEmpty       RecallStatus = "empty"
	RecallStatusSkipped     RecallStatus = "skipped"
	RecallStatusUnavailable RecallStatus = "unavailable"
)

// RecallDiagnostics 仅包含固定状态码与统计数，不携带消息正文或原始错误。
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

type RecallResult struct {
	Items       []RecallItem
	Partial     bool
	Reasons     []string
	Diagnostics RecallDiagnostics
}

type RecallVector struct {
	DocumentID     int64
	ContentVersion int64
	ModelKey       string
	Values         []float32
}
