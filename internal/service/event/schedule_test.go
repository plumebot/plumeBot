package event

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/service/agent"
	"plumebot/internal/service/memory"
	"plumebot/internal/service/plugin"
	"plumebot/pkg/config"
)

// fakeClock 是可推进的测试时钟（避免真实 sleep）。
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock(t time.Time) *fakeClock { return &fakeClock{now: t} }

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// memScheduleStore 是内存实现的 domain.PluginScheduleStore，供 service 单测使用（遵守 service 不 import infra 规则）。
type memScheduleStore struct {
	mu            sync.Mutex
	rows          map[string]entity.PluginSchedule
	nextFireCalls atomic.Int64
	listDueCalls  atomic.Int64
	listAllCalls  atomic.Int64
}

func newMemScheduleStore() *memScheduleStore {
	return &memScheduleStore{rows: make(map[string]entity.PluginSchedule)}
}

func memScheduleKey(plugin, id string) string { return plugin + "\x00" + id }

func (m *memScheduleStore) UpsertPluginSchedule(_ context.Context, sch entity.PluginSchedule, maxPerPlugin, maxPerGroup int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := memScheduleKey(sch.Plugin, sch.ID)
	if _, exists := m.rows[k]; !exists {
		pluginCnt, groupCnt := 0, 0
		for _, r := range m.rows {
			if r.Plugin == sch.Plugin {
				pluginCnt++
				if r.GroupID == sch.GroupID {
					groupCnt++
				}
			}
		}
		if maxPerPlugin > 0 && pluginCnt >= maxPerPlugin {
			return fmt.Errorf("plugin limit %d: %w", maxPerPlugin, entity.ErrScheduleLimit)
		}
		if maxPerGroup > 0 && groupCnt >= maxPerGroup {
			return fmt.Errorf("group limit %d: %w", maxPerGroup, entity.ErrScheduleLimit)
		}
	}
	m.rows[k] = sch
	return nil
}

func (m *memScheduleStore) DeletePluginSchedule(_ context.Context, plugin, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rows, memScheduleKey(plugin, id))
	return nil
}

func (m *memScheduleStore) ClaimDuePluginSchedule(_ context.Context, plugin, id string, fireAt int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := memScheduleKey(plugin, id)
	r, ok := m.rows[k]
	if !ok || r.FireAt != fireAt {
		return false, nil
	}
	delete(m.rows, k)
	return true, nil
}

func (m *memScheduleStore) ListPluginSchedules(_ context.Context) ([]entity.PluginSchedule, error) {
	m.listAllCalls.Add(1)
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]entity.PluginSchedule, 0, len(m.rows))
	for _, r := range m.rows {
		out = append(out, r)
	}
	sortSchedules(out)
	return out, nil
}

func (m *memScheduleStore) ListDuePluginSchedules(_ context.Context, nowUnix int64) ([]entity.PluginSchedule, error) {
	m.listDueCalls.Add(1)
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []entity.PluginSchedule
	for _, r := range m.rows {
		if r.FireAt <= nowUnix {
			out = append(out, r)
		}
	}
	sortSchedules(out)
	return out, nil
}

func (m *memScheduleStore) NextPluginScheduleFireAt(_ context.Context) (int64, bool, error) {
	m.nextFireCalls.Add(1)
	m.mu.Lock()
	defer m.mu.Unlock()
	var earliest int64
	found := false
	for _, r := range m.rows {
		if !found || r.FireAt < earliest {
			earliest = r.FireAt
			found = true
		}
	}
	return earliest, found, nil
}

func (m *memScheduleStore) DeletePluginSchedulesByPlugin(_ context.Context, plugin string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for k, r := range m.rows {
		if r.Plugin == plugin {
			delete(m.rows, k)
			n++
		}
	}
	return n, nil
}

func sortSchedules(list []entity.PluginSchedule) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].FireAt != list[j].FireAt {
			return list[i].FireAt < list[j].FireAt
		}
		if list[i].Plugin != list[j].Plugin {
			return list[i].Plugin < list[j].Plugin
		}
		return list[i].ID < list[j].ID
	})
}

type stubPluginClient struct {
	fn func(context.Context, entity.PluginRequest) (entity.PluginResult, error)
}

func (s *stubPluginClient) Execute(ctx context.Context, req entity.PluginRequest) (entity.PluginResult, error) {
	return s.fn(ctx, req)
}
func (s *stubPluginClient) Close() {}

type sentRecord struct {
	session entity.Session
	reply   entity.Reply
}

type fakeSessionCtxProvider struct {
	mu   sync.Mutex
	sent []sentRecord
}

func (p *fakeSessionCtxProvider) SessionContext(ctx context.Context, session entity.Session) context.Context {
	return domain.WithSender(ctx, &sessionRecorderSender{p: p, session: session})
}

type sessionRecorderSender struct {
	p       *fakeSessionCtxProvider
	session entity.Session
}

func (s *sessionRecorderSender) Send(_ context.Context, r entity.Reply) error {
	s.p.mu.Lock()
	defer s.p.mu.Unlock()
	s.p.sent = append(s.p.sent, sentRecord{session: s.session, reply: r})
	return nil
}

func newSchedulerFixture(t *testing.T, plugFn func(context.Context, entity.PluginRequest) (entity.PluginResult, error)) (*EventService, *PluginScheduler, *memScheduleStore, *fakeClock, *fakeSessionCtxProvider, *fakeSender) {
	t.Helper()
	dir := t.TempDir()
	plugDir := filepath.Join(dir, "csstats")
	if err := os.MkdirAll(plugDir, 0o755); err != nil {
		t.Fatal(err)
	}
	meta, _ := json.Marshal(map[string]any{
		"name":     "csstats",
		"path":     "csstats.exe",
		"commands": []string{"team", "v1"},
	})
	if err := os.WriteFile(filepath.Join(plugDir, "plugin.json"), meta, 0o644); err != nil {
		t.Fatal(err)
	}
	plugSvc := plugin.NewPluginService(func(string) (plugin.PluginClient, error) {
		return &stubPluginClient{fn: plugFn}, nil
	})
	if err := plugSvc.Discover(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(plugSvc.Close)

	st := &tailStore{}
	svc := NewEventService(
		agent.NewAgentService(&fakeAgent{reply: "ok"}),
		memory.NewMemoryService(memory.NewWindow(), st, nil, memory.BuilderConfig{}),
		plugSvc,
		&fakeControl{},
		config.MiddlewareConfig{},
		"bot1",
		"mifi",
	)
	clk := newFakeClock(time.Unix(1700000000, 0))
	schStore := newMemScheduleStore()
	ctxProv := &fakeSessionCtxProvider{}
	sch := NewPluginScheduler(schStore, plugSvc, ctxProv, svc, SchedulerOptions{Clock: clk, PollInterval: time.Hour})
	svc.SetScheduler(sch)
	return svc, sch, schStore, clk, ctxProv, &fakeSender{}
}

// TestScheduleCommandToFireAndChained 验证：命令创建计划 → 到点回调 Trigger/ScheduleID/Session 正确 → 链式计划生效 → 一次性删除。
func TestScheduleCommandToFireAndChained(t *testing.T) {
	var seenReqs []entity.PluginRequest
	var clk *fakeClock
	var svc *EventService
	var sch *PluginScheduler
	var store *memScheduleStore
	var ctxProv *fakeSessionCtxProvider
	var cmdSender *fakeSender
	svc, sch, store, clk, ctxProv, cmdSender = newSchedulerFixture(t, func(_ context.Context, req entity.PluginRequest) (entity.PluginResult, error) {
		seenReqs = append(seenReqs, req)
		if req.Trigger == entity.TriggerSchedule {
			if req.ScheduleID == "team:1" {
				return entity.PluginResult{
					Reply: &entity.Reply{Segments: []entity.Segment{{Kind: entity.SegmentKindText, Text: "时间到"}}},
					Schedules: []entity.ScheduleOp{{
						Op:     entity.ScheduleOpCreate,
						ID:     "team:1:follow",
						FireAt: clk.Now().Unix() + 60,
					}},
				}, nil
			}
			return entity.PluginResult{
				Reply: &entity.Reply{Segments: []entity.Segment{{Kind: entity.SegmentKindText, Text: "二次提醒"}}},
			}, nil
		}
		return entity.PluginResult{
			Reply: &entity.Reply{Segments: []entity.Segment{
				{Kind: entity.SegmentKindText, Text: "已预约"},
				{Kind: entity.SegmentKindAt, Target: "10002"},
			}},
			Schedules: []entity.ScheduleOp{{
				Op:     entity.ScheduleOpCreate,
				ID:     "team:1",
				FireAt: clk.Now().Unix() + 120,
			}},
		}, nil
	})

	msg := entity.Message{
		MessageID:   "m1",
		GroupID:     "88888",
		UserID:      "10001",
		MessageType: "group",
		Parts:       []entity.ContentPart{{Type: entity.PartTypeText, Text: "/team 20:30"}},
	}
	handled, err := svc.dispatchCommand(withSender(cmdSender), msg)
	if err != nil || !handled || cmdSender.calls != 1 {
		t.Fatalf("命令分发失败: handled=%v err=%v calls=%d", handled, err, cmdSender.calls)
	}
	if seenReqs[0].Proto != entity.ProtoCurrent || seenReqs[0].Trigger != entity.TriggerCommand {
		t.Fatalf("命令请求 Proto/Trigger 错误: %+v", seenReqs[0])
	}

	// 未到期前 Tick 不触发
	clk.Advance(60 * time.Second)
	sch.Tick(context.Background())
	if len(ctxProv.sent) != 0 {
		t.Fatalf("未到期不应触发，实际发送 %d 次", len(ctxProv.sent))
	}

	// 到期后 Tick 触发 team:1，并声明链式计划 team:1:follow
	clk.Advance(60 * time.Second)
	sch.Tick(context.Background())
	if len(ctxProv.sent) != 1 || ctxProv.sent[0].reply.Segments[0].Text != "时间到" {
		t.Fatalf("到期回调未发送期望回复: %+v", ctxProv.sent)
	}
	cbReq := seenReqs[1]
	if cbReq.Proto != entity.ProtoCurrent || cbReq.Trigger != entity.TriggerSchedule || cbReq.ScheduleID != "team:1" ||
		cbReq.Command != "" || len(cbReq.Args) != 0 || cbReq.Session != (entity.Session{GroupID: "88888", UserID: "10001"}) {
		t.Fatalf("定时回调载荷错误: %+v", cbReq)
	}

	// team:1 已一次性删除；再次 Tick 在未到 follow 前不重复触发
	sch.Tick(context.Background())
	if len(ctxProv.sent) != 1 {
		t.Fatalf("已触发计划不应重复执行，实际 %d", len(ctxProv.sent))
	}

	// 推进 60s 触发链式计划
	clk.Advance(60 * time.Second)
	sch.Tick(context.Background())
	if len(ctxProv.sent) != 2 || ctxProv.sent[1].reply.Segments[0].Text != "二次提醒" || ctxProv.sent[1].session.GroupID != "88888" {
		t.Fatalf("链式计划触发异常: %+v", ctxProv.sent)
	}
	rem, _ := store.ListPluginSchedules(context.Background())
	if len(rem) != 0 {
		t.Fatalf("所有计划完成后应清空，剩余 %+v", rem)
	}
}

// TestScheduleValidationAndQuotas 验证时间窗口、单批容错、覆盖、幂等取消、配额与按插件清理。
func TestScheduleValidationAndQuotas(t *testing.T) {
	_, sch, store, clk, _, _ := newSchedulerFixture(t, func(context.Context, entity.PluginRequest) (entity.PluginResult, error) {
		return entity.PluginResult{}, nil
	})
	ctx := context.Background()
	now := clk.Now().Unix()
	sess := entity.Session{GroupID: "g1", UserID: "u1"}

	// 同批包含过近(<30s)、过远(>7d)、合法与幂等 cancel：失败不阻塞后续合法项
	sch.Apply(ctx, "csstats", sess, []entity.ScheduleOp{
		{Op: entity.ScheduleOpCreate, ID: "too-soon", FireAt: now + 29},
		{Op: entity.ScheduleOpCreate, ID: "too-far", FireAt: now + int64(7*24*time.Hour/time.Second) + 1},
		{Op: entity.ScheduleOpCreate, ID: "ok-1", FireAt: now + 30},
		{Op: entity.ScheduleOpCancel, ID: "never-existed"},
	})
	list, _ := store.ListPluginSchedules(ctx)
	if len(list) != 1 || list[0].ID != "ok-1" || list[0].GroupID != "g1" || list[0].UserID != "u1" {
		t.Fatalf("计划过滤/会话绑定不符合预期: %+v", list)
	}

	// 覆盖同 ID
	sch.Apply(ctx, "csstats", sess, []entity.ScheduleOp{
		{Op: entity.ScheduleOpCreate, ID: "ok-1", FireAt: now + 90},
	})
	list, _ = store.ListPluginSchedules(ctx)
	if len(list) != 1 || list[0].FireAt != now+90 {
		t.Fatalf("同 ID 应覆盖更新: %+v", list)
	}

	// 同群上限 20 条
	var ops []entity.ScheduleOp
	for i := 2; i <= 21; i++ {
		ops = append(ops, entity.ScheduleOp{Op: entity.ScheduleOpCreate, ID: fmt.Sprintf("g-%d", i), FireAt: now + int64(100+i)})
	}
	sch.Apply(ctx, "csstats", sess, ops)
	list, _ = store.ListPluginSchedules(ctx)
	if len(list) != maxSchedulesPerPluginGroup {
		t.Fatalf("每群上限应为 %d，实际 %d", maxSchedulesPerPluginGroup, len(list))
	}

	// 另一插件不受影响，且 PurgePluginSchedules 只删指定插件
	sch.Apply(ctx, "other", sess, []entity.ScheduleOp{{Op: entity.ScheduleOpCreate, ID: "keep", FireAt: now + 100}})
	n, err := sch.PurgePluginSchedules(ctx, "csstats")
	if err != nil || n != maxSchedulesPerPluginGroup {
		t.Fatalf("Purge 失败: n=%d err=%v", n, err)
	}
	list, _ = store.ListPluginSchedules(ctx)
	if len(list) != 1 || list[0].Plugin != "other" {
		t.Fatalf("Purge 后应仅剩 other: %+v", list)
	}
}

// TestScheduleRecoverOnStartAndErrors 验证重启补发窗口（≤10m 补发、>10m 丢弃）与回调失败不重试。
func TestScheduleRecoverOnStartAndErrors(t *testing.T) {
	var fired []string
	_, sch, store, clk, ctxProv, _ := newSchedulerFixture(t, func(_ context.Context, req entity.PluginRequest) (entity.PluginResult, error) {
		fired = append(fired, req.ScheduleID)
		if req.ScheduleID == "err-job" {
			return entity.PluginResult{}, errors.New("boom")
		}
		return entity.PluginResult{Reply: &entity.Reply{Segments: []entity.Segment{{Kind: entity.SegmentKindText, Text: req.ScheduleID}}}}, nil
	})
	ctx := context.Background()
	now := clk.Now().Unix()

	_ = store.UpsertPluginSchedule(ctx, entity.PluginSchedule{Plugin: "csstats", ID: "catchup-5m", FireAt: now - 300, GroupID: "g1", UserID: "u1"}, 200, 20)
	_ = store.UpsertPluginSchedule(ctx, entity.PluginSchedule{Plugin: "csstats", ID: "stale-11m", FireAt: now - 660, GroupID: "g1", UserID: "u1"}, 200, 20)
	_ = store.UpsertPluginSchedule(ctx, entity.PluginSchedule{Plugin: "csstats", ID: "err-job", FireAt: now - 60, GroupID: "g1", UserID: "u1"}, 200, 20)
	_ = store.UpsertPluginSchedule(ctx, entity.PluginSchedule{Plugin: "missing", ID: "unloaded", FireAt: now - 60, GroupID: "g1", UserID: "u1"}, 200, 20)
	_ = store.UpsertPluginSchedule(ctx, entity.PluginSchedule{Plugin: "csstats", ID: "future", FireAt: now + 600, GroupID: "g1", UserID: "u1"}, 200, 20)

	sch.RecoverOnStart(ctx)

	if len(ctxProv.sent) != 1 || ctxProv.sent[0].reply.Segments[0].Text != "catchup-5m" {
		t.Fatalf("应只补发 catchup-5m: %+v", ctxProv.sent)
	}
	// stale-11m 不应回调插件
	for _, id := range fired {
		if id == "stale-11m" {
			t.Fatal("超时 >10 分钟的计划不应回调插件")
		}
	}
	// 失败与未加载插件的计划也应被删除不重试，只剩 future
	rem, _ := store.ListPluginSchedules(ctx)
	if len(rem) != 1 || rem[0].ID != "future" {
		t.Fatalf("恢复后应只剩 future: %+v", rem)
	}
}

// TestScheduleV1CompatAndLifecycle 验证 v0.1 风格结果不变以及 Start/Close 无泄漏退出。
func TestScheduleV1CompatAndLifecycle(t *testing.T) {
	svc, sch, _, _, _, cmdSender := newSchedulerFixture(t, func(context.Context, entity.PluginRequest) (entity.PluginResult, error) {
		return entity.PluginResult{Reply: &entity.Reply{At: "sender", Segments: []entity.Segment{{Kind: entity.SegmentKindText, Text: "v1 ok"}}}}, nil
	})
	sch.Start(context.Background())
	defer sch.Close()

	handled, err := svc.dispatchCommand(withSender(cmdSender), entity.Message{
		MessageID: "m1", GroupID: "g1", UserID: "u1", MessageType: "group",
		Parts: []entity.ContentPart{{Type: entity.PartTypeText, Text: "/v1"}},
	})
	if err != nil || !handled || cmdSender.calls != 1 || cmdSender.last.Segments[0].Text != "v1 ok" {
		t.Fatalf("v1 兼容失败: handled=%v err=%v calls=%d last=%+v", handled, err, cmdSender.calls, cmdSender.last)
	}
	if err := sch.Close(); err != nil {
		t.Fatalf("Close 失败: %v", err)
	}
}

// TestScheduleEmptyTableZeroPollingAndWakeOnApply 验证空表期间零周期轮询，新增计划后立即唤醒并触发，清空后重新进入零轮询。
func TestScheduleEmptyTableZeroPollingAndWakeOnApply(t *testing.T) {
	fired := make(chan string, 2)
	_, _, store, clk, _, _ := newSchedulerFixture(t, func(_ context.Context, req entity.PluginRequest) (entity.PluginResult, error) {
		if req.Trigger == entity.TriggerSchedule {
			fired <- req.ScheduleID
		}
		return entity.PluginResult{}, nil
	})
	// 重新构造带短 PollInterval 的调度器，以放大检验空表期是否发生周期轮询。
	dir := t.TempDir()
	plugDir := filepath.Join(dir, "csstats")
	if err := os.MkdirAll(plugDir, 0o755); err != nil {
		t.Fatal(err)
	}
	meta, _ := json.Marshal(map[string]any{"name": "csstats", "path": "csstats.exe", "commands": []string{"team"}})
	if err := os.WriteFile(filepath.Join(plugDir, "plugin.json"), meta, 0o644); err != nil {
		t.Fatal(err)
	}
	plugSvc := plugin.NewPluginService(func(string) (plugin.PluginClient, error) {
		return &stubPluginClient{fn: func(_ context.Context, req entity.PluginRequest) (entity.PluginResult, error) {
			if req.Trigger == entity.TriggerSchedule {
				fired <- req.ScheduleID
			}
			return entity.PluginResult{}, nil
		}}, nil
	})
	if err := plugSvc.Discover(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(plugSvc.Close)

	sch := NewPluginScheduler(store, plugSvc, &fakeSessionCtxProvider{}, nil, SchedulerOptions{
		Clock:        clk,
		PollInterval: 15 * time.Millisecond,
	})
	sch.Start(context.Background())
	defer sch.Close()

	// 等待启动完成首查并进入空表休眠。
	deadline := time.Now().Add(time.Second)
	for store.nextFireCalls.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	afterStartNext := store.nextFireCalls.Load()
	time.Sleep(90 * time.Millisecond)

	if got := store.listDueCalls.Load(); got != 0 {
		t.Fatalf("空表休眠期不应查询 ListDuePluginSchedules，实际=%d", got)
	}
	if got := store.listAllCalls.Load(); got != 0 {
		t.Fatalf("空表休眠期不应查询 ListPluginSchedules，实际=%d", got)
	}
	if got := store.nextFireCalls.Load(); got != afterStartNext {
		t.Fatalf("空表休眠期不应周期轮询 NextPluginScheduleFireAt: start=%d after90ms=%d", afterStartNext, got)
	}

	// 新增计划应立即唤醒调度器，推进虚拟时钟后按期触发并重新回落至空表休眠。
	sch.Apply(context.Background(), "csstats", entity.Session{GroupID: "g1", UserID: "u1"}, []entity.ScheduleOp{{
		Op:     entity.ScheduleOpCreate,
		ID:     "wake-job",
		FireAt: clk.Now().Unix() + 60,
	}})
	clk.Advance(61 * time.Second)

	select {
	case id := <-fired:
		if id != "wake-job" {
			t.Fatalf("触发计划 ID 异常: %q", id)
		}
	case <-time.After(time.Second):
		t.Fatal("Apply 后调度器未及时唤醒触发计划")
	}

	// 触发清空后应恢复零轮询。
	time.Sleep(30 * time.Millisecond)
	afterFireNext := store.nextFireCalls.Load()
	afterFireDue := store.listDueCalls.Load()
	time.Sleep(80 * time.Millisecond)
	if store.nextFireCalls.Load() != afterFireNext || store.listDueCalls.Load() != afterFireDue {
		t.Fatalf("计划执行清空后应恢复空表零轮询: next %d->%d due %d->%d",
			afterFireNext, store.nextFireCalls.Load(), afterFireDue, store.listDueCalls.Load())
	}
}

// TestScheduleDefaultExactDelayWithout15sClamp 验证生产默认配置下按 fire_at - now 精确休眠，不再被 15s 截断。
func TestScheduleDefaultExactDelayWithout15sClamp(t *testing.T) {
	ctx := context.Background()
	clk := newFakeClock(time.Unix(1700000000, 0))
	store := newMemScheduleStore()
	sch := NewPluginScheduler(store, nil, nil, nil, SchedulerOptions{Clock: clk})

	if delay, hasNext := sch.stepAndNextDelay(ctx); hasNext || delay != 0 {
		t.Fatalf("空表应进入无定时器休眠: delay=%v hasNext=%v", delay, hasNext)
	}

	now := clk.Now().Unix()
	sch.Apply(ctx, "csstats", entity.Session{GroupID: "g1", UserID: "u1"}, []entity.ScheduleOp{{
		Op:     entity.ScheduleOpCreate,
		ID:     "exact-2m",
		FireAt: now + 120,
	}})
	if delay, hasNext := sch.stepAndNextDelay(ctx); !hasNext || delay != 120*time.Second {
		t.Fatalf("2 分钟后的计划应按 fire_at - now 精确休眠，期望 2m0s，实际 delay=%v hasNext=%v", delay, hasNext)
	}

	sch.Apply(ctx, "csstats", entity.Session{GroupID: "g1", UserID: "u1"}, []entity.ScheduleOp{{
		Op:     entity.ScheduleOpCreate,
		ID:     "exact-2m",
		FireAt: now + 3600,
	}})
	if delay, hasNext := sch.stepAndNextDelay(ctx); !hasNext || delay != defaultScheduleMaxSleep {
		t.Fatalf("远期计划应受挂钟漂移兜底上限 %v 约束，实际 delay=%v hasNext=%v", defaultScheduleMaxSleep, delay, hasNext)
	}
}
