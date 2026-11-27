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

// Clock 抽象时间源，便于单测注入可控时钟（无需 sleep）。
type Clock interface {
	Now() time.Time
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

// SchedulerOptions 配置 PluginScheduler 的可选参数（零值走默认）。
type SchedulerOptions struct {
	Clock        Clock
	PollInterval time.Duration
}

// PluginScheduler 负责持久化、校验与到点回调插件定时计划（协议 v2，架构 §8.6）。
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

// NewPluginScheduler 创建插件定时计划调度器。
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

// Apply 处理插件声明的定时计划操作；目标会话强制绑定为创建时请求的 session。
// 单个操作校验/持久化失败仅记 Warn，不阻塞同批其余操作。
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

// RecoverOnStart 在宿主启动时扫描已有计划：
// 错过窗口 ≤ 10 分钟立即补发；超过 10 分钟丢弃并记 Info；未到期保留待执行。
func (s *PluginScheduler) RecoverOnStart(ctx context.Context) {
	if s == nil || s.store == nil {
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

// Tick 检查并触发全部已到期（fire_at <= now）的定时计划。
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

// fireOne 一次性触发单条计划：先从存储原子删除，再构造绑定会话的上下文回调插件并消费结果。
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

// PurgePluginSchedules 按插件名清理其全部待执行计划（内部清理入口）。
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

// Start 启动后台定时调度循环：先执行一次启动恢复，随后按 pollInterval 轮询并在有新计划时提前唤醒。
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

// Close 优雅停止后台定时调度 goroutine 并等待退出。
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
	timer := time.NewTimer(s.nextDelay(ctx))
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			s.Tick(ctx)
		case <-s.wakeCh:
			s.Tick(ctx)
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
		timer.Reset(s.nextDelay(ctx))
	}
}

func (s *PluginScheduler) nextDelay(ctx context.Context) time.Duration {
	delay := s.pollInterval
	list, err := s.store.ListPluginSchedules(ctx)
	if err != nil || len(list) == 0 {
		return delay
	}
	d := time.Duration(list[0].FireAt-s.clock.Now().Unix()) * time.Second
	if d <= 0 {
		return 100 * time.Millisecond
	}
	if d < delay {
		return d
	}
	return delay
}

func (s *PluginScheduler) notifyWake() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}
