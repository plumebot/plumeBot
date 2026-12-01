package entity

// EventType 枚举平台事件大类。
type EventType string

const (
	EventMessage EventType = "message"
	EventNotice  EventType = "notice"
	EventRequest EventType = "request"
	EventMeta    EventType = "meta"
)

// Event 表示平台通用事件。
type Event struct {
	Type      EventType
	SubType   string
	GroupID   string
	UserID    string
	Timestamp int64 // Unix 秒
	RawJSON   string
}
