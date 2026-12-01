// Package ttlcache 提供并发安全的泛型 LRU 与 TTL/IdleTTL 有界缓存。
package ttlcache

import (
	"container/list"
	"sync"
	"time"
)

// EvictReason 表示缓存条目被移除的原因。
type EvictReason uint8

const (
	EvictExpired EvictReason = iota + 1
	EvictCapacity
	EvictDelete
)

const defaultSweepBudget = 8

// Options 配置缓存容量、过期时间、时钟与淘汰回调。
type Options[K comparable, V any] struct {
	MaxEntries int
	TTL        time.Duration
	IdleTTL    time.Duration
	Now        func() time.Time
	OnEvict    func(key K, val V, reason EvictReason)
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

// Cache 是并发安全的泛型有界缓存。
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

// Get 读取未过期条目并刷新活跃时间，已过期时惰性删除并触发回调。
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

// Peek 只读查看未过期条目，不刷新活跃时间也不触发淘汰。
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

// Set 写入或更新键值对，并按预算清理过期项及超限尾部条目。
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

// GetOrLoad 获取未过期值，缺失或过期时在锁内调用 loader 构造并写入。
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

// Delete 移除指定键，仅当键存在且未过期时返回 true。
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

// PurgeExpired 清理当前全部已过期条目并返回清理数量。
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
			// 仅启用 IdleTTL 时按访问时间有序，遇到未过期项可提前结束。
			break
		}
		elem = prev
	}
	c.mu.Unlock()

	c.notifyEvict(evicted)
	return len(evicted)
}

func (c *Cache[K, V]) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.items)
}

// Keys 按最近访问到最久未访问顺序返回当前未过期的键列表。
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
