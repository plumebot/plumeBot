package admin

import (
	"context"
	"math"
	"sort"
	"strings"
	"time"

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
	var (
		groupMetas map[string]entity.ChatGroupMeta
		privMetas  map[string]entity.ChatMemberMeta
	)
	if s.store != nil {
		if gms, err := s.store.ListChatGroupMetas(ctx); err == nil {
			groupMetas = gms
		}
		if pms, err := s.store.ListChatMemberMetas(ctx, ""); err == nil {
			privMetas = pms
		}
	}

	idxByID := make(map[string]int, len(res.Items))
	for i, it := range res.Items {
		idxByID[it.GroupID] = i
	}
	privIdxByUID := make(map[string]int, len(res.PrivateSessions))
	for i := range res.PrivateSessions {
		privIdxByUID[res.PrivateSessions[i].UserID] = i
	}

	for _, key := range s.win.ListSessions() {
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		msgs, err := s.win.GetWindow(ctx, key)
		if err != nil {
			logger.From(ctx).Warn("读取活跃会话窗口失败", logger.S("session", key), logger.Err(err))
			continue
		}
		var lastTS int64
		if n := len(msgs); n > 0 {
			lastTS = msgs[n-1].Timestamp
		}

		if strings.HasPrefix(key, "private:") {
			uid := strings.TrimSpace(strings.TrimPrefix(key, "private:"))
			if uid == "" {
				continue
			}
			if idx, ok := privIdxByUID[uid]; ok {
				ps := &res.PrivateSessions[idx]
				if lastTS > ps.LastActiveAt {
					ps.LastActiveAt = lastTS
				}
				if ps.DisplayName == "" {
					ps.DisplayName = latestWindowSenderName(msgs, uid)
				}
				continue
			}
			ps := entity.PrivateSessionSummary{
				SessionKey:   key,
				UserID:       uid,
				DisplayName:  latestWindowSenderName(msgs, uid),
				LastActiveAt: lastTS,
			}
			if m, ok := privMetas[uid]; ok {
				if strings.TrimSpace(m.DisplayName) != "" {
					ps.DisplayName = m.DisplayName
				}
				ps.Remark = m.Remark
				if m.LastActiveAt > ps.LastActiveAt {
					ps.LastActiveAt = m.LastActiveAt
				}
			}
			privIdxByUID[uid] = len(res.PrivateSessions)
			res.PrivateSessions = append(res.PrivateSessions, ps)
			continue
		}

		if idx, ok := idxByID[key]; ok {
			if lastTS > res.Items[idx].LastActiveAt {
				res.Items[idx].LastActiveAt = lastTS
			}
			continue
		}
		it := entity.GroupSummary{
			GroupID:          key,
			GroupMgmtEnabled: 1,
			LastActiveAt:     lastTS,
		}
		if gm, ok := groupMetas[key]; ok {
			it.Name = gm.Name
			it.Remark = gm.Remark
			if gm.LastActiveAt > it.LastActiveAt {
				it.LastActiveAt = gm.LastActiveAt
			}
		}
		idxByID[key] = len(res.Items)
		res.Items = append(res.Items, it)
	}

	sort.Slice(res.PrivateSessions, func(i, j int) bool {
		if res.PrivateSessions[i].LastActiveAt != res.PrivateSessions[j].LastActiveAt {
			return res.PrivateSessions[i].LastActiveAt > res.PrivateSessions[j].LastActiveAt
		}
		return res.PrivateSessions[i].UserID < res.PrivateSessions[j].UserID
	})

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

// SyncDirectoryName 向当前连接的 IM 平台拉取群聊/私聊/群成员的最新实际名称并更新目录表（同时清空手动自定义名）。
func (s *Service) SyncDirectoryName(ctx context.Context, by string, req entity.DirectorySyncRequest) (*entity.DirectorySyncResult, error) {
	targetType := strings.TrimSpace(req.TargetType)
	gid := strings.TrimSpace(req.GroupID)
	uid := strings.TrimSpace(req.UserID)

	var targetKey string
	switch targetType {
	case entity.DirectoryTargetGroup:
		if gid == "" {
			return nil, entity.ValidationErrorf("group_id 不能为空")
		}
		uid = ""
		targetKey = "group:" + gid
	case entity.DirectoryTargetPrivate:
		if uid == "" {
			return nil, entity.ValidationErrorf("user_id 不能为空")
		}
		gid = ""
		targetKey = "private:" + uid
	case entity.DirectoryTargetMember:
		if gid == "" || uid == "" {
			return nil, entity.ValidationErrorf("group_id 与 user_id 均不能为空")
		}
		targetKey = "member:" + gid + "/" + uid
	default:
		return nil, entity.ValidationErrorf("不支持的同步目标类型：%s", targetType)
	}

	if s.dirSyncer == nil {
		return nil, entity.DirectorySyncErrorf("当前运行实例未接入平台名称同步能力，请使用「更改」手动设置名称")
	}

	limiter := s.syncLimiter
	if limiter == nil {
		limiter = newDirectorySyncLimiter(time.Now)
	}
	if retryAfter, ok := limiter.Allow(targetType, targetKey); !ok {
		waitSec := int(math.Ceil(retryAfter.Seconds()))
		if waitSec < 1 {
			waitSec = 1
		}
		return nil, entity.RateLimitErrorf("同步过于频繁，请 %d 秒后再试", waitSec)
	}

	var (
		actualName string
		err        error
	)
	switch targetType {
	case entity.DirectoryTargetGroup:
		actualName, err = s.dirSyncer.SyncGroupName(ctx, gid)
	case entity.DirectoryTargetPrivate:
		actualName, err = s.dirSyncer.SyncPrivateName(ctx, uid)
	case entity.DirectoryTargetMember:
		actualName, err = s.dirSyncer.SyncMemberName(ctx, gid, uid)
	}
	if err != nil {
		return nil, err
	}
	actualName = strings.TrimSpace(actualName)
	if actualName == "" {
		return nil, entity.DirectorySyncErrorf("平台未返回有效名称，请点击「更改」手动设置")
	}

	switch targetType {
	case entity.DirectoryTargetGroup:
		meta, err := s.store.SyncChatGroupName(ctx, gid, actualName)
		if err != nil {
			return nil, err
		}
		s.audit(ctx, by, "directory_sync", targetKey)
		return &entity.DirectorySyncResult{
			TargetType: targetType,
			GroupID:    meta.GroupID,
			Name:       meta.Name,
			Remark:     meta.Remark,
			UpdatedAt:  meta.UpdatedAt,
		}, nil
	case entity.DirectoryTargetPrivate, entity.DirectoryTargetMember:
		meta, err := s.store.SyncChatMemberName(ctx, gid, uid, actualName)
		if err != nil {
			return nil, err
		}
		s.audit(ctx, by, "directory_sync", targetKey)
		return &entity.DirectorySyncResult{
			TargetType: targetType,
			GroupID:    meta.GroupID,
			UserID:     meta.UserID,
			Name:       meta.DisplayName,
			Remark:     meta.Remark,
			UpdatedAt:  meta.UpdatedAt,
		}, nil
	default:
		return nil, entity.ValidationErrorf("不支持的同步目标类型：%s", targetType)
	}
}
