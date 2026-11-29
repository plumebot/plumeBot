package ttlcache

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeClock struct {
	mu  sync.Mutex
	cur time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{cur: time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)}
}

func (f *fakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cur
}

func (f *fakeClock) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cur = f.cur.Add(d)
}

func TestCacheBasicAndNilPointerValue(t *testing.T) {
	c := New[string, *int](Options[string, *int]{MaxEntries: 4})
	v := 42
	c.Set("k1", &v)
	c.Set("nilval", nil)

	got, ok := c.Get("k1")
	if !ok || got == nil || *got != 42 {
		t.Fatalf("Get(k1) = (%v, %v), 期望 (42, true)", got, ok)
	}
	gotNil, ok := c.Get("nilval")
	if !ok || gotNil != nil {
		t.Fatalf("Get(nilval) = (%v, %v), 期望 (nil, true)", gotNil, ok)
	}
	if _, ok := c.Peek("missing"); ok {
		t.Fatal("Peek(missing) 应返回 false")
	}
	if c.Len() != 2 {
		t.Fatalf("Len() = %d, 期望 2", c.Len())
	}
	if !c.Delete("k1") {
		t.Fatal("Delete(k1) 应返回 true")
	}
	if c.Delete("k1") {
		t.Fatal("重复 Delete(k1) 应返回 false")
	}
	if c.Len() != 1 {
		t.Fatalf("删除后 Len() = %d, 期望 1", c.Len())
	}
}

func TestCacheLRUEvictionAndOverwrite(t *testing.T) {
	var reasons []string
	c := New[string, int](Options[string, int]{
		MaxEntries: 3,
		OnEvict: func(k string, v int, r EvictReason) {
			reasons = append(reasons, fmt.Sprintf("%s:%d:%d", k, v, r))
		},
	})

	c.Set("a", 1)
	c.Set("b", 2)
	c.Set("c", 3)

	// Peek 不应改变 LRU 顺序（b 仍是次旧，a 仍是最旧）。
	if v, ok := c.Peek("a"); !ok || v != 1 {
		t.Fatalf("Peek(a) = (%d, %v), 期望 (1, true)", v, ok)
	}
	// Get(a) 提升 a 到 MRU，此时最旧为 b。
	if v, ok := c.Get("a"); !ok || v != 1 {
		t.Fatalf("Get(a) = (%d, %v), 期望 (1, true)", v, ok)
	}
	// 覆盖已有键 c 不应触发淘汰。
	c.Set("c", 30)
	if len(reasons) != 0 {
		t.Fatalf("覆盖既有键不应淘汰其他项, reasons=%v", reasons)
	}

	// 插入 d 超出 MaxEntries=3，应淘汰 b。
	c.Set("d", 4)
	if _, ok := c.Get("b"); ok {
		t.Fatal("b 应已被 LRU 淘汰")
	}
	if v, ok := c.Get("a"); !ok || v != 1 {
		t.Fatalf("a 应保留, actual=(%d, %v)", v, ok)
	}
	if v, ok := c.Get("c"); !ok || v != 30 {
		t.Fatalf("c 应保留更新值 30, actual=(%d, %v)", v, ok)
	}
	if len(reasons) != 1 || reasons[0] != fmt.Sprintf("b:2:%d", EvictCapacity) {
		t.Fatalf("OnEvict 原因不符: %v", reasons)
	}
	if keys := c.Keys(); len(keys) != 3 {
		t.Fatalf("Keys() 长度 = %d, 期望 3 (%v)", len(keys), keys)
	}
}

func TestCacheFixedTTLAndSlidingIdleTTL(t *testing.T) {
	clk := newFakeClock()

	// 1. 固定 TTL：持续 Get 也不能续命，到达 createdAt + TTL 即失效。
	fixed := New[string, string](Options[string, string]{
		TTL: 10 * time.Second,
		Now: clk.Now,
	})
	fixed.Set("k", "v")
	clk.Advance(6 * time.Second)
	if _, ok := fixed.Get("k"); !ok {
		t.Fatal("6s < 10s TTL 时应仍命中")
	}
	clk.Advance(4 * time.Second)
	if _, ok := fixed.Get("k"); ok {
		t.Fatal("达到 10s 固定 TTL 后即使刚 Get 过也应过期")
	}

	// 2. 滑动 IdleTTL：每次 Get 续命，静置超限后惰性过期与 PurgeExpired 清理。
	idle := New[string, string](Options[string, string]{
		IdleTTL: 10 * time.Second,
		Now:     clk.Now,
	})
	idle.Set("hot", "1")
	idle.Set("cold", "2")
	clk.Advance(7 * time.Second)
	if _, ok := idle.Get("hot"); !ok {
		t.Fatal("7s < 10s IdleTTL 时 hot 应命中并续命")
	}
	clk.Advance(5 * time.Second) // cold 累计静置 12s（已过期），hot 距上次 Get 仅 5s（存活）
	if _, ok := idle.Peek("cold"); ok {
		t.Fatal("cold 应已过期")
	}
	if got := idle.PurgeExpired(); got != 1 {
		t.Fatalf("PurgeExpired() = %d, 期望 1", got)
	}
	if _, ok := idle.Get("hot"); !ok {
		t.Fatal("hot 续命后应仍存活")
	}
	// 3. 固定 TTL 场景下（即使链表尾 B 未过期），PurgeExpired 也不会提前 break 而漏清头部的过期条目 A。
	clk2 := newFakeClock()
	noEarlyBreak := New[string, string](Options[string, string]{
		MaxEntries: 0, // 同时验证 MaxEntries <= 0 不触发容量淘汰
		TTL:        10 * time.Second,
		IdleTTL:    30 * time.Second,
		Now:        clk2.Now,
	})
	noEarlyBreak.Set("A", "a")
	clk2.Advance(6 * time.Second)
	noEarlyBreak.Set("B", "b")
	if _, ok := noEarlyBreak.Get("A"); !ok { // 把即将过期的 A 移到链表头部，较新的 B 留在链表尾部
		t.Fatal("6s 时 A 应仍命中")
	}
	clk2.Advance(5 * time.Second) // A 累计 11s 已过期（位于头部）；B 累计 5s 未过期（位于尾部）
	if got := noEarlyBreak.PurgeExpired(); got != 1 {
		t.Fatalf("固定 TTL 下 PurgeExpired() = %d, 期望 1（不应在尾部 B 提前停止）", got)
	}
	if _, ok := noEarlyBreak.Peek("A"); ok {
		t.Fatal("A 应已被清理")
	}
	if _, ok := noEarlyBreak.Peek("B"); !ok {
		t.Fatal("B 应保留")
	}

	// 4. 时钟回拨不应误判过期，且 MaxEntries <= 0 可容纳多条记录不被容量驱逐。
	clk2.Advance(-10 * time.Second) // 从 +11s 回拨至 +1s（早于 B 的写入时刻 +6s），覆盖负向时间差
	if got := noEarlyBreak.PurgeExpired(); got != 0 {
		t.Fatalf("时钟回拨后 PurgeExpired() = %d, 期望 0", got)
	}
	if _, ok := noEarlyBreak.Get("B"); !ok {
		t.Fatal("时钟回拨后未到期条目应继续存活")
	}
	for i := 0; i < 20; i++ {
		noEarlyBreak.Set(fmt.Sprintf("extra-%d", i), "v")
	}
	if noEarlyBreak.Len() != 21 {
		t.Fatalf("MaxEntries <= 0 不应容量驱逐, Len() = %d, 期望 21", noEarlyBreak.Len())
	}
}

func TestCacheGetOrLoadAndEvictReasonsAndReentrantCallback(t *testing.T) {
	clk := newFakeClock()
	var c *Cache[string, int]
	var loadCount atomic.Int32
	var seen []string
	var reentrantLen int

	c = New[string, int](Options[string, int]{
		MaxEntries: 2,
		IdleTTL:    10 * time.Second,
		Now:        clk.Now,
		OnEvict: func(k string, v int, reason EvictReason) {
			seen = append(seen, fmt.Sprintf("%s:%d:%d", k, v, reason))
			// 在回调中重入调用缓存方法，验证锁已提前释放不死锁。
			reentrantLen = c.Len()
			_, _ = c.Peek(k)
		},
	})

	v1 := c.GetOrLoad("k1", func() int {
		loadCount.Add(1)
		return 100
	})
	v2 := c.GetOrLoad("k1", func() int {
		loadCount.Add(1)
		return 200
	})
	if v1 != 100 || v2 != 100 || loadCount.Load() != 1 {
		t.Fatalf("GetOrLoad 复用异常: v1=%d v2=%d loads=%d", v1, v2, loadCount.Load())
	}

	c.Set("k2", 2)
	c.Set("k3", 3) // 容量驱逐 k1 (EvictCapacity)
	if !c.Delete("k2") {
		t.Fatal("Delete(k2) 应返回 true")
	}
	clk.Advance(11 * time.Second)
	if _, ok := c.Get("k3"); ok { // 惰性过期 k3 (EvictExpired)
		t.Fatal("k3 应已过期")
	}
	// 覆盖已过期但尚未删除的键（应触发 EvictExpired 且成功写入新值）
	c.Set("k4", 4)
	clk.Advance(11 * time.Second)
	c.Set("k4", 40)
	if got, ok := c.Peek("k4"); !ok || got != 40 {
		t.Fatalf("覆盖过期键后 Peek(k4) = (%d, %v), 期望 (40, true)", got, ok)
	}

	// 对已过期键调用 Delete（返回 false 并触发 EvictExpired）
	c.Set("k5", 5)
	clk.Advance(11 * time.Second)
	if c.Delete("k5") {
		t.Fatal("对已过期键调用 Delete 应返回 false 并触发 EvictExpired")
	}

	// GetOrLoad 命中已过期键时应触发 EvictExpired 并重新调用 loader
	c.Set("k6", 6)
	clk.Advance(11 * time.Second)
	reloaded := c.GetOrLoad("k6", func() int {
		loadCount.Add(1)
		return 600
	})
	if reloaded != 600 || loadCount.Load() != 2 {
		t.Fatalf("过期后 GetOrLoad 重建异常: val=%d loads=%d", reloaded, loadCount.Load())
	}

	// 序列预期：k1:100(Capacity), k2:2(Delete), k3:3(Get Expired), k4:4(Set覆写旧值 Expired),
	// k5:5(Delete Expired), k4:40(Set("k6")摊还清扫新值 Expired), k6:6(GetOrLoad Expired)
	wantSeen := []string{
		fmt.Sprintf("k1:100:%d", EvictCapacity),
		fmt.Sprintf("k2:2:%d", EvictDelete),
		fmt.Sprintf("k3:3:%d", EvictExpired),
		fmt.Sprintf("k4:4:%d", EvictExpired),
		fmt.Sprintf("k5:5:%d", EvictExpired),
		fmt.Sprintf("k4:40:%d", EvictExpired),
		fmt.Sprintf("k6:6:%d", EvictExpired),
	}
	if len(seen) != len(wantSeen) {
		t.Fatalf("淘汰序列长度不符: got=%v want=%v", seen, wantSeen)
	}
	for i := range wantSeen {
		if seen[i] != wantSeen[i] {
			t.Fatalf("淘汰序列不符: got=%v want=%v", seen, wantSeen)
		}
	}
	if reentrantLen < 0 {
		t.Fatalf("非法 reentrantLen=%d", reentrantLen)
	}
}

func TestCacheConcurrentAccess(t *testing.T) {
	clk := newFakeClock()
	var c *Cache[int, int]
	c = New[int, int](Options[int, int]{
		MaxEntries: 64,
		IdleTTL:    30 * time.Second,
		TTL:        2 * time.Minute,
		Now:        clk.Now,
		OnEvict: func(k int, _ int, _ EvictReason) {
			// 并发下在回调内重入调用 Len / Peek，验证无锁死与数据竞争。
			_ = c.Len()
			_, _ = c.Peek(k)
		},
	})

	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				k := (id*31 + i) % 128
				switch i % 5 {
				case 0:
					c.Set(k, i)
				case 1:
					c.Get(k)
				case 2:
					c.GetOrLoad(k, func() int { return i })
				case 3:
					c.Delete(k)
				case 4:
					c.PurgeExpired()
				}
				if i%40 == 0 {
					clk.Advance(5 * time.Second)
				}
			}
		}(g)
	}
	wg.Wait()

	if c.Len() > 64 {
		t.Fatalf("并发写入后 Len() = %d, 超出 MaxEntries=64", c.Len())
	}
}
