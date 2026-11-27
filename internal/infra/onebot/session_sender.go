package onebot

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	zero "github.com/wdvxdr1123/ZeroBot"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

// 编译期校验：Client 实现 domain.SessionContextProvider。
var _ domain.SessionContextProvider = (*Client)(nil)

// SessionContext 为无入站事件的主动场景（插件定时计划回调）构造会话上下文，
// 注入绑定到目标会话的 Sender、GroupManager 与会话级 trace_id。
func (c *Client) SessionContext(ctx context.Context, session entity.Session) context.Context {
	traceID := "private:" + session.UserID
	if session.GroupID != "" {
		traceID = "group:" + session.GroupID
	}
	sctx := logger.Context(ctx, logger.S("trace_id", traceID))
	sctx = domain.WithSender(sctx, &sessionSender{client: c, session: session})
	sctx = domain.WithGroupManager(sctx, &sessionGroupManager{client: c, session: session})
	return sctx
}

// botCtx 获取当前活跃的 ZeroBot Ctx；优先匹配 botID，否则回退首个在线连接。
func (c *Client) botCtx() *zero.Ctx {
	if c.botID > 0 {
		if ctx := zero.GetBot(c.botID); ctx != nil {
			return ctx
		}
	}
	var found *zero.Ctx
	zero.RangeBot(func(_ int64, ctx *zero.Ctx) bool {
		found = ctx
		return false
	})
	return found
}

func syntheticSessionEvent(session entity.Session) (*zero.Event, int64, int64) {
	groupID, _ := strconv.ParseInt(session.GroupID, 10, 64)
	userID, _ := strconv.ParseInt(session.UserID, 10, 64)
	msgType := "private"
	if groupID > 0 {
		msgType = "group"
	}
	return &zero.Event{
		GroupID:     groupID,
		UserID:      userID,
		MessageType: msgType,
	}, groupID, userID
}

type sessionSender struct {
	client  *Client
	session entity.Session
}

func (s *sessionSender) Send(_ context.Context, r entity.Reply) error {
	if len(r.Segments) == 0 {
		return errors.New("回复载荷缺少内容段（Segments 为空）")
	}
	ev, groupID, userID := syntheticSessionEvent(s.session)
	if groupID <= 0 && userID <= 0 {
		return fmt.Errorf("无效的目标会话: group_id=%q user_id=%q", s.session.GroupID, s.session.UserID)
	}
	bctx := s.client.botCtx()
	if bctx == nil {
		return errors.New("OneBot 未连接，无法发送定时回复")
	}
	chain := replyToChain(r, ev)
	var rsp zero.APIResponse
	if groupID > 0 {
		rsp = bctx.CallAction("send_group_msg", zero.Params{"group_id": groupID, "message": chain})
	} else {
		rsp = bctx.CallAction("send_private_msg", zero.Params{"user_id": userID, "message": chain})
	}
	if rsp.Status != "ok" || rsp.RetCode != 0 {
		return fmt.Errorf("发送定时回复失败: status=%s retcode=%d message=%s", rsp.Status, rsp.RetCode, rsp.Message)
	}
	logger.Debug("定时回复已发送",
		logger.S("group_id", s.session.GroupID),
		logger.S("user_id", s.session.UserID),
		logger.I("segments", len(r.Segments)))
	return nil
}

type sessionGroupManager struct {
	client  *Client
	session entity.Session
}

func (m *sessionGroupManager) Execute(ctx context.Context, action entity.GroupAction) error {
	bctx := m.client.botCtx()
	if bctx == nil {
		return errors.New("OneBot 未连接，无法执行群管理动作")
	}
	ev, _, _ := syntheticSessionEvent(m.session)
	bctx.Event = ev
	return (&botGroupManager{ctx: bctx, store: m.client.store, botID: m.client.botID}).Execute(ctx, action)
}
