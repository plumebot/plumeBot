package admin

import (
	"context"
	"sort"
	"strings"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

// ListGroupSummaries 返回群目录聚合摘要及私聊汇总，支持 scope 与关键词过滤。
func (s *Service) ListGroupSummaries(ctx context.Context, query, scope string) (*entity.GroupSummaryList, error) {
	scope = strings.TrimSpace(scope)
	if !isValidGroupScope(scope) {
		return nil, entity.ValidationErrorf("不支持的筛选 scope：%s", scope)
	}

	res, err := s.store.ListGroupSummaries(ctx)
	if err != nil {
		return nil, err
	}

	s.mergeActiveWindowGroups(ctx, res)

	q := strings.ToLower(strings.TrimSpace(query))
	filtered := make([]entity.GroupSummary, 0, len(res.Items))
	for _, it := range res.Items {
		if !matchGroupScope(it, scope) {
			continue
		}
		if q != "" && !matchGroupQuery(it, q) {
			continue
		}
		filtered = append(filtered, it)
	}

	sort.Slice(filtered, func(i, j int) bool {
		if filtered[i].LastActiveAt != filtered[j].LastActiveAt {
			return filtered[i].LastActiveAt > filtered[j].LastActiveAt
		}
		return filtered[i].GroupID < filtered[j].GroupID
	})

	res.Items = filtered
	res.Total = len(filtered)
	return res, nil
}

func (s *Service) mergeActiveWindowGroups(ctx context.Context, res *entity.GroupSummaryList) {
	if s.win == nil || res == nil {
		return
	}
	idxByID := make(map[string]int, len(res.Items))
	for i, it := range res.Items {
		idxByID[it.GroupID] = i
	}
	for _, key := range s.win.ListSessions() {
		key = strings.TrimSpace(key)
		if key == "" || strings.HasPrefix(key, "private:") {
			continue
		}
		msgs, err := s.win.GetWindow(ctx, key)
		if err != nil {
			logger.From(ctx).Warn("读取活跃群窗口失败", logger.S("group_id", key), logger.Err(err))
			continue
		}
		var lastTS int64
		if n := len(msgs); n > 0 {
			lastTS = msgs[n-1].Timestamp
		}
		if idx, ok := idxByID[key]; ok {
			if lastTS > res.Items[idx].LastActiveAt {
				res.Items[idx].LastActiveAt = lastTS
			}
			continue
		}
		idxByID[key] = len(res.Items)
		res.Items = append(res.Items, entity.GroupSummary{
			GroupID:          key,
			GroupMgmtEnabled: 1,
			LastActiveAt:     lastTS,
		})
	}
	for i := range res.PrivateStateSessions {
		st := &res.PrivateStateSessions[i]
		if st.DisplayName != "" {
			continue
		}
		msgs, err := s.win.GetWindow(ctx, st.SessionKey)
		if err != nil {
			continue
		}
		st.DisplayName = latestWindowSenderName(msgs, "")
	}
}

func isValidGroupScope(scope string) bool {
	switch scope {
	case "", "all", "configured", "unconfigured", "pending", "jargon", "profile", "noprofile", "facts", "state":
		return true
	default:
		return false
	}
}

func matchGroupScope(it entity.GroupSummary, scope string) bool {
	switch scope {
	case "", "all":
		return true
	case "configured":
		return it.Configured
	case "unconfigured":
		return !it.Configured
	case "pending":
		return it.JargonPending > 0
	case "jargon":
		return it.JargonTotal > 0
	case "profile":
		return it.HasProfile
	case "noprofile":
		return !it.HasProfile
	case "facts":
		return it.FactCount > 0
	case "state":
		return it.HasBotState
	default:
		return true
	}
}

func matchGroupQuery(it entity.GroupSummary, q string) bool {
	if strings.Contains(strings.ToLower(it.GroupID), q) ||
		strings.Contains(strings.ToLower(it.Name), q) ||
		strings.Contains(strings.ToLower(it.Remark), q) ||
		strings.Contains(strings.ToLower(it.ProfilePreview), q) {
		return true
	}
	for _, topic := range it.TopicsPreview {
		if strings.Contains(strings.ToLower(topic), q) {
			return true
		}
	}
	return false
}

// ListFactMembers 返回指定群或私聊（groupID=''）下存在成员事实的成员摘要列表。
func (s *Service) ListFactMembers(ctx context.Context, groupID, query string) ([]entity.FactMemberSummary, error) {
	gid := strings.TrimSpace(groupID)
	items, err := s.store.ListFactMembers(ctx, gid)
	if err != nil {
		return nil, err
	}

	if s.win != nil && len(items) > 0 {
		s.fillFactMemberNamesFromWindow(ctx, gid, items)
	}

	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return items, nil
	}
	filtered := make([]entity.FactMemberSummary, 0, len(items))
	for _, it := range items {
		if strings.Contains(strings.ToLower(it.UserID), q) ||
			strings.Contains(strings.ToLower(it.DisplayName), q) ||
			strings.Contains(strings.ToLower(it.Remark), q) ||
			strings.Contains(strings.ToLower(it.FactPreview), q) {
			filtered = append(filtered, it)
		}
	}
	return filtered, nil
}

func (s *Service) fillFactMemberNamesFromWindow(ctx context.Context, gid string, items []entity.FactMemberSummary) {
	if gid != "" {
		msgs, err := s.win.GetWindow(ctx, gid)
		if err != nil {
			return
		}
		names := make(map[string]string)
		for _, m := range msgs {
			if isBotReply(m.MessageID) {
				continue
			}
			if name := strings.TrimSpace(m.SenderName); name != "" && m.UserID != "" {
				names[m.UserID] = name
			}
		}
		for i := range items {
			if items[i].DisplayName == "" {
				items[i].DisplayName = names[items[i].UserID]
			}
		}
		return
	}

	for i := range items {
		if items[i].DisplayName != "" {
			continue
		}
		msgs, err := s.win.GetWindow(ctx, "private:"+items[i].UserID)
		if err != nil {
			continue
		}
		items[i].DisplayName = latestWindowSenderName(msgs, items[i].UserID)
	}
}

func latestWindowSenderName(msgs []entity.Message, userID string) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if isBotReply(m.MessageID) {
			continue
		}
		if userID != "" && m.UserID != userID {
			continue
		}
		if name := strings.TrimSpace(m.SenderName); name != "" {
			return name
		}
	}
	return ""
}

// UpdateGroupRemark 更新群聊管理员备注。
func (s *Service) UpdateGroupRemark(ctx context.Context, by, groupID, remark string) (*entity.ChatGroupMeta, error) {
	gid := strings.TrimSpace(groupID)
	if gid == "" {
		return nil, entity.ValidationErrorf("group_id 不能为空")
	}
	if err := validateRemark(remark); err != nil {
		return nil, err
	}
	got, err := s.store.UpdateChatGroupRemark(ctx, gid, remark)
	if err != nil {
		return nil, err
	}
	s.audit(ctx, by, "group_remark", gid)
	return got, nil
}

// UpdateMemberRemark 更新群内或私聊成员的管理员备注。
func (s *Service) UpdateMemberRemark(ctx context.Context, by, groupID, userID, remark string) (*entity.ChatMemberMeta, error) {
	gid := strings.TrimSpace(groupID)
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return nil, entity.ValidationErrorf("user_id 不能为空")
	}
	if err := validateRemark(remark); err != nil {
		return nil, err
	}
	got, err := s.store.UpdateChatMemberRemark(ctx, gid, uid, remark)
	if err != nil {
		return nil, err
	}
	s.audit(ctx, by, "member_remark", gid+"/"+uid)
	return got, nil
}
