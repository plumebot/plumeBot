package event

import (
	"context"
	"errors"
	"strings"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
)

const maxSpeakerPrefixRunes = 80

// errEmptyReply 是出站空回复守卫的内部短路哨兵，由 respond 识别为 OutcomeEmptyReply。
var errEmptyReply = errors.New("outbound: empty reply")

// ReplyDraft 承载 Agent 生成回复的出站加工上下文。
// 中间件链按序对 Text 清洗并构造 Reply，最终由末端发送处理器投递。
type ReplyDraft struct {
	Trigger entity.Message // 触发本次回复的入站消息（只读参考）
	Text    string         // 待加工的模型回复文本（中间件原地清洗）
	Reply   entity.Reply   // 组装后的结构化发送载荷
}

// OutboundHandler 是出站管线的处理函数签名。
type OutboundHandler func(ctx context.Context, draft *ReplyDraft) error

// OutboundMiddleware 是出站管线的闭包中间件（与入站 Middleware 同构）。
type OutboundMiddleware func(next OutboundHandler) OutboundHandler

// chainOutbound 按给定顺序组合出站中间件：第一个中间件最先执行。
func chainOutbound(mws []OutboundMiddleware, final OutboundHandler) OutboundHandler {
	h := final
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}

// stripSpeakerPrefixMiddleware 剥除模型模仿上下文可能带出的 "[...]:" 复读前缀。
func stripSpeakerPrefixMiddleware(botID, botName string) OutboundMiddleware {
	return func(next OutboundHandler) OutboundHandler {
		return func(ctx context.Context, draft *ReplyDraft) error {
			draft.Text = stripSpeakerPrefix(draft.Text, botID, botName, draft.Trigger.UserID, draft.Trigger.SenderName)
			return next(ctx, draft)
		}
	}
}

// emptyReplyMiddleware 在发送前拦截纯空白回复，短路返回 errEmptyReply。
func emptyReplyMiddleware(next OutboundHandler) OutboundHandler {
	return func(ctx context.Context, draft *ReplyDraft) error {
		if strings.TrimSpace(draft.Text) == "" {
			return errEmptyReply
		}
		return next(ctx, draft)
	}
}

// buildAgentReplyMiddleware 将清洗后的 Text 组装为待发送的结构化 entity.Reply。
func buildAgentReplyMiddleware(next OutboundHandler) OutboundHandler {
	return func(ctx context.Context, draft *ReplyDraft) error {
		if len(draft.Reply.Segments) == 0 {
			draft.Reply = agentReply(draft.Trigger, draft.Text)
		}
		return next(ctx, draft)
	}
}

// sendOutbound 是出站管线末端处理器：取 ctx 内 Sender 发送构造完成的 Reply。
func sendOutbound(ctx context.Context, draft *ReplyDraft) error {
	sender, ok := domain.SenderFrom(ctx)
	if !ok {
		return errors.New("缺少回复发送能力（Sender 未注入）")
	}
	return sender.Send(ctx, draft.Reply)
}

// agentReply 构造 Agent 文本回复载荷（B-003 entity.Reply）。
// 群聊统一 @ 触发者（mention 与 auto 一致，P6 联调修复「auto 回复对象不明确」）但**不引用
// 触发消息**——`[CQ:reply]` 引用预览会带出触发消息原文（含剥除前的 @bot），QQ 客户端把 @自己
// 渲染为 bot 的 QQ 号，出现「人名后跟两个 bot 的 QQ」；私聊对方唯一，纯文本不 @ 不引用。
func agentReply(msg entity.Message, reply string) entity.Reply {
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

// stripSpeakerPrefix 循环剥除字符串开头连续出现的说话人前缀（如 "[10001(小明)]: "）。
// 仅识别 QQ 号（5~12 位数字）或已知身份（botID/botName/触发者），避免误伤 "[方案一]: ..." 等普通列表文本；
// 未命中前缀时保留原始前导空白，避免破坏普通缩进文本。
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

// matchSpeakerPrefixLen 在首行且不超过 maxSpeakerPrefixRunes 的范围内匹配 "[...]:" 说话人前缀，
// 命中时连同冒号后紧跟的水平空白一并返回字节长度，否则返回 0。
func matchSpeakerPrefixLen(s string, known []string) int {
	if len(s) < 3 || s[0] != '[' {
		return 0
	}
	line := firstLinePrefix(s, maxSpeakerPrefixRunes)

	// 形态 1：复合头 "[uid(name)]:"——仅当 uid 为 QQ 号或已知身份时，才匹配后续 ")]:"
	//（支持 name 内部含方括号、未闭合 "(" 或 ")]" 颜文字）。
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

	// 形态 2：简单头 "[speaker]:"——仅匹配无嵌套单层方括号，且 speaker 必须为 QQ 号或已知身份。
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
