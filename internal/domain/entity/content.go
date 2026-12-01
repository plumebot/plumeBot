package entity

// Role 表示对话消息的发送者角色。
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

// PartType 表示消息内容片段的类型。
type PartType string

const (
	PartTypeText  PartType = "text"
	PartTypeImage PartType = "image"
	PartTypeAudio PartType = "audio"
	PartTypeVideo PartType = "video"
	PartTypeFile  PartType = "file"
	PartTypeAt    PartType = "at"
)

// ContentPart 表示消息的多模态内容片段，json tag 用于 messages.parts 列持久化。
type ContentPart struct {
	Type        PartType `json:"type"`
	Text        string   `json:"text,omitempty"`
	URL         string   `json:"url,omitempty"`
	Base64      string   `json:"base64,omitempty"` // 瞬时传递，不落库
	MIMEType    string   `json:"mime_type,omitempty"`
	Description string   `json:"description,omitempty"`
	// FileHash 为图片内容 MD5 寻址键，保留空值以稳定持久化结构。
	FileHash string `json:"file_hash"`
}

// ChatMessage 表示传给 LLM 的单条会话消息。
type ChatMessage struct {
	Role  Role
	Parts []ContentPart
}
