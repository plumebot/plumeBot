package event

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

func parseCommand(content string) (cmd string, args []string, ok bool) {
	s := strings.TrimSpace(content)
	if len(s) < 2 || s[0] != '/' {
		return "", nil, false
	}
	fields := strings.Fields(s[1:])
	if len(fields) == 0 {
		return "", nil, false
	}
	if len(fields) > 1 {
		args = fields[1:]
	}
	return fields[0], args, true
}

func (s *EventService) dispatchCommand(ctx context.Context, msg entity.Message) (bool, error) {
	cmd, args, ok := parseCommand(msg.PlainText())
	if !ok {
		return false, nil
	}
	if cmd == "help" {
		return s.handleHelpCommand(ctx, msg, args), nil
	}
	session := entity.Session{GroupID: msg.GroupID, UserID: msg.UserID}
	pluginName, res, err := s.plugin.DispatchCommand(ctx, entity.PluginRequest{
		Proto:     entity.ProtoCurrent,
		Command:   cmd,
		Args:      args,
		Session:   session,
		MessageID: msg.MessageID,
		Trigger:   entity.TriggerCommand,
	})
	switch {
	case err == nil:
		logOutcome(ctx, msg, OutcomeCommand,
			logger.S("command", cmd),
			logger.S("plugin", pluginName),
			logger.S("reply_segments", replySegmentSummary(res.Reply)),
			logger.S("actions", groupActionSummary(res.Actions)),
			logger.S("schedules", scheduleOpSummary(res.Schedules)))
		s.executePluginResult(ctx, pluginName, session, res)
	case errors.Is(err, entity.ErrNotFound):
		logOutcome(ctx, msg, OutcomeCommandNotFound, logger.S("command", cmd))
	default:
		logOutcome(ctx, msg, OutcomeCommandError, logger.S("command", cmd), logger.Err(err))
	}
	return true, nil
}

func (s *EventService) executePluginResult(ctx context.Context, pluginName string, session entity.Session, res entity.PluginResult) {
	if res.Reply != nil {
		if err := s.sendReply(ctx, *res.Reply); err != nil {
			logger.From(ctx).Warn("插件回复发送失败", logger.S("plugin", pluginName), logger.Err(err))
		}
	}
	if len(res.Actions) > 0 {
		if err := s.executeActions(ctx, res.Actions); err != nil {
			logger.From(ctx).Warn("插件群管理动作执行失败", logger.S("plugin", pluginName), logger.Err(err))
		}
	}
	if len(res.Schedules) > 0 {
		if s.scheduler == nil {
			logger.From(ctx).Warn("定时调度器未启用，跳过插件计划声明", logger.S("plugin", pluginName))
			return
		}
		s.scheduler.Apply(ctx, pluginName, session, res.Schedules)
	}
}

func (s *EventService) handleHelpCommand(ctx context.Context, msg entity.Message, args []string) bool {
	text := s.plugin.Help(ctx, entity.PluginRequest{
		Proto:     entity.ProtoCurrent,
		Command:   "help",
		Args:      args,
		Session:   entity.Session{GroupID: msg.GroupID, UserID: msg.UserID},
		MessageID: msg.MessageID,
		Trigger:   entity.TriggerCommand,
	})
	if err := s.sendReply(ctx, entity.Reply{
		Segments: []entity.Segment{{Kind: entity.SegmentKindText, Text: text}},
	}); err != nil {
		logger.From(ctx).Warn("help 回复发送失败", logger.Err(err))
	}
	logOutcome(ctx, msg, OutcomeCommand, logger.S("command", "help"))
	return true
}

func (s *EventService) executeActions(ctx context.Context, actions []entity.GroupAction) error {
	gm, ok := domain.GroupManagerFrom(ctx)
	if !ok {
		return errors.New("缺少群管理执行能力（GroupManager 未注入）")
	}
	for _, a := range actions {
		if err := gm.Execute(ctx, a); err != nil {
			return fmt.Errorf("动作 %s(%s) 执行失败: %w", a.Op, a.Target, err)
		}
	}
	return nil
}

func replySegmentSummary(r *entity.Reply) string {
	if r == nil || len(r.Segments) == 0 {
		return ""
	}
	kinds := make([]string, 0, len(r.Segments))
	for _, seg := range r.Segments {
		kinds = append(kinds, string(seg.Kind))
	}
	return strings.Join(kinds, ",")
}

func groupActionSummary(actions []entity.GroupAction) string {
	if len(actions) == 0 {
		return ""
	}
	ops := make([]string, 0, len(actions))
	for _, a := range actions {
		ops = append(ops, string(a.Op))
	}
	return strings.Join(ops, ",")
}

func scheduleOpSummary(ops []entity.ScheduleOp) string {
	if len(ops) == 0 {
		return ""
	}
	parts := make([]string, 0, len(ops))
	for _, op := range ops {
		parts = append(parts, string(op.Op)+":"+op.ID)
	}
	return strings.Join(parts, ",")
}
