package qqbot

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.uber.org/zap"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

const (
	// maxMuteDurationSeconds 是 QQ 单次禁言时长上限（30 天），与 onebot 保持一致。
	maxMuteDurationSeconds = 30 * 24 * 3600

	// errCodeNoPermission 是腾讯 QQ 开放平台高阶接口未授权白名单常见错误码。
	errCodeNoPermission = 11253
)

// qqGroupManager 是 domain.GroupManager 的 QQBot 实现。
// 三道护栏集中在 Execute：群聊守卫 + per-group 开关 → 触发者角色校验（fail-closed） → 动作还原与官方 v2 API 执行。
type qqGroupManager struct {
	api          *OpenAPIClient
	idmap        *IDMap
	store        domain.Storage
	groupShortID string
	groupOpenID  string
	actorShortID string
	actorOpenID  string
	authorRole   string
}

var _ domain.GroupManager = (*qqGroupManager)(nil)

func newEventGroupManager(api *OpenAPIClient, idmap *IDMap, store domain.Storage, conv convertedMessage) domain.GroupManager {
	return &qqGroupManager{
		api:          api,
		idmap:        idmap,
		store:        store,
		groupShortID: conv.Message.GroupID,
		groupOpenID:  conv.GroupOpenID,
		actorShortID: conv.Message.UserID,
		actorOpenID:  conv.AuthorOpenID,
		authorRole:   conv.AuthorRole,
	}
}

// qqSessionGroupManager 用于无入站事件的主动定时回调场景。
type qqSessionGroupManager struct {
	api     *OpenAPIClient
	idmap   *IDMap
	store   domain.Storage
	session entity.Session
}

var _ domain.GroupManager = (*qqSessionGroupManager)(nil)

func (m *qqSessionGroupManager) Execute(ctx context.Context, action entity.GroupAction) error {
	if m == nil || m.api == nil || m.idmap == nil {
		return errors.New("qqbot group_manager: 连接器未就绪")
	}
	groupShort := strings.TrimSpace(m.session.GroupID)
	if groupShort == "" {
		return errors.New("群管理动作仅支持群聊事件")
	}
	kind, groupOpenID, ok := m.idmap.LookupOpenID(groupShort)
	if !ok || kind != IDKindGroup || groupOpenID == "" {
		return fmt.Errorf("qqbot group_manager: 群 ID %q 无有效 QQBot 映射", groupShort)
	}
	userShort := strings.TrimSpace(m.session.UserID)
	var actorOpenID string
	if userShort != "" {
		if uk, uoid, uok := m.idmap.LookupOpenID(userShort); uok && uk == IDKindUser {
			actorOpenID = uoid
		}
	}
	return (&qqGroupManager{
		api:          m.api,
		idmap:        m.idmap,
		store:        m.store,
		groupShortID: groupShort,
		groupOpenID:  groupOpenID,
		actorShortID: userShort,
		actorOpenID:  actorOpenID,
	}).Execute(ctx, action)
}

type qqMemberInfoResp struct {
	MemberOpenID string   `json:"member_openid"`
	Role         string   `json:"role"`
	MemberRole   string   `json:"member_role"`
	Roles        []string `json:"roles"`
}

type qqMuteRequest struct {
	MuteSeconds string `json:"mute_seconds"`
}

type qqKickRequest struct {
	AddBlacklist           bool `json:"add_blacklist"`
	DeleteHistoryMsgDays   int  `json:"delete_history_msg_days"`
}

// Execute 执行单个群管理动作，并作为群管理动作的唯一审计入口。
func (m *qqGroupManager) Execute(ctx context.Context, action entity.GroupAction) error {
	l := logger.From(ctx)
	baseFields := []zap.Field{
		logger.S("platform", entity.PlatformQQBot),
		logger.S("group_id", m.groupShortID),
		logger.S("actor", m.actorShortID),
		logger.S("op", string(action.Op)),
		logger.S("target", action.Target),
	}
	if action.Duration > 0 {
		baseFields = append(baseFields, logger.I("duration", action.Duration))
	}

	if m == nil || m.api == nil || m.idmap == nil {
		l.Warn("群管理动作失败", append(baseFields, logger.Err(errors.New("连接器未就绪")))...)
		return errors.New("群管理执行器未就绪")
	}
	if strings.TrimSpace(m.groupShortID) == "" || strings.TrimSpace(m.groupOpenID) == "" {
		l.Warn("群管理动作被拒绝", append(baseFields, logger.Err(errors.New("仅支持群聊事件")))...)
		return errors.New("群管理动作仅支持群聊事件")
	}

	// 护栏 1：per-group 开关（使用映射后的 800... GroupID 查询，与主库 group_config 完全对齐）。
	if m.store != nil {
		cfg, err := m.store.GetGroupConfig(ctx, m.groupShortID)
		if err != nil && !errors.Is(err, entity.ErrNotFound) {
			l.Warn("群管理动作失败", append(baseFields, logger.Err(err))...)
			return fmt.Errorf("查询群配置失败: %w", err)
		}
		if cfg != nil && cfg.GroupMgmtEnabled == 0 {
			l.Warn("群管理动作被拒绝", append(baseFields, logger.S("reason", "group_mgmt_enabled=0"))...)
			return errors.New("本群未开启群管理功能（group_mgmt_enabled=0），拒绝执行")
		}
	}

	// 护栏 2：触发者角色校验（fail-closed：优先读入站事件 member_role，缺失时查单成员信息接口）。
	isAdmin, reason, checkErr := m.verifyTriggererAdmin(ctx)
	if checkErr != nil {
		l.Warn("群管理动作被拒绝", append(baseFields, logger.S("reason", reason), logger.Err(checkErr))...)
		return checkErr
	}
	if !isAdmin {
		l.Warn("群管理动作被拒绝", append(baseFields, logger.S("reason", reason))...)
		return errors.New("仅群主/管理员可触发群管理动作")
	}

	// 护栏 3：动作映射、目标 openid 还原与官方 API 调用。
	if action.Op == entity.GroupOpSetCard {
		err := errors.New("QQ 官方机器人不支持修改成员群名片")
		l.Warn("群管理动作被拒绝", append(baseFields, logger.S("reason", "unsupported_op"), logger.Err(err))...)
		return err
	}

	targetShort := strings.TrimSpace(action.Target)
	kind, targetOpenID, ok := m.idmap.LookupOpenID(targetShort)
	if !ok || kind != IDKindUser || targetOpenID == "" {
		err := fmt.Errorf("无效或未映射的目标用户 %q", action.Target)
		l.Warn("群管理动作被拒绝", append(baseFields, logger.S("reason", "unknown_target"), logger.Err(err))...)
		return err
	}

	start := time.Now()
	groupEsc := url.PathEscape(m.groupOpenID)
	targetEsc := url.PathEscape(targetOpenID)

	var apiAction string
	var err error
	switch action.Op {
	case entity.GroupOpMute:
		if action.Duration <= 0 {
			err = errors.New("禁言时长必须 > 0")
			l.Warn("群管理动作被拒绝", append(baseFields, logger.S("reason", "invalid_duration"), logger.Err(err))...)
			return err
		}
		d := int64(action.Duration)
		if d > maxMuteDurationSeconds {
			d = maxMuteDurationSeconds
		}
		apiAction = "group_mute"
		err = m.api.Patch(ctx, "/v2/groups/"+groupEsc+"/members/"+targetEsc+"/mute", qqMuteRequest{
			MuteSeconds: strconv.FormatInt(d, 10),
		}, nil)
	case entity.GroupOpUnmute:
		apiAction = "group_unmute"
		err = m.api.Patch(ctx, "/v2/groups/"+groupEsc+"/members/"+targetEsc+"/mute", qqMuteRequest{
			MuteSeconds: "0",
		}, nil)
	case entity.GroupOpKick:
		apiAction = "group_kick"
		err = m.api.Delete(ctx, "/v2/groups/"+groupEsc+"/members/"+targetEsc, qqKickRequest{
			AddBlacklist:         false,
			DeleteHistoryMsgDays: 0,
		}, nil)
	default:
		err = fmt.Errorf("未知群管理动作 %q", action.Op)
		l.Warn("群管理动作被拒绝", append(baseFields, logger.S("reason", "invalid_action"), logger.Err(err))...)
		return err
	}

	if err != nil {
		friendlyErr := formatGroupAPIError(apiAction, err)
		l.Warn("群管理动作失败", append(baseFields,
			logger.S("api_action", apiAction),
			logger.Err(err))...)
		return friendlyErr
	}

	l.Info("群管理动作", append(baseFields,
		logger.S("api_action", apiAction),
		logger.I64("latency_ms", time.Since(start).Milliseconds()))...)
	return nil
}

func (m *qqGroupManager) verifyTriggererAdmin(ctx context.Context) (isAdmin bool, reason string, err error) {
	switch strings.ToLower(strings.TrimSpace(m.authorRole)) {
	case "owner", "admin":
		return true, "", nil
	case "member":
		return false, "triggerer_not_admin", nil
	}

	if strings.TrimSpace(m.actorOpenID) == "" {
		return false, "missing_actor_role", errors.New("无法确认触发者群角色（fail-closed 拒绝执行）")
	}

	path := "/v2/groups/" + url.PathEscape(m.groupOpenID) + "/members/" + url.PathEscape(m.actorOpenID)
	var info qqMemberInfoResp
	if err := m.api.Get(ctx, path, &info); err != nil {
		return false, "role_query_failed", formatGroupAPIError("查询触发者群角色", err)
	}

	if isAdminRole(info.Role) || isAdminRole(info.MemberRole) {
		return true, "", nil
	}
	for _, r := range info.Roles {
		if isAdminRole(r) {
			return true, "", nil
		}
	}
	if strings.TrimSpace(info.Role) == "" && strings.TrimSpace(info.MemberRole) == "" && len(info.Roles) == 0 {
		return false, "empty_role", errors.New("无法确认触发者群角色（fail-closed 拒绝执行）")
	}
	return false, "triggerer_not_admin", nil
}

func isAdminRole(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "owner", "admin":
		return true
	default:
		return false
	}
}

func formatGroupAPIError(action string, err error) error {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		if apiErr.Code == errCodeNoPermission || apiErr.StatusCode == 403 {
			return fmt.Errorf("%s被 QQ 官方平台拒绝（code=%d, status=%d，可能是应用未获白名单权限或机器人非群管理员）: %s",
				action, apiErr.Code, apiErr.StatusCode, apiErr.Message)
		}
		return fmt.Errorf("%s失败（code=%d, status=%d）: %s",
			action, apiErr.Code, apiErr.StatusCode, apiErr.Message)
	}
	return fmt.Errorf("%s失败: %w", action, err)
}
