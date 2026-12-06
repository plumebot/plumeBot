package admin

import (
	"context"
	"strings"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

// ListSessions 返回当前活跃会话的窗口概览，并从目录表补齐群名/昵称与备注。
func (s *Service) ListSessions(ctx context.Context) []entity.SessionOverview {
	keys := s.win.ListSessions()
	var (
		groupMetas map[string]entity.ChatGroupMeta
		privMetas  map[string]entity.ChatMemberMeta
	)
	if s.store != nil {
		var err error
		if groupMetas, err = s.store.ListChatGroupMetas(ctx); err != nil {
			logger.From(ctx).Warn("读取群目录元信息失败", logger.Err(err))
		}
		if privMetas, err = s.store.ListChatMemberMetas(ctx, ""); err != nil {
			logger.From(ctx).Warn("读取私聊成员元信息失败", logger.Err(err))
		}
	}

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
		if strings.HasPrefix(key, "private:") {
			uid := strings.TrimPrefix(key, "private:")
			if m, ok := privMetas[uid]; ok {
				ov.DisplayName = m.DisplayName
				ov.Remark = m.Remark
			}
			if ov.DisplayName == "" {
				ov.DisplayName = latestWindowSenderName(msgs, uid)
			}
		} else if gm, ok := groupMetas[key]; ok {
			ov.DisplayName = gm.Name
			ov.Remark = gm.Remark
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