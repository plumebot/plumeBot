package entity

import "time"

// LogLevel 枚举日志等级，与 zap JSON 的 level 字段一致。
type LogLevel string

const (
	LogLevelDebug LogLevel = "debug"
	LogLevelInfo  LogLevel = "info"
	LogLevelWarn  LogLevel = "warn"
	LogLevelError LogLevel = "error"
	LogLevelFatal LogLevel = "fatal"
)

// LogQuery 表示日志查询条件，零值字段不过滤。
type LogQuery struct {
	Levels  []LogLevel
	TraceID string
	Begin   *time.Time
	End     *time.Time
	Limit   int
	Offset  int
}

// LogEntry 表示单条已解析的结构化日志。
type LogEntry struct {
	TS      time.Time
	Level   string
	Message string
	TraceID string
	Fields  map[string]any
}

// LogPage 表示单页日志查询结果。
type LogPage struct {
	Items   []LogEntry
	HasMore bool
}
