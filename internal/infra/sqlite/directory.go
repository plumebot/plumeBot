package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"plumebot/internal/domain/entity"
)

const maxSummaryTopicsPreview = 3

// UpsertChatGroupMeta 记录或刷新群聊展示名称与最近活跃时间（不覆盖管理员备注）。
func (s *Storage) UpsertChatGroupMeta(ctx context.Context, groupID, name string, lastActiveAt int64) error {
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return nil
	}
	if lastActiveAt < 0 {
		lastActiveAt = 0
	}
	_, err := s.db.ExecContext(ctx, sqlUpsertChatGroupMeta,
		groupID, strings.TrimSpace(name), lastActiveAt, time.Now().Unix())
	return err
}

// GetChatGroupMeta 读取单个群聊的目录元数据，不存在时返回 entity.ErrNotFound。
func (s *Storage) GetChatGroupMeta(ctx context.Context, groupID string) (*entity.ChatGroupMeta, error) {
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return nil, entity.ErrNotFound
	}
	var m entity.ChatGroupMeta
	if err := s.db.QueryRowContext(ctx, sqlGetChatGroupMeta, groupID).Scan(
		&m.GroupID, &m.Name, &m.Remark, &m.LastActiveAt, &m.UpdatedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, entity.ErrNotFound
		}
		return nil, err
	}
	return &m, nil
}

// SyncChatGroupName 写入平台同步的群聊实际名称并清空手动更改的自定义名。
func (s *Storage) SyncChatGroupName(ctx context.Context, groupID, name string) (*entity.ChatGroupMeta, error) {
	groupID = strings.TrimSpace(groupID)
	name = strings.TrimSpace(name)
	if groupID == "" {
		return nil, entity.ValidationErrorf("group_id 不能为空")
	}
	if name == "" {
		return nil, entity.ValidationErrorf("群名称不能为空")
	}
	if _, err := s.db.ExecContext(ctx, sqlSyncChatGroupName, groupID, name, time.Now().Unix()); err != nil {
		return nil, err
	}
	return s.GetChatGroupMeta(ctx, groupID)
}

// UpdateChatGroupRemark 设置或清空群聊的管理员自定义备注，并返回最新群元数据。
func (s *Storage) UpdateChatGroupRemark(ctx context.Context, groupID, remark string) (*entity.ChatGroupMeta, error) {
	groupID = strings.TrimSpace(groupID)
	if groupID == "" {
		return nil, entity.ValidationErrorf("group_id 不能为空")
	}
	remark = strings.TrimSpace(remark)
	if _, err := s.db.ExecContext(ctx, sqlUpdateChatGroupRemark, groupID, remark, time.Now().Unix()); err != nil {
		return nil, err
	}
	var m entity.ChatGroupMeta
	if err := s.db.QueryRowContext(ctx, sqlGetChatGroupMeta, groupID).Scan(
		&m.GroupID, &m.Name, &m.Remark, &m.LastActiveAt, &m.UpdatedAt,
	); err != nil {
		return nil, err
	}
	return &m, nil
}

// UpsertChatMemberMeta 记录或刷新群内/私聊成员展示昵称与最近活跃时间（不覆盖管理员备注）。
func (s *Storage) UpsertChatMemberMeta(ctx context.Context, groupID, userID, displayName string, lastActiveAt int64) error {
	groupID = strings.TrimSpace(groupID)
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil
	}
	if lastActiveAt < 0 {
		lastActiveAt = 0
	}
	_, err := s.db.ExecContext(ctx, sqlUpsertChatMemberMeta,
		groupID, userID, strings.TrimSpace(displayName), lastActiveAt, time.Now().Unix())
	return err
}

// SyncChatMemberName 写入平台同步的成员/私聊实际昵称并清空手动更改的自定义名。
func (s *Storage) SyncChatMemberName(ctx context.Context, groupID, userID, displayName string) (*entity.ChatMemberMeta, error) {
	groupID = strings.TrimSpace(groupID)
	userID = strings.TrimSpace(userID)
	displayName = strings.TrimSpace(displayName)
	if userID == "" {
		return nil, entity.ValidationErrorf("user_id 不能为空")
	}
	if displayName == "" {
		return nil, entity.ValidationErrorf("成员名称不能为空")
	}
	if _, err := s.db.ExecContext(ctx, sqlSyncChatMemberName, groupID, userID, displayName, time.Now().Unix()); err != nil {
		return nil, err
	}
	var m entity.ChatMemberMeta
	if err := s.db.QueryRowContext(ctx, sqlGetChatMemberMeta, groupID, userID).Scan(
		&m.GroupID, &m.UserID, &m.DisplayName, &m.Remark, &m.LastActiveAt, &m.UpdatedAt,
	); err != nil {
		return nil, err
	}
	return &m, nil
}

// UpdateChatMemberRemark 设置或清空成员的管理员自定义备注，并返回最新成员元数据。
func (s *Storage) UpdateChatMemberRemark(ctx context.Context, groupID, userID, remark string) (*entity.ChatMemberMeta, error) {
	groupID = strings.TrimSpace(groupID)
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, entity.ValidationErrorf("user_id 不能为空")
	}
	remark = strings.TrimSpace(remark)
	if _, err := s.db.ExecContext(ctx, sqlUpdateChatMemberRemark, groupID, userID, remark, time.Now().Unix()); err != nil {
		return nil, err
	}
	var m entity.ChatMemberMeta
	if err := s.db.QueryRowContext(ctx, sqlGetChatMemberMeta, groupID, userID).Scan(
		&m.GroupID, &m.UserID, &m.DisplayName, &m.Remark, &m.LastActiveAt, &m.UpdatedAt,
	); err != nil {
		return nil, err
	}
	return &m, nil
}

// ListChatGroupMetas 批量读取全部群聊元信息，按 group_id 建立映射。
func (s *Storage) ListChatGroupMetas(ctx context.Context) (map[string]entity.ChatGroupMeta, error) {
	rows, err := s.db.QueryContext(ctx, sqlListChatGroupMetas)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]entity.ChatGroupMeta)
	for rows.Next() {
		var m entity.ChatGroupMeta
		if err := rows.Scan(&m.GroupID, &m.Name, &m.Remark, &m.LastActiveAt, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out[m.GroupID] = m
	}
	return out, rows.Err()
}

// ListChatMemberMetas 读取指定作用域（group_id='' 表示私聊）下的全部成员元信息映射。
func (s *Storage) ListChatMemberMetas(ctx context.Context, groupID string) (map[string]entity.ChatMemberMeta, error) {
	rows, err := s.db.QueryContext(ctx, sqlListChatMemberMetas, strings.TrimSpace(groupID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make(map[string]entity.ChatMemberMeta)
	for rows.Next() {
		var m entity.ChatMemberMeta
		if err := rows.Scan(&m.GroupID, &m.UserID, &m.DisplayName, &m.Remark, &m.LastActiveAt, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out[m.UserID] = m
	}
	return out, rows.Err()
}

// ListGroupSummaries 聚合全部已知群聊的配置、画像、黑话、事实与运行态摘要，并附带私聊汇总。
func (s *Storage) ListGroupSummaries(ctx context.Context) (*entity.GroupSummaryList, error) {
	rows, err := s.db.QueryContext(ctx, sqlListGroupSummaries)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]entity.GroupSummary, 0)
	for rows.Next() {
		var (
			it         entity.GroupSummary
			configured int
			hasProfile int
			hasState   int
			topicsJSON string
		)
		if err := rows.Scan(
			&it.GroupID,
			&it.Name,
			&it.Remark,
			&configured,
			&it.Mode,
			&it.EnergyMax,
			&it.GroupMgmtEnabled,
			&hasProfile,
			&it.ProfilePreview,
			&topicsJSON,
			&it.JargonTotal,
			&it.JargonPending,
			&it.FactMemberCount,
			&it.FactCount,
			&hasState,
			&it.LastActiveAt,
		); err != nil {
			return nil, err
		}
		it.Configured = configured != 0
		it.HasProfile = hasProfile != 0
		it.HasBotState = hasState != 0
		it.TopicsPreview = parseTopicsPreview(topicsJSON)
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var privMembers, privFacts int
	if err := s.db.QueryRowContext(ctx, sqlPrivateFactSummary).Scan(&privMembers, &privFacts); err != nil {
		return nil, err
	}

	privStates, err := s.listPrivateStateSessions(ctx)
	if err != nil {
		return nil, err
	}

	privSessions, err := s.listPrivateSessions(ctx)
	if err != nil {
		return nil, err
	}

	return &entity.GroupSummaryList{
		Items:                  items,
		Total:                  len(items),
		PrivateFactMemberCount: privMembers,
		PrivateFactCount:       privFacts,
		PrivateStateSessions:   privStates,
		PrivateSessions:        privSessions,
	}, nil
}

func (s *Storage) listPrivateSessions(ctx context.Context) ([]entity.PrivateSessionSummary, error) {
	rows, err := s.db.QueryContext(ctx, sqlListPrivateSessions)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]entity.PrivateSessionSummary, 0)
	for rows.Next() {
		var (
			it       entity.PrivateSessionSummary
			hasState int
		)
		if err := rows.Scan(&it.SessionKey, &it.UserID, &it.DisplayName, &it.Remark, &hasState, &it.LastActiveAt); err != nil {
			return nil, err
		}
		it.HasBotState = hasState != 0
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *Storage) listPrivateStateSessions(ctx context.Context) ([]entity.PrivateSessionState, error) {
	rows, err := s.db.QueryContext(ctx, sqlListPrivateStateSessions)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]entity.PrivateSessionState, 0)
	for rows.Next() {
		var st entity.PrivateSessionState
		if err := rows.Scan(&st.SessionKey, &st.UserID, &st.DisplayName, &st.Remark, &st.LastActiveAt); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// ListFactMembers 返回指定群或私聊（groupID=''）下存在成员事实的成员摘要列表。
func (s *Storage) ListFactMembers(ctx context.Context, groupID string) ([]entity.FactMemberSummary, error) {
	gid := strings.TrimSpace(groupID)
	rows, err := s.db.QueryContext(ctx, sqlListFactMembers, gid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]entity.FactMemberSummary, 0)
	for rows.Next() {
		var m entity.FactMemberSummary
		m.GroupID = gid
		if err := rows.Scan(&m.UserID, &m.DisplayName, &m.Remark, &m.FactCount, &m.FactPreview, &m.LastActiveAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func parseTopicsPreview(topicsJSON string) []string {
	var topics []string
	if err := json.Unmarshal([]byte(topicsJSON), &topics); err != nil || len(topics) == 0 {
		return nil
	}
	if len(topics) > maxSummaryTopicsPreview {
		return topics[:maxSummaryTopicsPreview]
	}
	return topics
}
