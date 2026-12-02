package event

import (
	"context"
	"sync"
	"time"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/service/plugin"
	"plumebot/pkg/logger"
)

const (
	minScheduleLead            = 30 * time.Second
	maxScheduleAhead           = 7 * 24 * time.Hour
	maxSchedulesPerPlugin      = 200
	maxSchedulesPerPluginGroup = 20
	misfireGrace               = 10 * time.Minute
	defaultSchedulePoll        = 15 * time.Second
	scheduleCallTimeout        = 30 * time.Second
)

// Clock 抽象时间源，便于测试注入可控时钟。
type Clock interface {
	Now() time.Time
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

type SchedulerOptions struct {
	Clock        Clock
	PollInterval time.Duration
}

// PluginScheduler 负责插件定时计划的持久化、恢复与到期调度。
type PluginScheduler struct {
	store        domain.PluginScheduleStore
	plugins      *plugin.PluginService
	ctxProvider  domain.SessionContextProvider
	events       *EventService
	clock        Clock
	pollInterval time.Duration
	wakeCh       chan struct{}

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

func NewPluginScheduler(
	store domain.PluginScheduleStore,
	plugins *plugin.PluginService,
	ctxProvider domain.SessionContextProvider,
	events *EventService,
	opts SchedulerOptions,
) *PluginScheduler {
	clk := opts.Clock
	if clk == nil {
		clk = realClock{}
	}
	poll := opts.PollInterval
	if poll <= 0 {
		poll = defaultSchedulePoll
	}
	return &PluginScheduler{
		store:        store,
		plugins:      plugins,
		ctxProvider:  ctxProvider,
		events:       events,
		clock:        clk,
		pollInterval: poll,
		wakeCh:       make(chan struct{}, 1),
	}
}

// Apply 校验并持久化插件声明的定时计划操作。
func (s *PluginScheduler) Apply(ctx context.Context, pluginName string, session entity.Session, ops []entity.ScheduleOp) {
	if s == nil || s.store == nil || len(ops) == 0 {
		return
	}
	log := logger.From(ctx)
	now := s.clock.Now().Unix()
	minFireAt := now + int64(minScheduleLead/time.Second)
	maxFireAt := now + int64(maxScheduleAhead/time.Second)

	for _, op := range ops {
		switch op.Op {
		case entity.ScheduleOpCreate:
			if op.FireAt < minFireAt || op.FireAt > maxFireAt {
				log.Warn("插件定时计划触发时间越界，已拒绝",
					logger.S("plugin", pluginName),
					logger.S("schedule_id", op.ID),
					logger.I64("fire_at", op.FireAt),
					logger.I64("min_fire_at", minFireAt),
					logger.I64("max_fire_at", maxFireAt))
				continue
			}
			sch := entity.PluginSchedule{
				Plugin:    pluginName,
				ID:        op.ID,
				FireAt:    op.FireAt,
				GroupID:   session.GroupID,
				UserID:    session.UserID,
				CreatedAt: now,
			}
			if err := s.store.UpsertPluginSchedule(ctx, sch, maxSchedulesPerPlugin, maxSchedulesPerPluginGroup); err != nil {
				log.Warn("保存插件定时计划失败",
					logger.S("plugin", pluginName),
					logger.S("schedule_id", op.ID),
					logger.Err(err))
				continue
			}
			log.Debug("插件定时计划已保存",
				logger.S("plugin", pluginName),
				logger.S("schedule_id", op.ID),
				logger.I64("fire_at", op.FireAt),
				logger.S("group_id", session.GroupID))
			s.notifyWake()

		case entity.ScheduleOpCancel:
			if err := s.store.DeletePluginSchedule(ctx, pluginName, op.ID); err != nil {
				log.Warn("取消插件定时计划失败",
					logger.S("plugin", pluginName),
					logger.S("schedule_id", op.ID),
					logger.Err(err))
				continue
			}
			log.Debug("插件定时计划已取消",
				logger.S("plugin", pluginName),
				logger.S("schedule_id", op.ID))
			s.notifyWake()

		default:
			log.Warn("未知插件定时计划操作，已忽略",
				logger.S("plugin", pluginName),
				logger.S("op", string(op.Op)),
				logger.S("schedule_id", op.ID))
		}
	}
}

// RecoverOnStart 在启动时补发未超宽限期的到期计划，并丢弃过期计划。
func (s *PluginScheduler) RecoverOnStart(ctx context.Context) {
	if s == nil || s.store == nil {
		return
	}
	fireAt, ok, err := s.store.NextPluginScheduleFireAt(ctx)
	if err == nil && (!ok || fireAt > s.clock.Now().Unix()) {
		return
	}
	list, err := s.store.ListPluginSchedules(ctx)
	if err != nil {
		logger.Warn("启动加载插件定时计划失败", logger.Err(err))
		return
	}
	now := s.clock.Now().Unix()
	graceSec := int64(misfireGrace / time.Second)
	for _, sch := range list {
		if ctx.Err() != nil {
			return
		}
		if sch.FireAt > now {
			continue
		}
		overdue := now - sch.FireAt
		if overdue > graceSec {
			claimed, err := s.store.ClaimDuePluginSchedule(ctx, sch.Plugin, sch.ID, sch.FireAt)
			if err != nil {
				logger.Warn("丢弃过期插件定时计划失败",
					logger.S("plugin", sch.Plugin),
					logger.S("schedule_id", sch.ID),
					logger.Err(err))
				continue
			}
			if claimed {
				logger.Info("插件定时计划错过触发窗口，已丢弃",
					logger.S("plugin", sch.Plugin),
					logger.S("schedule_id", sch.ID),
					logger.I64("fire_at", sch.FireAt),
					logger.I64("overdue_seconds", overdue))
			}
			continue
		}
		s.fireOne(ctx, sch)
	}
}

// Tick 触发全部已到期的定时计划。
func (s *PluginScheduler) Tick(ctx context.Context) {
	if s == nil || s.store == nil {
		return
	}
	due, err := s.store.ListDuePluginSchedules(ctx, s.clock.Now().Unix())
	if err != nil {
		if ctx.Err() == nil {
			logger.Warn("查询到期插件定时计划失败", logger.Err(err))
		}
		return
	}
	for _, sch := range due {
		if ctx.Err() != nil {
			return
		}
		s.fireOne(ctx, sch)
	}
}

func (s *PluginScheduler) fireOne(ctx context.Context, sch entity.PluginSchedule) {
	claimed, err := s.store.ClaimDuePluginSchedule(ctx, sch.Plugin, sch.ID, sch.FireAt)
	if err != nil {
		logger.Warn("认领到期插件定时计划失败",
			logger.S("plugin", sch.Plugin),
			logger.S("schedule_id", sch.ID),
			logger.Err(err))
		return
	}
	if !claimed {
		return
	}

	session := entity.Session{GroupID: sch.GroupID, UserID: sch.UserID}
	sctx := ctx
	if s.ctxProvider != nil {
		sctx = s.ctxProvider.SessionContext(ctx, session)
	}
	callCtx, cancel := context.WithTimeout(sctx, scheduleCallTimeout)
	defer cancel()

	res, err := s.plugins.ExecuteSchedule(callCtx, sch.Plugin, entity.PluginRequest{
		Proto:      entity.ProtoCurrent,
		Session:    session,
		Trigger:    entity.TriggerSchedule,
		ScheduleID: sch.ID,
	})
	if err != nil {
		logger.From(sctx).Warn("插件定时计划回调失败，已丢弃",
			logger.S("plugin", sch.Plugin),
			logger.S("schedule_id", sch.ID),
			logger.S("group_id", sch.GroupID),
			logger.Err(err))
		return
	}

	logger.From(sctx).Info("插件定时计划已触发",
		logger.S("plugin", sch.Plugin),
		logger.S("schedule_id", sch.ID),
		logger.S("group_id", sch.GroupID),
		logger.S("reply_segments", replySegmentSummary(res.Reply)),
		logger.S("actions", groupActionSummary(res.Actions)),
		logger.S("schedules", scheduleOpSummary(res.Schedules)))

	if s.events != nil {
		s.events.executePluginResult(sctx, sch.Plugin, session, res)
	}
}

// PurgePluginSchedules 清理指定插件的全部待执行计划。
func (s *PluginScheduler) PurgePluginSchedules(ctx context.Context, pluginName string) (int64, error) {
	if s == nil || s.store == nil {
		return 0, nil
	}
	n, err := s.store.DeletePluginSchedulesByPlugin(ctx, pluginName)
	if err == nil && n > 0 {
		s.notifyWake()
	}
	return n, err
}

// Start 启动后台定时调度循环。
func (s *PluginScheduler) Start(parent context.Context) {
	if s == nil || s.store == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	s.cancel = cancel
	s.done = done
	go func() {
		defer close(done)
		s.RecoverOnStart(ctx)
		s.run(ctx)
	}()
}

// Close 停止后台定时调度并等待退出。
func (s *PluginScheduler) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	cancel, done := s.cancel, s.done
	s.cancel, s.done = nil, nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
	return nil
}

func (s *PluginScheduler) run(ctx context.Context) {
	var timer *time.Timer
	stopTimer := func() {
		if timer == nil {
			return
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}
	defer stopTimer()

	for {
		delay, hasNext := s.stepAndNextDelay(ctx)
		if ctx.Err() != nil {
			return
		}
		var timerCh <-chan time.Time
		if hasNext {
			if timer == nil {
				timer = time.NewTimer(delay)
			} else {
				stopTimer()
				timer.Reset(delay)
			}
			timerCh = timer.C
		} else {
			stopTimer()
		}

		select {
		case <-ctx.Done():
			return
		case <-timerCh:
		case <-s.wakeCh:
		}
	}
}

func (s *PluginScheduler) stepAndNextDelay(ctx context.Context) (time.Duration, bool) {
	for {
		select {
		case <-s.wakeCh:
		default:
		}
		fireAt, ok, err := s.store.NextPluginScheduleFireAt(ctx)
		if err != nil {
			if ctx.Err() == nil {
				logger.Warn("查询最近插件定时计划失败", logger.Err(err))
			}
			return s.pollInterval, true
		}
		if !ok {
			return 0, false
		}
		now := s.clock.Now().Unix()
		if fireAt > now {
			d := time.Duration(fireAt-now) * time.Second
			if s.pollInterval > 0 && d > s.pollInterval {
				d = s.pollInterval
			}
			return d, true
		}
		s.Tick(ctx)
		if ctx.Err() != nil {
			return 0, false
		}
		select {
		case <-s.wakeCh:
		default:
		}
		nextFireAt, stillOK, nextErr := s.store.NextPluginScheduleFireAt(ctx)
		if nextErr != nil {
			if ctx.Err() == nil {
				logger.Warn("查询最近插件定时计划失败", logger.Err(nextErr))
			}
			return s.pollInterval, true
		}
		if !stillOK {
			return 0, false
		}
		nowAfter := s.clock.Now().Unix()
		if nextFireAt <= nowAfter {
			return 100 * time.Millisecond, true
		}
		d := time.Duration(nextFireAt-nowAfter) * time.Second
		if s.pollInterval > 0 && d > s.pollInterval {
			d = s.pollInterval
		}
		return d, true
	}
}

func (s *PluginScheduler) notifyWake() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}
