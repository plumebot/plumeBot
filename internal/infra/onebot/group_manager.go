package onebot

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/tidwall/gjson"
	zero "github.com/wdvxdr1123/ZeroBot"
	"go.uber.org/zap"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

const maxMuteDurationSeconds = 30 * 24 * 3600 // 秒

type botGroupManager struct {
	ctx   *zero.Ctx
	store domain.Storage
	botID int64
}

func newGroupManager(ctx *zero.Ctx, store domain.Storage, botID int64) domain.GroupManager {
	return &botGroupManager{ctx: ctx, store: store, botID: botID}
}

// Execute 校验群管理开关与双方管理员权限后调用 OneBot 接口并记录审计日志。
func (m *botGroupManager) Execute(ctx context.Context, action entity.GroupAction) error {
	l := logger.From(ctx)
	groupID := m.ctx.Event.GroupID
	actor := m.ctx.Event.UserID
	baseFields := []zap.Field{
		logger.I64("group_id", groupID),
		logger.I64("actor", actor),
		logger.S("op", string(action.Op)),
		logger.S("target", action.Target),
	}
	if action.Duration > 0 {
		baseFields = append(baseFields, logger.I("duration", action.Duration))
	}

	if groupID == 0 {
		l.Warn("群管理动作被拒绝", append(baseFields, logger.Err(errors.New("仅支持群聊事件")))...)
		return errors.New("群管理动作仅支持群聊事件")
	}
	cfg, err := m.store.GetGroupConfig(ctx, strconv.FormatInt(groupID, 10))
	if err != nil && !errors.Is(err, entity.ErrNotFound) {
		l.Warn("群管理动作失败", append(baseFields, logger.Err(err))...)
		return fmt.Errorf("查询群配置失败: %w", err)
	}
	if cfg != nil && cfg.GroupMgmtEnabled == 0 {
		l.Warn("群管理动作被拒绝", append(baseFields, logger.S("reason", "group_mgmt_enabled=0"))...)
		return errors.New("本群未开启群管理功能（group_mgmt_enabled=0），拒绝执行")
	}
	// 触发者与 bot 均需为群主或管理员，查询异常时默认拒绝。
	triggerer := m.ctx.Event.UserID
	if !memberInfoIsAdmin(m.ctx.GetGroupMemberInfo(groupID, triggerer, true)) {
		l.Warn("群管理动作被拒绝", append(baseFields, logger.S("reason", "triggerer_not_admin"))...)
		return errors.New("仅群主/管理员可触发群管理动作")
	}
	if !memberInfoIsAdmin(m.ctx.GetGroupMemberInfo(groupID, m.botID, true)) {
		l.Warn("群管理动作被拒绝", append(baseFields, logger.S("reason", "bot_not_admin"))...)
		return errors.New("bot 非本群主/管理员，无法执行（请确认 bot 已设为管理员且 bot.self_id 已配置）")
	}
	actionName, params, err := onebotAction(groupID, action)
	if err != nil {
		l.Warn("群管理动作被拒绝", append(baseFields, logger.S("reason", "invalid_action"), logger.Err(err))...)
		return err
	}
	start := time.Now()
	rsp := m.ctx.CallAction(actionName, params)
	if rsp.Status != "ok" || rsp.RetCode != 0 {
		fields := append(baseFields, logger.S("api_action", actionName),
			logger.I64("retcode", rsp.RetCode), logger.S("message", rsp.Message))
		l.Warn("群管理动作失败", append(fields, logger.Err(errors.New(rsp.Wording)))...)
		return fmt.Errorf("动作 %s 执行失败: retcode=%d, message=%s, wording=%s",
			actionName, rsp.RetCode, rsp.Message, rsp.Wording)
	}
	l.Info("群管理动作", append(baseFields,
		logger.S("api_action", actionName),
		logger.I64("latency_ms", time.Since(start).Milliseconds()))...)
	return nil
}

func memberInfoIsAdmin(info gjson.Result) bool {
	role := info.Get("role").String()
	return role == "owner" || role == "admin"
}

func onebotAction(groupID int64, action entity.GroupAction) (string, zero.Params, error) {
	target, err := strconv.ParseInt(action.Target, 10, 64)
	if err != nil {
		return "", nil, fmt.Errorf("无效的目标用户 %q", action.Target)
	}
	switch action.Op {
	case entity.GroupOpMute:
		if action.Duration <= 0 {
			return "", nil, errors.New("禁言时长必须 > 0")
		}
		d := int64(action.Duration)
		if d > maxMuteDurationSeconds {
			d = maxMuteDurationSeconds
		}
		return "set_group_ban", zero.Params{"group_id": groupID, "user_id": target, "duration": d}, nil
	case entity.GroupOpUnmute:
		return "set_group_ban", zero.Params{"group_id": groupID, "user_id": target, "duration": int64(0)}, nil
	case entity.GroupOpKick:
		return "set_group_kick", zero.Params{"group_id": groupID, "user_id": target, "reject_add_request": false}, nil
	case entity.GroupOpSetCard:
		return "set_group_card", zero.Params{"group_id": groupID, "user_id": target, "card": action.Card}, nil
	default:
		return "", nil, fmt.Errorf("未知群管理动作 %q", action.Op)
	}
}
