package onebot

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	zero "github.com/wdvxdr1123/ZeroBot"
	"github.com/wdvxdr1123/ZeroBot/message"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

const maxAtSegments = 30

type botSender struct {
	ctx *zero.Ctx
}

func newSender(ctx *zero.Ctx) domain.Sender {
	return &botSender{ctx: ctx}
}

// Send 将结构化回复转换为 OneBot 消息链并发送到事件来源。
func (s *botSender) Send(_ context.Context, r entity.Reply) error {
	if len(r.Segments) == 0 {
		return errors.New("回复载荷缺少内容段（Segments 为空）")
	}
	chain := replyToChain(r, s.ctx.Event)
	if len(chain) == 0 {
		return errors.New("回复载荷缺少可发送内容段")
	}
	s.ctx.SendChain(chain...)
	logger.Debug("回复已发送",
		logger.S("group_id", strconv.FormatInt(s.ctx.Event.GroupID, 10)),
		logger.S("user_id", strconv.FormatInt(s.ctx.Event.UserID, 10)),
		logger.I("segments", len(r.Segments)))
	return nil
}

func replyToChain(r entity.Reply, ev *zero.Event) message.Message {
	chain := make(message.Message, 0, len(r.Segments)+2)
	if r.Quote && ev != nil && hasMessageID(ev.MessageID) {
		chain = append(chain, message.ReplyWithMessage(ev.MessageID)...)
	}
	seenAt := make(map[int64]struct{})
	switch r.At {
	case "":
	case "sender":
		// UserID 为 0 时 message.At(0) 会退化为 @全体，跳过。
		if ev != nil && ev.UserID > 0 {
			chain = append(chain, message.At(ev.UserID))
			seenAt[ev.UserID] = struct{}{}
		}
	default:
		if id, err := strconv.ParseInt(r.At, 10, 64); err == nil && id > 0 {
			chain = append(chain, message.At(id))
			seenAt[id] = struct{}{}
		}
	}

	isPrivate := ev != nil && ev.MessageType == "private" && ev.GroupID == 0
	atSegCount := 0
	droppedAt := 0

	for _, seg := range r.Segments {
		switch seg.Kind {
		case entity.SegmentKindText:
			chain = append(chain, message.Text(seg.Text))
		case entity.SegmentKindImage:
			chain = append(chain, message.Image(imageFile(seg.Image)))
		case entity.SegmentKindFace:
			chain = append(chain, message.Face(seg.Face))
		case entity.SegmentKindMarkdown:
			if seg.Markdown != nil && seg.Markdown.Keyboard != nil {
				logger.Debug("OneBot 不支持 Markdown 交互按钮，已忽略")
			}
			text := markdownFallbackText(seg.Markdown)
			if text == "" {
				logger.Warn("OneBot 跳过无降级文案的 Markdown 段")
				continue
			}
			chain = append(chain, message.Text(text))
		case entity.SegmentKindAt:
			target := strings.TrimSpace(seg.Target)
			if strings.EqualFold(target, "all") {
				logger.Warn("忽略非法的 at 全体目标")
				continue
			}
			id, err := strconv.ParseInt(target, 10, 64)
			if err != nil || id <= 0 {
				logger.Warn("忽略非法 at 段目标", logger.S("target", seg.Target))
				continue
			}
			if _, dup := seenAt[id]; dup {
				continue
			}
			if atSegCount >= maxAtSegments {
				droppedAt++
				continue
			}
			seenAt[id] = struct{}{}
			atSegCount++
			if isPrivate {
				chain = append(chain, message.Text("@"+strconv.FormatInt(id, 10)))
			} else {
				chain = append(chain, message.At(id))
			}
		}
	}
	if droppedAt > 0 {
		logger.Warn("回复 at 段超出上限，已截断",
			logger.I("limit", maxAtSegments),
			logger.I("dropped", droppedAt))
	}
	return chain
}

func markdownFallbackText(md *entity.MarkdownPayload) string {
	if md == nil {
		return ""
	}
	if strings.TrimSpace(md.FallbackText) != "" {
		return md.FallbackText
	}
	if strings.TrimSpace(md.Content) != "" {
		return md.Content
	}
	return ""
}

func imageFile(ref *entity.ImageRef) string {
	if ref == nil {
		return ""
	}
	switch ref.Source {
	case entity.ImageSourcePath:
		return "file:///" + filepath.ToSlash(ref.Value)
	case entity.ImageSourceURL:
		return ref.Value
	case entity.ImageSourceBase64:
		return "base64://" + ref.Value
	default:
		return ""
	}
}

func hasMessageID(v any) bool {
	switch id := v.(type) {
	case nil:
		return false
	case int:
		return id != 0
	case int64:
		return id != 0
	case string:
		return id != "" && id != "0"
	default:
		return true
	}
}
