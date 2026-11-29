package memory

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"plumebot/internal/domain/entity"
)

// groupMsgBy 构造带发送者的群聊消息。
func groupMsgBy(groupID, userID, content string) entity.Message {
	return entity.Message{GroupID: groupID, UserID: userID, MessageType: "group", Parts: textParts(content)}
}

func TestProfileCacheLoadsGroupOnFirstAppearance(t *testing.T) {
	store := &fakeStorage{}
	store.groupProf = map[string]*entity.GroupProfile{
		"g1": {GroupID: "g1", Culture: "轻松"},
	}
	p := NewProfileCache(store)

	p.TouchMessage(context.Background(), groupMsgBy("g1", "u1", "hi"))

	gp, ok := p.GetGroupProfile("g1")
	if !ok || gp == nil || gp.Culture != "轻松" {
		t.Errorf("群画像未加载: ok=%v gp=%+v", ok, gp)
	}
}

func TestProfileCacheNoReloadOnReappear(t *testing.T) {
	store := &fakeStorage{}
	store.groupProf = map[string]*entity.GroupProfile{"g1": {GroupID: "g1"}}
	p := NewProfileCache(store)

	p.TouchMessage(context.Background(), groupMsgBy("g1", "u1", "a"))
	p.TouchMessage(context.Background(), groupMsgBy("g1", "u2", "b"))

	if store.groupGets != 1 {
		t.Errorf("群画像应只查一次，实际查询 %d 次", store.groupGets)
	}
}

func TestProfileCacheCachesAbsentGroup(t *testing.T) {
	store := &fakeStorage{} // 无任何画像
	p := NewProfileCache(store)

	p.TouchMessage(context.Background(), groupMsgBy("g1", "u1", "a"))
	p.TouchMessage(context.Background(), groupMsgBy("g1", "u2", "b"))

	if store.groupGets != 1 {
		t.Errorf("确认无画像后不应重复查库，实际查询 %d 次", store.groupGets)
	}
	gp, ok := p.GetGroupProfile("g1")
	if !ok || gp != nil {
		t.Errorf("应缓存为「无画像」: ok=%v gp=%+v", ok, gp)
	}
}

func TestProfileCachePrivateMessageIgnored(t *testing.T) {
	store := &fakeStorage{}
	p := NewProfileCache(store)

	p.TouchMessage(context.Background(), entity.Message{UserID: "u1", MessageType: "private", Parts: textParts("hi")})

	if store.groupGets != 0 {
		t.Errorf("私聊消息不应触发群画像加载: group=%d", store.groupGets)
	}
}

// TestProfileCacheInvalidate 校验 P7-001 管理面缓存失效：Invalidate 后下一条群消息触发重新加载
//（groupGets 增长，且读到的是新值）。
func TestProfileCacheInvalidate(t *testing.T) {
	store := &fakeStorage{}
	store.groupProf = map[string]*entity.GroupProfile{"g1": {GroupID: "g1", Culture: "旧"}}
	p := NewProfileCache(store)

	p.TouchMessage(context.Background(), groupMsgBy("g1", "u1", "a"))
	if _, ok := p.GetGroupProfile("g1"); !ok {
		t.Fatal("首条消息应加载群画像")
	}

	// 管理面改库 + 失效缓存。
	store.groupProf["g1"] = &entity.GroupProfile{GroupID: "g1", Culture: "新"}
	p.Invalidate("g1")
	if _, ok := p.GetGroupProfile("g1"); ok {
		t.Fatal("Invalidate 后应无缓存")
	}

	// 下一条群消息重新加载新值。
	p.TouchMessage(context.Background(), groupMsgBy("g1", "u2", "b"))
	gp, ok := p.GetGroupProfile("g1")
	if !ok || gp.Culture != "新" {
		t.Fatalf("失效后应重新加载新值: ok=%v gp=%+v", ok, gp)
	}
	if store.groupGets != 2 {
		t.Fatalf("失效后应触发再次查库, 实际 %d 次", store.groupGets)
	}
}

func TestProfileCacheIdleTTLAndMaxEntries(t *testing.T) {
	var clkMu sync.Mutex
	cur := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clkMu.Lock()
		defer clkMu.Unlock()
		return cur
	}
	advance := func(d time.Duration) {
		clkMu.Lock()
		defer clkMu.Unlock()
		cur = cur.Add(d)
	}

	store := &fakeStorage{
		groupProf: map[string]*entity.GroupProfile{
			"g1": {GroupID: "g1", Culture: "文化1"},
			"g3": {GroupID: "g3", Culture: "文化3"},
		},
	}
	p := NewProfileCache(
		store,
		WithProfileCacheBounds(10*time.Second, 2),
		WithProfileCacheClock(nowFn),
	)
	ctx := context.Background()

	// g1 正缓存，g2 nil 负缓存。
	p.TouchMessage(ctx, groupMsgBy("g1", "u1", "a"))
	p.TouchMessage(ctx, groupMsgBy("g2", "u2", "b"))
	if p.Len() != 2 {
		t.Fatalf("应缓存 2 项, 实际=%d", p.Len())
	}

	// 推进 6s 仅刷新 g1，再推进 5s 后 g2 过期而 g1 仍存活。
	advance(6 * time.Second)
	p.TouchMessage(ctx, groupMsgBy("g1", "u1", "a2"))
	advance(5 * time.Second)
	if purged := p.PurgeExpired(); purged != 1 {
		t.Fatalf("应清理 1 项过期负缓存, 实际=%d", purged)
	}
	if _, ok := p.GetGroupProfile("g2"); ok {
		t.Fatal("g2 过期后不应继续命中")
	}
	if _, ok := p.GetGroupProfile("g1"); !ok {
		t.Fatal("g1 续命后应继续命中")
	}

	// 再插入 g2、g3 触发容量上限（MaxEntries=2）LRU 淘汰最旧项。
	p.TouchMessage(ctx, groupMsgBy("g2", "u2", "c"))
	p.TouchMessage(ctx, groupMsgBy("g3", "u3", "d"))
	if p.Len() != 2 {
		t.Fatalf("超限淘汰后 Len 应=2, 实际=%d", p.Len())
	}
	if _, ok := p.GetGroupProfile("g1"); ok {
		t.Fatal("最久未访问的 g1 应被容量淘汰")
	}
}

func TestProfileCacheConcurrentTouchAndInvalidate(t *testing.T) {
	store := &fakeStorage{
		groupProf: map[string]*entity.GroupProfile{
			"g0": {GroupID: "g0", Culture: "init"},
			"g1": {GroupID: "g1", Culture: "init"},
		},
	}
	p := NewProfileCache(store, WithProfileCacheBounds(time.Minute, 2))
	ctx := context.Background()

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 40; j++ {
				gid := "g" + strconv.Itoa((id+j)%4)
				p.TouchMessage(ctx, groupMsgBy(gid, "u1", "hi"))
				_, _ = p.GetGroupProfile(gid)
				if j%7 == 0 {
					p.Invalidate(gid)
				}
			}
		}(i)
	}
	wg.Wait()

	if p.Len() > 2 {
		t.Fatalf("并发淘汰后 Len 不应超上限 2, 实际=%d", p.Len())
	}
	store.mu.Lock()
	store.groupProf["g0"] = &entity.GroupProfile{GroupID: "g0", Culture: "updated"}
	store.mu.Unlock()
	p.Invalidate("g0")
	p.TouchMessage(ctx, groupMsgBy("g0", "u1", "after"))
	gp, ok := p.GetGroupProfile("g0")
	if !ok || gp == nil || gp.Culture != "updated" {
		t.Fatalf("Invalidate 后应读到最新群画像, ok=%v gp=%+v", ok, gp)
	}
}
