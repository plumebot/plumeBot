package memory

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"plumebot/internal/domain/entity"
)

func groupMsg(groupID, content string) entity.Message {
	return entity.Message{GroupID: groupID, MessageType: "group", Parts: textParts(content)}
}

// textParts 构造单文本内容段。
func textParts(content string) []entity.ContentPart {
	return []entity.ContentPart{{Type: entity.PartTypeText, Text: content}}
}

func TestWindowAppendAndGet(t *testing.T) {
	w := NewWindow()
	full, err := w.AppendMessage(context.Background(), groupMsg("g1", "hi"))
	if err != nil {
		t.Fatalf("追加失败: %v", err)
	}
	if full {
		t.Error("首条消息不应触发压缩信号")
	}
	got, err := w.GetWindow(context.Background(), "g1")
	if err != nil {
		t.Fatalf("读取窗口失败: %v", err)
	}
	if len(got) != 1 || got[0].PlainText() != "hi" {
		t.Errorf("窗口内容错误: %+v", got)
	}
}

func TestWindowPerGroupIsolation(t *testing.T) {
	w := NewWindow()
	w.AppendMessage(context.Background(), groupMsg("g1", "a"))
	w.AppendMessage(context.Background(), groupMsg("g2", "b"))

	g1, _ := w.GetWindow(context.Background(), "g1")
	g2, _ := w.GetWindow(context.Background(), "g2")
	if len(g1) != 1 || g1[0].PlainText() != "a" {
		t.Errorf("g1 窗口错误: %+v", g1)
	}
	if len(g2) != 1 || g2[0].PlainText() != "b" {
		t.Errorf("g2 窗口错误: %+v", g2)
	}
}

func TestWindowPrivateSessionKeyIsolated(t *testing.T) {
	w := NewWindow()
	// 私聊消息 GroupID 为空，按用户隔离，避免互相串窗。
	w.AppendMessage(context.Background(), entity.Message{UserID: "u1", MessageType: "private", Parts: textParts("a")})
	w.AppendMessage(context.Background(), entity.Message{UserID: "u2", MessageType: "private", Parts: textParts("b")})

	u1, _ := w.GetWindow(context.Background(), "private:u1")
	u2, _ := w.GetWindow(context.Background(), "private:u2")
	if len(u1) != 1 || u1[0].PlainText() != "a" {
		t.Errorf("u1 私聊窗口错误: %+v", u1)
	}
	if len(u2) != 1 || u2[0].PlainText() != "b" {
		t.Errorf("u2 私聊窗口错误: %+v", u2)
	}
}

// TestWindowAppendToSessionExplicitKey 显式会话键追加：消息自身 SessionKey 与目标会话不同
// （私聊 bot 回复场景：作者是 botID，目标会话是触发用户）仍入目标会话，自身会话不产生孤儿。
func TestWindowAppendToSessionExplicitKey(t *testing.T) {
	w := NewWindow()
	botMsg := entity.Message{
		MessageID: "self:1", UserID: "bot", MessageType: "private", Parts: textParts("ok"),
	}
	full, err := w.AppendToSession(context.Background(), "private:u1", botMsg)
	if err != nil {
		t.Fatalf("AppendToSession 失败: %v", err)
	}
	if full {
		t.Error("首条消息不应触发压缩信号")
	}

	u1, _ := w.GetWindow(context.Background(), "private:u1")
	if len(u1) != 1 || u1[0].UserID != "bot" || u1[0].PlainText() != "ok" {
		t.Errorf("目标会话应含 bot 回复: %+v", u1)
	}
	// 消息自身派生会话（"private:bot"）不应出现孤儿。
	if orphan, _ := w.GetWindow(context.Background(), "private:bot"); len(orphan) != 0 {
		t.Errorf("消息自身会话不应有内容（修复前 bot 回复进 private:bot 孤立会话）: %+v", orphan)
	}
}

func TestWindowReachesCapSignalsCompression(t *testing.T) {
	w := NewWindow()
	for i := 0; i < WindowCap-1; i++ {
		full, err := w.AppendMessage(context.Background(), groupMsg("g1", "m"))
		if err != nil {
			t.Fatalf("追加失败: %v", err)
		}
		if full {
			t.Fatalf("第 %d 条不应触发压缩信号", i+1)
		}
	}
	full, _ := w.AppendMessage(context.Background(), groupMsg("g1", "cap"))
	if !full {
		t.Error("达到上限时应触发压缩信号")
	}
}

func TestWindowEvictsOldestBeyondCap(t *testing.T) {
	w := NewWindow()
	for i := 1; i <= WindowCap+5; i++ {
		m := groupMsg("g1", "m")
		m.MessageID = strconv.Itoa(i)
		_, _ = w.AppendMessage(context.Background(), m)
	}
	got, _ := w.GetWindow(context.Background(), "g1")
	if len(got) != WindowCap {
		t.Fatalf("窗口长度 = %d, want %d", len(got), WindowCap)
	}
	// 最旧的 5 条被淘汰，窗口保留最新 WindowCap 条（MessageID 从 6 开始）。
	if got[0].MessageID != "6" || got[WindowCap-1].MessageID != strconv.Itoa(WindowCap+5) {
		t.Errorf("淘汰最旧消息错误: 首条 %q 末条 %q", got[0].MessageID, got[WindowCap-1].MessageID)
	}
}

func TestWindowGetWindowReturnsCopy(t *testing.T) {
	w := NewWindow()
	w.AppendMessage(context.Background(), groupMsg("g1", "a"))

	got, _ := w.GetWindow(context.Background(), "g1")
	got[0].Parts = textParts("mutated")
	again, _ := w.GetWindow(context.Background(), "g1")
	if again[0].PlainText() != "a" {
		t.Error("GetWindow 应返回副本，外部修改不应影响窗口内部数据")
	}
}

// TestWindowGetWindowDeepCopiesParts 深拷贝（B-040）：修改返回副本的 Parts 元素（如回填描述）
// 不影响窗口内部——组装/压缩各持独立快照，无逃逸数组竞态。
func TestWindowGetWindowDeepCopiesParts(t *testing.T) {
	w := NewWindow()
	m := groupMsg("g1", "a")
	m.MessageID = "m1"
	m.Parts = []entity.ContentPart{{Type: entity.PartTypeImage, URL: "http://x/1.png"}}
	w.AppendMessage(context.Background(), m)

	got, _ := w.GetWindow(context.Background(), "g1")
	got[0].Parts[0].Description = "描述"
	again, _ := w.GetWindow(context.Background(), "g1")
	if again[0].Parts[0].Description != "" {
		t.Error("GetWindow 应深拷贝 Parts，外部改描述不应影响窗口内部")
	}
}

// TestWindowBackfillParts 安全回填（B-040）：窗口锁内写回描述；命中/未命中/空 ID 语义。
func TestWindowBackfillParts(t *testing.T) {
	w := NewWindow()
	m := groupMsg("g1", "a")
	m.MessageID = "m1"
	w.AppendMessage(context.Background(), m)

	// 命中：写回窗口内部，下次 GetWindow 读到描述。
	parts := []entity.ContentPart{
		{Type: entity.PartTypeText, Text: "a"},
		{Type: entity.PartTypeImage, URL: "http://x/1.png", Description: "描述"},
	}
	w.BackfillParts(context.Background(), "g1", "m1", parts)
	got, _ := w.GetWindow(context.Background(), "g1")
	if len(got[0].Parts) != 2 || got[0].Parts[1].Description != "描述" {
		t.Errorf("回填后窗口应含描述: %+v", got[0].Parts)
	}

	// 未命中（消息不存在）：静默忽略，不新增。
	w.BackfillParts(context.Background(), "g1", "nope", parts)
	got, _ = w.GetWindow(context.Background(), "g1")
	if len(got) != 1 || len(got[0].Parts) != 2 {
		t.Errorf("未命中回填不应改动窗口: %+v", got)
	}

	// 空 messageID：直接忽略（与 describeMessage 空 ID 边角一致，B-041）。
	w.BackfillParts(context.Background(), "g1", "", parts)
	got, _ = w.GetWindow(context.Background(), "g1")
	if len(got) != 1 || len(got[0].Parts) != 2 {
		t.Errorf("空 ID 回填应忽略: %+v", got)
	}
}

// TestWindowBackfillPartsDeepCopies 回填应深拷贝（B-040 竞态修复）：调用方在回填后继续写/扩容
// parts 切片（describeMessage 逐图描述循环），不影响窗口内部——窗口不与该消息共享数组。
func TestWindowBackfillPartsDeepCopies(t *testing.T) {
	w := NewWindow()
	m := groupMsg("g1", "a")
	m.MessageID = "m1"
	w.AppendMessage(context.Background(), m)

	parts := []entity.ContentPart{{Type: entity.PartTypeImage, URL: "http://x/1.png", Description: "第一张"}}
	w.BackfillParts(context.Background(), "g1", "m1", parts)

	// 模拟 describeMessage 循环在回填后继续描述下一条图片：改写 + 扩容调用方 slice。
	parts[0].Description = "改后"
	parts = append(parts, entity.ContentPart{Type: entity.PartTypeImage, URL: "http://x/2.png", Description: "第二张"})

	got, _ := w.GetWindow(context.Background(), "g1")
	if len(got[0].Parts) != 1 || got[0].Parts[0].Description != "第一张" {
		t.Errorf("回填应深拷贝，调用方后续写/扩容不应影响窗口: %+v", got[0].Parts)
	}
}

func TestWindowRemoveByIDs(t *testing.T) {
	w := NewWindow()
	for i := 1; i <= 5; i++ {
		m := groupMsg("g1", "m")
		m.MessageID = strconv.Itoa(i)
		_, _ = w.AppendMessage(context.Background(), m)
	}

	removed, err := w.RemoveByIDs(context.Background(), "g1", []string{"2", "4"})
	if err != nil {
		t.Fatalf("移除失败: %v", err)
	}
	if removed != 2 {
		t.Errorf("应移除 2 条, 实际 %d", removed)
	}
	got, _ := w.GetWindow(context.Background(), "g1")
	if len(got) != 3 || got[0].MessageID != "1" || got[1].MessageID != "3" || got[2].MessageID != "5" {
		t.Errorf("窗口应保留 1/3/5, 实际: %+v", got)
	}
}

func TestWindowRemoveByIDsPreservesConcurrentAdds(t *testing.T) {
	w := NewWindow()
	// 批次 1~4 被压缩移除，5~6 是压缩期间并发追加的新消息（ID 不在批次内），应保留。
	for i := 1; i <= 6; i++ {
		m := groupMsg("g1", "m")
		m.MessageID = strconv.Itoa(i)
		_, _ = w.AppendMessage(context.Background(), m)
	}

	_, err := w.RemoveByIDs(context.Background(), "g1", []string{"1", "2", "3", "4"})
	if err != nil {
		t.Fatalf("移除失败: %v", err)
	}
	got, _ := w.GetWindow(context.Background(), "g1")
	if len(got) != 2 || got[0].MessageID != "5" || got[1].MessageID != "6" {
		t.Errorf("压缩期追加的新消息不应被移除, 实际: %+v", got)
	}
}

// TestWindowConcurrentSessions 并发操作不同会话（群 g0~g7）：每会话独立锁互不阻塞，
// 无数据竞态（-race 下执行），且各会话窗口隔离不串。单会话内仍保序。
func TestWindowConcurrentSessions(t *testing.T) {
	w := NewWindow()
	ctx := context.Background()
	const groups = 8
	const perGroup = 100

	var wg sync.WaitGroup
	for g := 0; g < groups; g++ {
		wg.Add(1)
		go func(group string) {
			defer wg.Done()
			for i := 0; i < perGroup; i++ {
				m := groupMsg(group, "m")
				m.MessageID = group + "-" + strconv.Itoa(i)
				if _, err := w.AppendMessage(ctx, m); err != nil {
					t.Errorf("会话 %s 追加失败: %v", group, err)
					return
				}
				if _, err := w.GetWindow(ctx, group); err != nil {
					t.Errorf("会话 %s 读取失败: %v", group, err)
					return
				}
			}
		}("g" + strconv.Itoa(g))
	}
	wg.Wait()

	for g := 0; g < groups; g++ {
		got, _ := w.GetWindow(ctx, "g"+strconv.Itoa(g))
		if len(got) != perGroup {
			t.Errorf("会话 %d 窗口长度 = %d, want %d", g, len(got), perGroup)
		}
	}
}

// TestWindowListSessions 列出活跃会话：空窗口返回空；多会话按键升序（稳定输出），
// 私聊独立键（private:QQ）与群聊并列。
func TestWindowListSessions(t *testing.T) {
	w := NewWindow()
	keys, err := w.ListSessions()
	if err != nil || len(keys) != 0 {
		t.Fatalf("空窗口应返回空键, 实际 %v %v", keys, err)
	}

	w.AppendMessage(context.Background(), groupMsg("b", "1"))
	w.AppendMessage(context.Background(), groupMsg("a", "2"))
	w.AppendMessage(context.Background(), entity.Message{UserID: "u1", MessageType: "private", Parts: textParts("x")})

	keys, err = w.ListSessions()
	if err != nil {
		t.Fatalf("列出会话失败: %v", err)
	}
	want := []string{"a", "b", "private:u1"}
	if len(keys) != len(want) {
		t.Fatalf("会话数 = %d, want %d (%v)", len(keys), len(want), keys)
	}
	for i := range want {
		if keys[i] != want[i] {
			t.Fatalf("会话键顺序错误, got %v want %v", keys, want)
		}
	}
}

func TestWindowIdleTTLExpiration(t *testing.T) {
	var clkMu sync.Mutex
	cur := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	w := NewWindow(
		WithWindowBounds(10*time.Second, 0),
		WithWindowClock(func() time.Time {
			clkMu.Lock()
			defer clkMu.Unlock()
			return cur
		}),
	)
	advance := func(d time.Duration) {
		clkMu.Lock()
		defer clkMu.Unlock()
		cur = cur.Add(d)
	}

	ctx := context.Background()
	_, _ = w.AppendMessage(ctx, groupMsg("g1", "old-1"))
	_, _ = w.AppendMessage(ctx, groupMsg("g2", "keep-1"))

	advance(5 * time.Second)
	if got, _ := w.GetWindow(ctx, "g2"); len(got) != 1 {
		t.Fatalf("g2 未过期前应可读, got=%+v", got)
	}

	advance(6 * time.Second) // g1 距写入已 11s（过期），g2 距读取仅 6s（存活）
	keys, _ := w.ListSessions()
	if len(keys) != 1 || keys[0] != "g2" {
		t.Fatalf("ListSessions 应仅返回未过期会话 g2, 实际=%v", keys)
	}
	if removed := w.PurgeExpired(); removed != 1 {
		t.Fatalf("PurgeExpired 应淘汰 1 个过期会话, 实际=%d", removed)
	}
	if w.SessionCount() != 1 {
		t.Fatalf("淘汰后 SessionCount 应=1, 实际=%d", w.SessionCount())
	}
	if got, _ := w.GetWindow(ctx, "g1"); len(got) != 0 {
		t.Fatalf("g1 淘汰后应为空窗, 实际=%+v", got)
	}

	// 再次写入 g1 应重建全新窗口，不包含过期旧消息。
	_, _ = w.AppendMessage(ctx, groupMsg("g1", "new-1"))
	got, _ := w.GetWindow(ctx, "g1")
	if len(got) != 1 || got[0].PlainText() != "new-1" {
		t.Fatalf("重新写入 g1 不应包含旧消息, 实际=%+v", got)
	}
}

func TestWindowMaxSessionsLRU(t *testing.T) {
	fixed := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	w := NewWindow(
		WithWindowBounds(0, 3),
		WithWindowClock(func() time.Time { return fixed }),
	)
	ctx := context.Background()
	_, _ = w.AppendMessage(ctx, groupMsg("g1", "1"))
	_, _ = w.AppendMessage(ctx, groupMsg("g2", "2"))
	_, _ = w.AppendMessage(ctx, groupMsg("g3", "3"))
	// 读一次 g1 提升其活跃序，此时最旧为 g2。
	_, _ = w.GetWindow(ctx, "g1")

	_, _ = w.AppendMessage(ctx, groupMsg("g4", "4"))
	if w.SessionCount() != 3 {
		t.Fatalf("超限淘汰后 SessionCount 应=3, 实际=%d", w.SessionCount())
	}
	if g2, _ := w.GetWindow(ctx, "g2"); len(g2) != 0 {
		t.Fatalf("最久未活跃的 g2 应被 LRU 淘汰, 实际=%+v", g2)
	}
	keys, _ := w.ListSessions()
	want := []string{"g1", "g3", "g4"}
	if len(keys) != len(want) {
		t.Fatalf("活跃会话数量不符: got=%v want=%v", keys, want)
	}
	for i := range want {
		if keys[i] != want[i] {
			t.Fatalf("活跃会话不符: got=%v want=%v", keys, want)
		}
	}
}

// TestWindowConcurrentTombstoneEviction 验证高并发读写、回填、裁剪与淘汰同时进行时，
// 墓碑重试机制保证零竞态且最新写入的消息绝不落入被删孤立切片而丢失。
func TestWindowConcurrentTombstoneEviction(t *testing.T) {
	w := NewWindow(WithWindowBounds(25*time.Millisecond, 4))
	ctx := context.Background()

	var wg sync.WaitGroup
	for g := 0; g < 12; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 60; i++ {
				sid := "s" + strconv.Itoa((id+i)%10)
				msg := groupMsg(sid, "msg")
				msg.MessageID = strconv.Itoa(id) + "-" + strconv.Itoa(i)
				if _, err := w.AppendToSession(ctx, sid, msg); err != nil {
					t.Errorf("AppendToSession 失败: %v", err)
					return
				}
				_, _ = w.GetWindow(ctx, sid)
				w.BackfillParts(ctx, sid, msg.MessageID, []entity.ContentPart{{Type: entity.PartTypeText, Text: "updated"}})
				if i%5 == 0 {
					_, _ = w.RemoveByIDs(ctx, sid, []string{msg.MessageID})
				}
			}
		}(g)
	}
	for p := 0; p < 2; p++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 40; i++ {
				w.PurgeExpired()
				time.Sleep(time.Millisecond)
			}
		}()
	}
	wg.Wait()

	w.PurgeExpired()
	if w.SessionCount() > 4 {
		t.Fatalf("并发淘汰后 SessionCount 应 <= 4, 实际=%d", w.SessionCount())
	}

	// 推进/等待超过 IdleTTL 清理全部会话后，再次追加同一会话键必须成功保留，不能写入墓碑孤立切片。
	time.Sleep(35 * time.Millisecond)
	w.PurgeExpired()
	if w.SessionCount() != 0 {
		t.Fatalf("全部闲置过期后 SessionCount 应=0, 实际=%d", w.SessionCount())
	}
	finalMsg := groupMsg("s0", "fresh-after-evict")
	finalMsg.MessageID = "final-1"
	if _, err := w.AppendToSession(ctx, "s0", finalMsg); err != nil {
		t.Fatalf("淘汰后重建写入失败: %v", err)
	}
	got, _ := w.GetWindow(ctx, "s0")
	if len(got) != 1 || got[0].MessageID != "final-1" {
		t.Fatalf("淘汰后重建写入消息丢失: %+v", got)
	}
}
