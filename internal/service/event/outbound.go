package event

import (
	"context"
	"errors"
	"strings"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
)

const maxSpeakerPrefixRunes = 80

var errEmptyReply = errors.New("outbound: empty reply")

// ReplyDraft 保存 Agent 回复在出站中间件链中的加工状态。
type ReplyDraft struct {
	Trigger entity.Message
	Text    string
	Reply   entity.Reply
}

// OutboundHandler 定义出站回复处理函数签名。
type OutboundHandler func(ctx context.Context, draft *ReplyDraft) error

// OutboundMiddleware 定义出站回复中间件。
type OutboundMiddleware func(next OutboundHandler) OutboundHandler

func chainOutbound(mws []OutboundMiddleware, final OutboundHandler) OutboundHandler {
	h := final
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}

func stripSpeakerPrefixMiddleware(botID, botName string) OutboundMiddleware {
	return func(next OutboundHandler) OutboundHandler {
		return func(ctx context.Context, draft *ReplyDraft) error {
			draft.Text = stripSpeakerPrefix(draft.Text, botID, botName, draft.Trigger.UserID, draft.Trigger.SenderName)
			return next(ctx, draft)
		}
	}
}

func emptyReplyMiddleware(next OutboundHandler) OutboundHandler {
	return func(ctx context.Context, draft *ReplyDraft) error {
		if strings.TrimSpace(draft.Text) == "" {
			return errEmptyReply
		}
		return next(ctx, draft)
	}
}

func buildAgentReplyMiddleware(next OutboundHandler) OutboundHandler {
	return func(ctx context.Context, draft *ReplyDraft) error {
		if len(draft.Reply.Segments) == 0 {
			draft.Reply = agentReply(draft.Trigger, draft.Text)
		}
		return next(ctx, draft)
	}
}

func sendOutbound(ctx context.Context, draft *ReplyDraft) error {
	sender, ok := domain.SenderFrom(ctx)
	if !ok {
		return errors.New("缺少回复发送能力（Sender 未注入）")
	}
	return sender.Send(ctx, draft.Reply)
}

func agentReply(msg entity.Message, reply string) entity.Reply {
	// 群聊仅 @ 触发者而不引用原消息，避免客户端预览重复显示 bot 账号
	if msg.MessageType == "group" {
		return entity.Reply{
			At:       "sender",
			Segments: []entity.Segment{{Kind: entity.SegmentKindText, Text: reply}},
		}
	}
	return entity.Reply{
		Segments: []entity.Segment{{Kind: entity.SegmentKindText, Text: reply}},
	}
}

func stripSpeakerPrefix(s string, known ...string) string {
	for {
		trimmed := strings.TrimLeft(s, " \t")
		n := matchSpeakerPrefixLen(trimmed, known)
		if n == 0 {
			break
		}
		s = trimmed[n:]
	}
	return s
}

func matchSpeakerPrefixLen(s string, known []string) int {
	if len(s) < 3 || s[0] != '[' {
		return 0
	}
	line := firstLinePrefix(s, maxSpeakerPrefixRunes)

	// 复合前缀 "[uid(name)]:"，仅当 uid 为 QQ 号或已知身份时匹配
	if relOpen := strings.IndexByte(line[1:], '('); relOpen >= 0 {
		openParen := 1 + relOpen
		uid := line[1:openParen]
		if !strings.ContainsRune(uid, ']') && isSpeakerIdentifier(uid, known) {
			searchRegion := line[openParen+1:]
			if len(s) > len(line) && s[len(line)] == ':' {
				searchRegion = s[openParen+1 : len(line)+1]
			}
			if relClose := strings.Index(searchRegion, ")]:"); relClose >= 0 {
				colonIdx := openParen + 1 + relClose + 2
				return skipInlineSpaces(s, colonIdx+1)
			}
		}
	}

	// 单层前缀 "[speaker]:"，不匹配嵌套方括号
	for i := 1; i < len(line); i++ {
		if line[i] == '[' {
			return 0
		}
		if line[i] == ']' {
			if i+1 < len(s) && s[i+1] == ':' && isSpeakerIdentifier(line[1:i], known) {
				return skipInlineSpaces(s, i+2)
			}
			return 0
		}
	}
	return 0
}

func isSpeakerIdentifier(raw string, known []string) bool {
	id := normalizeSpeakerToken(raw)
	if id == "" {
		return false
	}
	if isLikelyQQ(id) {
		return true
	}
	for _, k := range known {
		if nk := normalizeSpeakerToken(k); nk != "" && strings.EqualFold(id, nk) {
			return true
		}
	}
	return false
}

func normalizeSpeakerToken(s string) string {
	return strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(s))
}

func isLikelyQQ(s string) bool {
	if len(s) < 5 || len(s) > 12 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func firstLinePrefix(s string, maxRunes int) string {
	if idx := strings.IndexAny(s, "\r\n"); idx >= 0 {
		s = s[:idx]
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}

func skipInlineSpaces(s string, start int) int {
	for start < len(s) && (s[start] == ' ' || s[start] == '\t') {
		start++
	}
	return start
}
