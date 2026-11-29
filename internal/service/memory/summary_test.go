package memory

import (
	"context"
	"errors"
	"testing"
	"time"

	"plumebot/internal/domain/entity"
)

func TestSummaryAppendAssignsSeq(t *testing.T) {
	store := &fakeStorage{}
	ss := NewSummaryStore(store)

	s1 := ss.Append(context.Background(), "g1", "第一段", nil, nil, nil, nil)
	s2 := ss.Append(context.Background(), "g1", "第二段", nil, nil, nil, nil)
	if s1.Seq != 1 || s2.Seq != 2 {
		t.Errorf("seq 应递增, 实际 %d, %d", s1.Seq, s2.Seq)
	}

	got := ss.GetAll(context.Background(), "g1")
	if len(got) != 2 || got[0].Text != "第一段" || got[1].Text != "第二段" {
		t.Errorf("热链应按旧→新保存, 实际: %+v", got)
	}
	if len(store.archived) != 0 {
		t.Errorf("新追加的摘要不应立即归档, 实际 %d 条", len(store.archived))
	}
}

func TestSummaryStorePerChatIsolation(t *testing.T) {
	ss := NewSummaryStore(&fakeStorage{})
	ss.Append(context.Background(), "g1", "g1 内容", nil, nil, nil, nil)
	ss.Append(context.Background(), "g2", "g2 内容", nil, nil, nil, nil)

	g1 := ss.GetAll(context.Background(), "g1")
	g2 := ss.GetAll(context.Background(), "g2")
	if len(g1) != 1 || len(g2) != 1 {
		t.Errorf("会话热链应互相隔离, g1=%d g2=%d", len(g1), len(g2))
	}
}

func TestSummaryReplaceWithFusedArchivesOld(t *testing.T) {
	store := &fakeStorage{}
	ss := NewSummaryStore(store)
	ss.Append(context.Background(), "g1", "a", nil, nil, nil, nil)
	ss.Append(context.Background(), "g1", "b", nil, nil, nil, nil)

	fused := ss.ReplaceWithFused(context.Background(), "g1", "融合", []string{"k"}, []string{"d"}, nil, nil)
	if fused.Seq != 3 || fused.Text != "融合" {
		t.Errorf("融合摘要 seq 应续号=3, 实际 %+v", fused)
	}
	got := ss.GetAll(context.Background(), "g1")
	if len(got) != 1 || got[0].Text != "融合" {
		t.Errorf("热链应只剩融合摘要, 实际: %+v", got)
	}
	if len(store.archived) != 2 {
		t.Errorf("被覆盖的 2 条摘要应归档, 实际 %d 条", len(store.archived))
	}
}

func TestSummaryEvictOldestArchives(t *testing.T) {
	store := &fakeStorage{}
	ss := NewSummaryStore(store)
	ss.Append(context.Background(), "g1", "a", nil, nil, nil, nil)
	ss.Append(context.Background(), "g1", "b", nil, nil, nil, nil)

	evicted := ss.EvictOldest(context.Background(), "g1")
	if evicted.Text != "a" {
		t.Errorf("应淘汰最旧的 a, 实际 %+v", evicted)
	}
	got := ss.GetAll(context.Background(), "g1")
	if len(got) != 1 || got[0].Text != "b" {
		t.Errorf("热链应只剩 b, 实际: %+v", got)
	}
	if len(store.archived) != 1 || store.archived[0].Text != "a" {
		t.Errorf("被淘汰的 a 应归档, 实际: %+v", store.archived)
	}
}

func TestSummaryStoreSeedsFromArchive(t *testing.T) {
	store := &fakeStorage{}
	// 模拟重启前的归档：g1 已有 seq 3、4 两条摘要（1、2 已在更早融合中被覆盖后淘汰）。
	store.archived = []entity.Summary{
		{ChatID: "g1", Seq: 3, Text: "旧三"},
		{ChatID: "g1", Seq: 4, Text: "旧四"},
	}
	ss := NewSummaryStore(store)

	got := ss.GetAll(context.Background(), "g1")
	if len(got) != 2 || got[0].Seq != 3 || got[1].Seq != 4 {
		t.Errorf("应回灌归档最新 2 条作热链底, 实际: %+v", got)
	}

	// 重启后的新摘要应续号到最大 seq+1，不重复。
	appended := ss.Append(context.Background(), "g1", "重启后", nil, nil, nil, nil)
	if appended.Seq != 5 {
		t.Errorf("重启后 seq 应从 5 续号, 实际 %d", appended.Seq)
	}
}

func TestSummaryStoreIdleAndLRUEvictionArchivesAndReloads(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	store := &fakeStorage{}
	ss := NewSummaryStore(
		store,
		WithSummaryStoreBounds(10*time.Second, 2),
		WithSummaryStoreClock(func() time.Time { return now }),
	)
	ctx := context.Background()

	ss.Append(ctx, "g1", "g1-s1", nil, nil, nil, nil)
	ss.Append(ctx, "g1", "g1-s2", nil, nil, nil, nil)
	if len(store.archived) != 0 {
		t.Fatalf("正常 Append 不应立即写 DB, archived=%d", len(store.archived))
	}

	ss.Append(ctx, "g2", "g2-s1", nil, nil, nil, nil)
	// 访问 g1 使其保持 MRU，此时写入 g3 触发 MaxSessions=2 淘汰最旧的 g2。
	_ = ss.GetAll(ctx, "g1")
	ss.Append(ctx, "g3", "g3-s1", nil, nil, nil, nil)

	if ss.SessionCount() != 2 {
		t.Fatalf("超限淘汰后 SessionCount 应=2, 实际=%d", ss.SessionCount())
	}
	if len(store.archived) != 1 || store.archived[0].ChatID != "g2" || store.archived[0].Text != "g2-s1" {
		t.Fatalf("被 LRU 淘汰的 g2 应提前归档落库, 实际=%+v", store.archived)
	}

	// 推进时钟超出 IdleTTL，PurgeExpired 应先归档 g1、g3 再移除内存。
	now = now.Add(15 * time.Second)
	if purged := ss.PurgeExpired(ctx); purged != 2 {
		t.Fatalf("PurgeExpired 应淘汰 2 个会话, 实际=%d", purged)
	}
	if ss.SessionCount() != 0 {
		t.Fatalf("全量淘汰后 SessionCount 应=0, 实际=%d", ss.SessionCount())
	}

	// 再次唤醒 g1：应从归档恢复热链 seq 1,2 并续号为 3。
	reloaded := ss.GetAll(ctx, "g1")
	if len(reloaded) != 2 || reloaded[0].Seq != 1 || reloaded[1].Seq != 2 {
		t.Fatalf("唤醒被淘汰会话应完整恢复归档热链, 实际=%+v", reloaded)
	}
	next := ss.Append(ctx, "g1", "g1-s3", nil, nil, nil, nil)
	if next.Seq != 3 {
		t.Fatalf("唤醒后 seq 应从 3 单调续号, 实际=%d", next.Seq)
	}
}

func TestSummaryStoreEvictAbortsOnArchiveErrorAndRespectsPin(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	store := &fakeStorage{}
	ss := NewSummaryStore(
		store,
		WithSummaryStoreBounds(10*time.Second, 10),
		WithSummaryStoreClock(func() time.Time { return now }),
	)
	ctx := context.Background()

	ss.Append(ctx, "g1", "待归档", nil, nil, nil, nil)
	now = now.Add(15 * time.Second)

	// 1. 归档写库失败 → 中止淘汰，保留在内存中不丢数据。
	store.mu.Lock()
	store.saveErr = errors.New("db write error")
	store.mu.Unlock()
	if purged := ss.PurgeExpired(ctx); purged != 0 {
		t.Fatalf("归档失败时不应淘汰会话, purged=%d", purged)
	}
	if ss.SessionCount() != 1 {
		t.Fatalf("归档失败后应保留在内存, SessionCount=%d", ss.SessionCount())
	}

	// 2. 恢复写库但处于压缩保护 Pin 中 → 跳过淘汰。
	store.mu.Lock()
	store.saveErr = nil
	store.mu.Unlock()
	ss.Pin("g1")
	if purged := ss.PurgeExpired(ctx); purged != 0 {
		t.Fatalf("Pin 保护期间不应淘汰会话, purged=%d", purged)
	}

	// 3. Unpin 后成功归档并淘汰。
	ss.Unpin("g1")
	if purged := ss.PurgeExpired(ctx); purged != 1 {
		t.Fatalf("Unpin 后应成功归档淘汰, purged=%d", purged)
	}
	if len(store.archived) != 1 || store.archived[0].Text != "待归档" {
		t.Fatalf("淘汰后应已落库归档, archived=%+v", store.archived)
	}
}
