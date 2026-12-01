package admin

import (
	"context"
	"strings"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

// ListSessions 返回当前活跃会话的窗口概览。
func (s *Service) ListSessions(ctx context.Context) []entity.SessionOverview {
	keys := s.win.ListSessions()
	out := make([]entity.SessionOverview, 0, len(keys))
	for _, key := range keys {
		msgs, err := s.win.GetWindow(ctx, key)
		if err != nil {
			logger.From(ctx).Warn("会话概览读取失败", logger.S("session", key), logger.Err(err))
			continue
		}
		ov := entity.SessionOverview{Key: key, Count: len(msgs)}
		if n := len(msgs); n > 0 {
			ov.LastTS = msgs[n-1].Timestamp
			ov.LastRender = msgs[n-1].ForLLM()
		}
		out = append(out, ov)
	}
	return out
}

// GetSessionWindow 返回指定会话窗口内的消息列表。
func (s *Service) GetSessionWindow(ctx context.Context, sessionKey string) []entity.SessionMessage {
	msgs, err := s.win.GetWindow(ctx, sessionKey)
	if err != nil {
		logger.From(ctx).Warn("会话窗口读取失败", logger.S("session", sessionKey), logger.Err(err))
		return []entity.SessionMessage{}
	}
	out := make([]entity.SessionMessage, 0, len(msgs))
	for _, m := range msgs {
		sender := m.SenderName
		if sender == "" {
			sender = m.UserID
		}
		out = append(out, entity.SessionMessage{
			MessageID: m.MessageID,
			Sender:    sender,
			SendAt:    m.Timestamp,
			Self:      isBotReply(m.MessageID),
			Render:    m.ForLLM(),
		})
	}
	return out
}

// GetSessionSummaries 返回指定会话的摘要列表。
func (s *Service) GetSessionSummaries(ctx context.Context, sessionKey string) []entity.SessionSummary {
	sums := s.sum.GetSummaries(ctx, sessionKey)
	out := make([]entity.SessionSummary, 0, len(sums))
	for _, sum := range sums {
		out = append(out, entity.SessionSummary{
			Text:      sum.Text,
			Keywords:  sum.Keywords,
			Decisions: sum.Decisions,
			CreatedAt: sum.CreatedAt,
		})
	}
	return out
}

func isBotReply(messageID string) bool {
	return strings.HasPrefix(messageID, "self:")
}