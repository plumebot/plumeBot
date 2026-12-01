package entity

import "strings"

// Message 表示一条聊天消息，内容由多段 ContentPart 组成。
type Message struct {
	MessageID   string
	GroupID     string
	UserID      string
	SenderName  string
	Parts       []ContentPart
	Timestamp   int64  // Unix 秒
	MessageType string // group / private
	Mentioned   bool   // 私聊恒为 true，群聊被 @ 时为 true
}

// SessionKey 返回会话键，群聊为 GroupID，私聊为 "private:"+UserID。
func (m Message) SessionKey() string {
	if m.GroupID != "" {
		return m.GroupID
	}
	return "private:" + m.UserID
}

// PlainText 仅拼接消息中的 text 片段。
func (m Message) PlainText() string {
	var sb strings.Builder
	for _, p := range m.Parts {
		if p.Type == PartTypeText {
			sb.WriteString(p.Text)
		}
	}
	return sb.String()
}

// Render 返回带媒体占位符的展示文本。
func (m Message) Render() string {
	var sb strings.Builder
	for _, p := range m.Parts {
		switch p.Type {
		case PartTypeText, PartTypeAt:
			sb.WriteString(p.Text)
		case PartTypeImage:
			sb.WriteString("[图片]")
		case PartTypeAudio:
			sb.WriteString("[语音]")
		case PartTypeVideo:
			sb.WriteString("[视频]")
		case PartTypeFile:
			sb.WriteString("[文件]")
		}
	}
	return sb.String()
}

// ForLLM 返回供模型消费的文本视图，已描述图片会内联其描述。
func (m Message) ForLLM() string {
	var sb strings.Builder
	for _, p := range m.Parts {
		switch p.Type {
		case PartTypeText, PartTypeAt:
			sb.WriteString(p.Text)
		case PartTypeImage:
			if p.Description != "" {
				sb.WriteString("（图片：")
				sb.WriteString(p.Description)
				sb.WriteString("）")
			} else {
				sb.WriteString("[图片]")
			}
		case PartTypeAudio:
			sb.WriteString("[语音]")
		case PartTypeVideo:
			sb.WriteString("[视频]")
		case PartTypeFile:
			sb.WriteString("[文件]")
		}
	}
	return sb.String()
}
