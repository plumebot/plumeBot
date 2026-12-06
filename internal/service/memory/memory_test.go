package memory

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

// TestMain 初始化全局 logger（error 级，避免画像加载失败日志触发 nil 指针）。
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "plumebot-test-logs")
	if err != nil {
		panic(err)
	}
	defer os.RemoveAll(dir)
	logger.Init(logger.Config{Level: "error", Dir: dir})
	os.Exit(m.Run())
}

// fakeStorage 嵌入 domain.Storage 接口，实现 PersistMessage / ProfileCache / SummaryStore 用到的几个方法。
// 其余方法嵌入 nil 接口，调用即 panic（但本测试不会调用）。
type fakeStorage struct {
	domain.Storage
	mu        sync.Mutex
	saved     []entity.Message
	groupProf map[string]*entity.GroupProfile
	groupGets int // 群画像查询次数

	archived   []entity.Summary // SaveSummary 落库的归档摘要
	groupMeta  []string
	memberMeta []string
	saveErr    error
	listErr    error
	respectCtx bool

	getProfStarted chan struct{}
	getProfBlock   chan struct{}
}

func (f *fakeStorage) SaveMessage(_ context.Context, _ string, msg entity.Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saved = append(f.saved, msg)
	return nil
}

func (f *fakeStorage) UpsertChatGroupMeta(_ context.Context, groupID, name string, _ int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.groupMeta = append(f.groupMeta, groupID+":"+name)
	return nil
}

func (f *fakeStorage) UpsertChatMemberMeta(_ context.Context, groupID, userID, displayName string, _ int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.memberMeta = append(f.memberMeta, groupID+"|"+userID+":"+displayName)
	return nil
}

func (f *fakeStorage) GetGroupProfile(_ context.Context, groupID string) (*entity.GroupProfile, error) {
	f.mu.Lock()
	f.groupGets++
	started := f.getProfStarted
	block := f.getProfBlock
	f.mu.Unlock()

	if started != nil {
		select {
		case started <- struct{}{}:
		default:
		}
	}
	if block != nil {
		<-block
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.groupProf[groupID]; ok {
		return p, nil
	}
	return nil, entity.ErrNotFound
}

func (f *fakeStorage) SaveSummary(ctx context.Context, sum entity.Summary) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.respectCtx && ctx.Err() != nil {
		return ctx.Err()
	}
	if f.saveErr != nil {
		return f.saveErr
	}
	for i := range f.archived {
		if f.archived[i].ChatID == sum.ChatID && f.archived[i].Seq == sum.Seq {
			f.archived[i] = sum
			return nil
		}
	}
	f.archived = append(f.archived, sum)
	return nil
}

func (f *fakeStorage) ListSummaries(ctx context.Context, chatID string, limit int) ([]entity.Summary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.respectCtx && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if f.listErr != nil {
		return nil, f.listErr
	}
	var out []entity.Summary
	for i := len(f.archived) - 1; i >= 0; i-- {
		if f.archived[i].ChatID == chatID {
			out = append(out, f.archived[i])
			if len(out) == limit {
				break
			}
		}
	}
	// 反转回正序（旧→新），与 sqlite 实现一致。
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

// fakeSummarizer 返回预设输出的假摘要器；results 耗尽后返回默认 JSON。
// errAt 指定在第 N 次调用时返回 err；errAt=0 时若设置了 err，则每次调用都返回 err。
type fakeSummarizer struct {
	mu        sync.Mutex
	results   []string // 依次返回的模型输出
	calls     int
	err       error
	errAt     int           // 第 N 次调用时返回 err（0 = 不按次数触发）
	startedCh chan struct{} // 非空时在进入 Summarize 时关闭（仅首次）或发信号
	blockCh   chan struct{} // 非空时阻塞等待其关闭
	waitCtx   bool          // true 时在等待 blockCh 期间响应 ctx.Done()
}

func (f *fakeSummarizer) Summarize(ctx context.Context, _ string, _ string) (string, error) {
	f.mu.Lock()
	f.calls++
	callNo := f.calls
	startedCh := f.startedCh
	blockCh := f.blockCh
	waitCtx := f.waitCtx
	f.mu.Unlock()

	if startedCh != nil {
		select {
		case startedCh <- struct{}{}:
		default:
		}
	}
	if blockCh != nil {
		if waitCtx {
			select {
			case <-blockCh:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		} else {
			<-blockCh
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.errAt > 0 {
		if callNo == f.errAt {
			return "", f.err
		}
	} else if f.err != nil {
		return "", f.err
	}
	if len(f.results) > 0 {
		r := f.results[0]
		f.results = f.results[1:]
		return r, nil
	}
	return `{"summary":"s","keywords":["k"],"decisions":["d"]}`, nil
}

func TestPersistMessageWritesWindowAndStorage(t *testing.T) {
	store := &fakeStorage{}
	svc := NewMemoryService(NewWindow(), store, &fakeSummarizer{}, BuilderConfig{})
	msg := groupMsg("g1", "hi")

	full, err := svc.PersistMessage(context.Background(), msg)
	if err != nil {
		t.Fatalf("持久化失败: %v", err)
	}
	if full {
		t.Error("首条消息不应触发压缩")
	}
	if len(store.saved) != 1 || store.saved[0].PlainText() != "hi" {
		t.Errorf("SQLite 未收到消息: %+v", store.saved)
	}
	got, _ := svc.GetWindow(context.Background(), "g1")
	if len(got) != 1 {
		t.Errorf("窗口应包含消息: %+v", got)
	}
	// 持久化同时触达画像缓存：群画像被缓存（无画像也缓存为已查询）。
	if _, ok := svc.GetGroupProfile("g1"); !ok {
		t.Error("持久化应触达群画像缓存")
	}
}

func TestPersistMessageSignalsCompressionAtCap(t *testing.T) {
	store := &fakeStorage{}
	svc := NewMemoryService(NewWindow(), store, &fakeSummarizer{}, BuilderConfig{})
	for i := 0; i < WindowCap; i++ {
		full, err := svc.PersistMessage(context.Background(), groupMsg("g1", "m"))
		if err != nil {
			t.Fatalf("持久化失败: %v", err)
		}
		if i == WindowCap-1 && !full {
			t.Error("达到上限时应触发压缩信号")
		}
	}
	if len(store.saved) != WindowCap {
		t.Errorf("SQLite 应持久化 %d 条, 实际 %d", WindowCap, len(store.saved))
	}
}

// TestPersistMessageToSessionExplicitSession 持久化到显式会话（私聊 bot 回复场景）：消息作者（botID）
// 自身 SessionKey 派生 "private:bot"，目标会话为触发用户 "private:u1"，应入目标会话且自身会话无孤儿。
func TestPersistMessageToSessionExplicitSession(t *testing.T) {
	store := &fakeStorage{}
	svc := NewMemoryService(NewWindow(), store, &fakeSummarizer{}, BuilderConfig{})
	botMsg := entity.Message{
		MessageID: "self:1", UserID: "bot", MessageType: "private", Parts: textParts("ok"),
	}
	full, err := svc.PersistMessageToSession(context.Background(), "private:u1", botMsg)
	if err != nil {
		t.Fatalf("持久化失败: %v", err)
	}
	if full {
		t.Error("首条消息不应触发压缩信号")
	}
	win, _ := svc.GetWindow(context.Background(), "private:u1")
	if len(win) != 1 || win[0].UserID != "bot" {
		t.Errorf("目标会话应含 bot 回复: %+v", win)
	}
	if own, _ := svc.GetWindow(context.Background(), "private:bot"); len(own) != 0 {
		t.Errorf("消息自身会话不应产生孤儿: %+v", own)
	}
	if len(store.saved) != 1 || store.saved[0].MessageID != "self:1" {
		t.Errorf("SQLite 应持久化 bot 回复: %+v", store.saved)
	}
}

// TestMemoryServiceCloseDrainsCompressionAndFlushesSummaries 验证 MemoryService.Close 会阻塞等待在途异步压缩完成，
// 并将未归档的热链摘要安全刷盘，同时拒绝关闭后的新压缩触发。
func TestMemoryServiceCloseDrainsCompressionAndFlushesSummaries(t *testing.T) {
	store := &fakeStorage{}
	started := make(chan struct{}, 1)
	block := make(chan struct{})
	sum := &fakeSummarizer{
		startedCh: started,
		blockCh:   block,
		results:   []string{`{"summary":"排空摘要","keywords":["drain"],"decisions":[]}`},
	}

	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	w := NewWindow(WithWindowBounds(time.Hour, 10), WithWindowClock(func() time.Time { return now }))
	svc := NewMemoryServiceWithOptions(
		w,
		store,
		sum,
		BuilderConfig{},
		nil,
		WithServiceClock(func() time.Time { return now }),
		WithProfileBounds(time.Hour, 10),
		WithSummaryBounds(time.Hour, 10),
	)

	for i := 1; i <= WindowCap; i++ {
		m := groupMsg("g1", "m")
		m.MessageID = string(rune('a' + (i % 26))) + "-" + string(rune('0'+(i/26)))
		if _, err := svc.PersistMessage(context.Background(), m); err != nil {
			t.Fatalf("持久化失败: %v", err)
		}
	}

	svc.Compress(context.Background(), groupMsg("g1", "trigger"))
	<-started

	closeDone := make(chan error, 1)
	go func() {
		closeDone <- svc.Close()
	}()

	select {
	case err := <-closeDone:
		t.Fatalf("在途压缩未完成前 Close 不应提前返回: err=%v", err)
	case <-time.After(30 * time.Millisecond):
	}

	close(block)
	if err := <-closeDone; err != nil {
		t.Fatalf("Close 返回失败: %v", err)
	}

	store.mu.Lock()
	archivedLen := len(store.archived)
	store.mu.Unlock()
	if archivedLen != 1 || store.archived[0].Text != "排空摘要" {
		t.Fatalf("Close 应等待压缩完成并刷盘摘要, 实际 archived=%+v", store.archived)
	}

	// 关闭后再触发压缩应被静默忽略，不再调用摘要器。
	svc.Compress(context.Background(), groupMsg("g1", "after-close"))
	svc.WaitCompression()
	sum.mu.Lock()
	calls := sum.calls
	sum.mu.Unlock()
	if calls != 1 {
		t.Fatalf("Close 后不应再触发新压缩, calls=%d", calls)
	}
}

// TestMemoryServiceCloseDrainsWhenCallerContextCanceled 验证入站请求/连接器 worker 的 ctx 提前取消时，
// 在途异步压缩不会被误中断，仍能在 MemoryService.Close 中完整排空并刷盘摘要。
func TestMemoryServiceCloseDrainsWhenCallerContextCanceled(t *testing.T) {
	store := &fakeStorage{}
	started := make(chan struct{}, 1)
	block := make(chan struct{})
	sum := &fakeSummarizer{
		startedCh: started,
		blockCh:   block,
		waitCtx:   true,
		results:   []string{`{"summary":"取消隔离摘要","keywords":["drain"],"decisions":[]}`},
	}

	svc := NewMemoryServiceWithOptions(
		NewWindow(),
		store,
		sum,
		BuilderConfig{},
		nil,
		WithServiceDrainTimeout(2*time.Second),
	)

	for i := 1; i <= WindowCap; i++ {
		m := groupMsg("g-cancel", "m")
		m.MessageID = string(rune('a'+(i%26))) + "-" + string(rune('0'+(i/26)))
		if _, err := svc.PersistMessage(context.Background(), m); err != nil {
			t.Fatalf("持久化失败: %v", err)
		}
	}

	reqCtx, reqCancel := context.WithCancel(logger.Context(context.Background(), logger.S("trace_id", "group:g-cancel")))
	svc.Compress(reqCtx, groupMsg("g-cancel", "trigger"))
	<-started

	// 模拟入口/连接器在 MemoryService.Close 之前取消请求 ctx。
	reqCancel()
	time.Sleep(30 * time.Millisecond)

	close(block)
	if err := svc.Close(); err != nil {
		t.Fatalf("Close 返回失败: %v", err)
	}

	store.mu.Lock()
	archivedLen := len(store.archived)
	var archivedText string
	if archivedLen > 0 {
		archivedText = store.archived[0].Text
	}
	store.mu.Unlock()
	if archivedLen != 1 || archivedText != "取消隔离摘要" {
		t.Fatalf("上游 ctx 取消不应中断异步压缩排空落盘, archived=%+v", store.archived)
	}
}

// TestMemoryServiceCloseCancelsHungSummarizerOnDrainTimeout 验证当外部 LLM 摘要调用挂起超过排空超时时，
// MemoryService.Close 会主动取消在途压缩请求并安全退出，且不裁剪窗口消息。
func TestMemoryServiceCloseCancelsHungSummarizerOnDrainTimeout(t *testing.T) {
	store := &fakeStorage{}
	started := make(chan struct{}, 1)
	block := make(chan struct{})
	sum := &fakeSummarizer{
		startedCh: started,
		blockCh:   block,
		waitCtx:   true,
	}

	w := NewWindow()
	svc := NewMemoryServiceWithOptions(
		w,
		store,
		sum,
		BuilderConfig{},
		nil,
		WithServiceDrainTimeout(30*time.Millisecond),
	)

	for i := 1; i <= WindowCap; i++ {
		m := groupMsg("g-hung", "m")
		m.MessageID = string(rune('a'+(i%26))) + "-" + string(rune('0'+(i/26)))
		if _, err := svc.PersistMessage(context.Background(), m); err != nil {
			t.Fatalf("持久化失败: %v", err)
		}
	}

	svc.Compress(context.Background(), groupMsg("g-hung", "trigger"))
	<-started

	start := time.Now()
	err := svc.Close()
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("超时排空应返回 context.DeadlineExceeded, 实际=%v", err)
	}
	if elapsed > time.Second {
		t.Fatalf("超时取消应快速退出, 实际耗时=%v", elapsed)
	}
	win, _ := svc.GetWindow(context.Background(), "g-hung")
	if len(win) != WindowCap {
		t.Fatalf("取消压缩后不应裁剪窗口消息, 实际=%d", len(win))
	}
}

func TestPersistMessageTracksDirectoryMetaWithThrottle(t *testing.T) {
	now := time.Unix(1700000000, 0)
	store := &fakeStorage{}
	svc := NewMemoryServiceWithOptions(
		NewWindow(),
		store,
		nil,
		BuilderConfig{},
		nil,
		WithServiceClock(func() time.Time { return now }),
	)
	ctx := context.Background()

	// 首条群消息 → 写群与成员元数据。
	if _, err := svc.PersistMessage(ctx, entity.Message{
		MessageID: "m1", GroupID: "g1", UserID: "u1", SenderName: "小明",
		MessageType: "group", Timestamp: 100,
		Parts: []entity.ContentPart{{Type: entity.PartTypeText, Text: "hi"}},
	}); err != nil {
		t.Fatal(err)
	}
	// 同群同用户同昵称在节流窗口内再次发言 → 不重复落库。
	if _, err := svc.PersistMessage(ctx, entity.Message{
		MessageID: "m2", GroupID: "g1", UserID: "u1", SenderName: "小明",
		MessageType: "group", Timestamp: 110,
		Parts: []entity.ContentPart{{Type: entity.PartTypeText, Text: "hi2"}},
	}); err != nil {
		t.Fatal(err)
	}
	if len(store.groupMeta) != 1 || len(store.memberMeta) != 1 {
		t.Fatalf("节流窗口内不应重复落库: group=%v member=%v", store.groupMeta, store.memberMeta)
	}

	// 成员改名 → 立即刷新成员元数据。
	if _, err := svc.PersistMessage(ctx, entity.Message{
		MessageID: "m3", GroupID: "g1", UserID: "u1", SenderName: "大明",
		MessageType: "group", Timestamp: 120,
		Parts: []entity.ContentPart{{Type: entity.PartTypeText, Text: "改名了"}},
	}); err != nil {
		t.Fatal(err)
	}
	if len(store.memberMeta) != 2 || store.memberMeta[1] != "g1|u1:大明" {
		t.Fatalf("昵称变更应立即同步: %v", store.memberMeta)
	}

	// bot 自身 self: 回复不计入用户目录。
	if _, err := svc.PersistMessageToSession(ctx, "g1", entity.Message{
		MessageID: "self:1", GroupID: "g1", UserID: "bot", SenderName: "PlumeBot",
		MessageType: "group", Timestamp: 130,
		Parts: []entity.ContentPart{{Type: entity.PartTypeText, Text: "reply"}},
	}); err != nil {
		t.Fatal(err)
	}
	if len(store.memberMeta) != 2 {
		t.Fatalf("self 回复不应写入成员目录: %v", store.memberMeta)
	}
}
