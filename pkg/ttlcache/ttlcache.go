// Package ttlcache 提供基于 Go 标准库的并发安全泛型 LRU + TTL/IdleTTL 有界缓存。
// 仅依赖 container/list、sync 与 time，无任何第三方库或业务包依赖。
package ttlcache

import (
	"container/list"
	"sync"
	"time"
)

// EvictReason 描述缓存条目被移除的原因。
type EvictReason uint8

const (
	// EvictExpired 因超过固定 TTL 或滑动 IdleTTL 而过期淘汰。
	EvictExpired EvictReason = iota + 1
	// EvictCapacity 因达到 MaxEntries 上限而被 LRU 容量驱逐。
	EvictCapacity
	// EvictDelete 因调用方显式调用 Delete 而移除。
	EvictDelete
)

const defaultSweepBudget = 8

// Options 配置 Cache 的容量上限、过期策略、时钟与淘汰回调。
type Options[K comparable, V any] struct {
	// MaxEntries 为最大驻留条目数；<= 0 表示不按容量驱逐，仅按过期策略淘汰。
	MaxEntries int
	// TTL 为固定生存期（自 Set 或 GetOrLoad 写入时刻起算）；<= 0 表示不启用固定 TTL。
	TTL time.Duration
	// IdleTTL 为滑动空闲期（每次 Get / GetOrLoad / Set 刷新活跃时刻）；<= 0 表示不启用空闲过期。
	IdleTTL time.Duration
	// Now 为可选时钟函数，为空时默认使用 time.Now（便于单测注入虚拟时钟）。
	Now func() time.Time
	// OnEvict 为可选淘汰回调。所有回调均在释放内部互斥锁后调用，允许安全重入当前缓存实例。
	OnEvict func(key K, val V, reason EvictReason)
}

type entry[K comparable, V any] struct {
	key        K
	val        V
	createdAt  time.Time
	lastAccess time.Time
}

type evictRecord[K comparable, V any] struct {
	key    K
	val    V
	reason EvictReason
}

// Cache 是并发安全的泛型 LRU + TTL/IdleTTL 有界缓存。
type Cache[K comparable, V any] struct {
	mu         sync.Mutex
	maxEntries int
	ttl        time.Duration
	idleTTL    time.Duration
	now        func() time.Time
	onEvict    func(key K, val V, reason EvictReason)
	ll         *list.List
	items      map[K]*list.Element
}

// New 创建泛型有界缓存实例。
func New[K comparable, V any](opts Options[K, V]) *Cache[K, V] {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Cache[K, V]{
		maxEntries: opts.MaxEntries,
		ttl:        opts.TTL,
		idleTTL:    opts.IdleTTL,
		now:        nowFn,
		onEvict:    opts.OnEvict,
		ll:         list.New(),
		items:      make(map[K]*list.Element),
	}
}

// Get 读取键对应的值；命中未过期条目时刷新活跃时刻并移至 LRU 链表头部。
// 若条目已过期则惰性删除，并在释放锁后触发 OnEvict(EvictExpired)。
func (c *Cache[K, V]) Get(key K) (V, bool) {
	now := c.now()
	c.mu.Lock()
	elem, ok := c.items[key]
	if !ok {
		c.mu.Unlock()
		var zero V
		return zero, false
	}
	ent := elem.Value.(*entry[K, V])
	if c.isExpired(ent, now) {
		c.removeElementLocked(elem)
		evicted := []evictRecord[K, V]{{key: key, val: ent.val, reason: EvictExpired}}
		c.mu.Unlock()
		c.notifyEvict(evicted)
		var zero V
		return zero, false
	}
	ent.lastAccess = now
	c.ll.MoveToFront(elem)
	val := ent.val
	c.mu.Unlock()
	return val, true
}

// Peek 只读查看键对应的当前未过期值，不刷新活跃时间、不调整 LRU 顺序且不触发淘汰副作用。
func (c *Cache[K, V]) Peek(key K) (V, bool) {
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.items[key]
	if !ok {
		var zero V
		return zero, false
	}
	ent := elem.Value.(*entry[K, V])
	if c.isExpired(ent, now) {
		var zero V
		return zero, false
	}
	return ent.val, true
}

// Set 写入或更新键值对。覆盖既有键时刷新固定 TTL 与空闲活跃时间且不驱逐其他键；
// 插入新键时按预算摊还清理过期项，超出 MaxEntries 时按 LRU 淘汰尾部最久未访问项。
func (c *Cache[K, V]) Set(key K, val V) {
	now := c.now()
	var evicted []evictRecord[K, V]

	c.mu.Lock()
	if elem, ok := c.items[key]; ok {
		ent := elem.Value.(*entry[K, V])
		if c.isExpired(ent, now) {
			evicted = append(evicted, evictRecord[K, V]{key: key, val: ent.val, reason: EvictExpired})
		}
		ent.val = val
		ent.createdAt = now
		ent.lastAccess = now
		c.ll.MoveToFront(elem)
		c.sweepLocked(now, defaultSweepBudget, &evicted)
		c.mu.Unlock()
		c.notifyEvict(evicted)
		return
	}

	c.sweepLocked(now, defaultSweepBudget, &evicted)
	c.evictOverflowLocked(now, &evicted)
	c.pushFrontLocked(key, val, now)
	c.mu.Unlock()

	c.notifyEvict(evicted)
}

// GetOrLoad 获取键对应的未过期值；若不存在或已过期，则在锁内调用 loader 构造新值并写入。
// 注意：loader 在内部锁内执行以保证同键并发请求共享同一实例，仅适用于非阻塞纯内存构造（如令牌桶）。
func (c *Cache[K, V]) GetOrLoad(key K, loader func() V) V {
	now := c.now()
	var evicted []evictRecord[K, V]

	c.mu.Lock()
	if elem, ok := c.items[key]; ok {
		ent := elem.Value.(*entry[K, V])
		if !c.isExpired(ent, now) {
			ent.lastAccess = now
			c.ll.MoveToFront(elem)
			val := ent.val
			c.mu.Unlock()
			return val
		}
		c.removeElementLocked(elem)
		evicted = append(evicted, evictRecord[K, V]{key: key, val: ent.val, reason: EvictExpired})
	}

	val := loader()
	c.sweepLocked(now, defaultSweepBudget, &evicted)
	c.evictOverflowLocked(now, &evicted)
	c.pushFrontLocked(key, val, now)
	c.mu.Unlock()

	c.notifyEvict(evicted)
	return val
}

// Delete 显式移除指定键。仅当键存在且未过期时返回 true（并触发 EvictDelete）；
// 若键已过期则仍清理内存并触发 EvictExpired，返回值仍为 false。
func (c *Cache[K, V]) Delete(key K) bool {
	now := c.now()
	c.mu.Lock()
	elem, ok := c.items[key]
	if !ok {
		c.mu.Unlock()
		return false
	}
	ent := elem.Value.(*entry[K, V])
	expired := c.isExpired(ent, now)
	c.removeElementLocked(elem)
	reason := EvictDelete
	if expired {
		reason = EvictExpired
	}
	evicted := []evictRecord[K, V]{{key: key, val: ent.val, reason: reason}}
	c.mu.Unlock()

	c.notifyEvict(evicted)
	return !expired
}

// PurgeExpired 主动扫描并清理当前全部已过期条目，返回清理数量。
func (c *Cache[K, V]) PurgeExpired() int {
	now := c.now()
	var evicted []evictRecord[K, V]

	c.mu.Lock()
	for elem := c.ll.Back(); elem != nil; {
		prev := elem.Prev()
		ent := elem.Value.(*entry[K, V])
		if c.isExpired(ent, now) {
			c.removeElementLocked(elem)
			evicted = append(evicted, evictRecord[K, V]{key: ent.key, val: ent.val, reason: EvictExpired})
		} else if c.ttl <= 0 {
			// 仅启用 IdleTTL 时链表按 lastAccess 从新到旧排列，遇未过期项即可提前终止。
			break
		}
		elem = prev
	}
	c.mu.Unlock()

	c.notifyEvict(evicted)
	return len(evicted)
}

// Len 返回当前驻留缓存中的条目数（包含尚未触发惰性/主动清扫的过期条目）。
func (c *Cache[K, V]) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.items)
}

// Keys 按最近访问到最久未访问（MRU -> LRU）顺序返回当前未过期的键快照。
func (c *Cache[K, V]) Keys() []K {
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()

	keys := make([]K, 0, len(c.items))
	for elem := c.ll.Front(); elem != nil; elem = elem.Next() {
		ent := elem.Value.(*entry[K, V])
		if !c.isExpired(ent, now) {
			keys = append(keys, ent.key)
		}
	}
	return keys
}

func (c *Cache[K, V]) isExpired(ent *entry[K, V], now time.Time) bool {
	if c.ttl > 0 && now.Sub(ent.createdAt) >= c.ttl {
		return true
	}
	if c.idleTTL > 0 && now.Sub(ent.lastAccess) >= c.idleTTL {
		return true
	}
	return false
}

func (c *Cache[K, V]) sweepLocked(now time.Time, budget int, evicted *[]evictRecord[K, V]) {
	if c.ttl <= 0 && c.idleTTL <= 0 {
		return
	}
	checked := 0
	for elem := c.ll.Back(); elem != nil && checked < budget; {
		prev := elem.Prev()
		checked++
		ent := elem.Value.(*entry[K, V])
		if c.isExpired(ent, now) {
			c.removeElementLocked(elem)
			*evicted = append(*evicted, evictRecord[K, V]{key: ent.key, val: ent.val, reason: EvictExpired})
		} else if c.ttl <= 0 {
			break
		}
		elem = prev
	}
}

func (c *Cache[K, V]) evictOverflowLocked(now time.Time, evicted *[]evictRecord[K, V]) {
	if c.maxEntries <= 0 {
		return
	}
	for len(c.items) >= c.maxEntries {
		back := c.ll.Back()
		if back == nil {
			break
		}
		ent := back.Value.(*entry[K, V])
		reason := EvictCapacity
		if c.isExpired(ent, now) {
			reason = EvictExpired
		}
		c.removeElementLocked(back)
		*evicted = append(*evicted, evictRecord[K, V]{key: ent.key, val: ent.val, reason: reason})
	}
}

func (c *Cache[K, V]) pushFrontLocked(key K, val V, now time.Time) {
	ent := &entry[K, V]{
		key:        key,
		val:        val,
		createdAt:  now,
		lastAccess: now,
	}
	elem := c.ll.PushFront(ent)
	c.items[key] = elem
}

func (c *Cache[K, V]) removeElementLocked(elem *list.Element) {
	c.ll.Remove(elem)
	ent := elem.Value.(*entry[K, V])
	delete(c.items, ent.key)
}

func (c *Cache[K, V]) notifyEvict(evicted []evictRecord[K, V]) {
	if c.onEvict == nil || len(evicted) == 0 {
		return
	}
	for _, rec := range evicted {
		c.onEvict(rec.key, rec.val, rec.reason)
	}
}
