package memory

import (
	"context"
	"errors"
	"sync"
	"time"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
	"plumebot/pkg/ttlcache"
)

const (
	// DefaultProfileIdleTTL 群画像缓存默认滑动空闲过期时长（B-004）。
	DefaultProfileIdleTTL = 6 * time.Hour
	// DefaultProfileMaxEntries 群画像缓存默认最大条目数（B-004）。
	DefaultProfileMaxEntries = 1024
)

// ProfileCacheOption 配置 ProfileCache 的容量上限、空闲过期时长与时钟函数。
type ProfileCacheOption func(*ProfileCache)

// WithProfileCacheBounds 设置群画像缓存的滑动过期时长与最大条目数（<= 0 表示不限制对应维度）。
func WithProfileCacheBounds(idleTTL time.Duration, maxEntries int) ProfileCacheOption {
	return func(p *ProfileCache) {
		p.idleTTL = idleTTL
		p.maxEntries = maxEntries
	}
}

// WithProfileCacheClock 注入时钟函数（便于单测与压测控制时间推进）。
func WithProfileCacheClock(nowFn func() time.Time) ProfileCacheOption {
	return func(p *ProfileCache) {
		if nowFn != nil {
			p.now = nowFn
		}
	}
}

// ProfileCache 管理群画像的按需加载 + 有界 LRU/IdleTTL 内存缓存（架构 §4.3，B-004）。
// 群画像在群首次出现时加载一次，之后走内存不重复查库（含 nil 负缓存）；私聊消息不参与。
// （成员画像 member_profile 已于 P3-005 移除，成员上下文由 member_facts 承担。）
type ProfileCache struct {
	store      domain.Storage
	idleTTL    time.Duration
	maxEntries int
	now        func() time.Time
	genMu      sync.Mutex // 仅保护 gen 与 cache 写/删顺序，绝不包裹 DB IO
	gen        uint64
	cache      *ttlcache.Cache[string, *entity.GroupProfile]
}

// NewProfileCache 创建群画像缓存，注入 domain.Storage 用于按需加载。
func NewProfileCache(store domain.Storage, opts ...ProfileCacheOption) *ProfileCache {
	p := &ProfileCache{
		store:      store,
		idleTTL:    DefaultProfileIdleTTL,
		maxEntries: DefaultProfileMaxEntries,
		now:        time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	p.cache = ttlcache.New[string, *entity.GroupProfile](ttlcache.Options[string, *entity.GroupProfile]{
		MaxEntries: p.maxEntries,
		IdleTTL:    p.idleTTL,
		Now:        p.now,
	})
	return p
}

// TouchMessage 在每条群聊消息到达时加载群画像（群首次出现时加载一次）。私聊消息直接忽略。
func (p *ProfileCache) TouchMessage(ctx context.Context, msg entity.Message) {
	if msg.MessageType != "group" || msg.GroupID == "" {
		return
	}
	_, _ = p.ensureLoaded(ctx, msg.GroupID)
}

// GetGroupProfile 返回缓存的群画像；ok=false 表示尚未缓存或已过期淘汰。ok=true 时可能为 nil（已确认无画像）。
func (p *ProfileCache) GetGroupProfile(groupID string) (*entity.GroupProfile, bool) {
	return p.cache.Get(groupID)
}

// GetOrLoad 获取群画像；缓存未命中或已被淘汰/失效时回源加载并按代数安全回填缓存。
func (p *ProfileCache) GetOrLoad(ctx context.Context, groupID string) (*entity.GroupProfile, bool) {
	return p.ensureLoaded(ctx, groupID)
}

func (p *ProfileCache) ensureLoaded(ctx context.Context, groupID string) (*entity.GroupProfile, bool) {
	if groupID == "" {
		return nil, false
	}
	if prof, ok := p.cache.Get(groupID); ok {
		return prof, true
	}

	p.genMu.Lock()
	genBefore := p.gen
	p.genMu.Unlock()

	// 群画像：锁外查库；加载失败（非 ErrNotFound）不缓存，下条消息重试。
	prof, cached := p.loadGroupProfile(ctx, groupID)
	if !cached {
		return nil, false
	}

	wrote := false
	p.genMu.Lock()
	if p.gen == genBefore {
		p.cache.Set(groupID, prof)
		wrote = true
	}
	p.genMu.Unlock()

	if wrote {
		logger.Debug("群画像已加载（缓存 miss）",
			logger.S("group_id", groupID), logger.B("has_profile", prof != nil))
	}
	return prof, true
}

// Invalidate 删除指定群的缓存条目（含「已确认无画像」的 nil 占位）并递增代数，防止在途查库回填旧值。
// P7-001 管理面写/删 group_profile 后调用，下一条群消息触达或组装时重新加载。
func (p *ProfileCache) Invalidate(groupID string) {
	if groupID == "" {
		return
	}
	p.genMu.Lock()
	p.gen++
	p.cache.Delete(groupID)
	p.genMu.Unlock()
	logger.Debug("群画像缓存失效", logger.S("group_id", groupID))
}

// Len 返回当前驻留缓存中的群画像条目数。
func (p *ProfileCache) Len() int {
	return p.cache.Len()
}

// PurgeExpired 主动清理所有已过期的群画像缓存条目，返回清理数量。
func (p *ProfileCache) PurgeExpired() int {
	return p.cache.PurgeExpired()
}

// loadGroupProfile 查询群画像；确认无画像（ErrNotFound）返回 nil 并标记可缓存。
// 查询失败（非 ErrNotFound）不缓存，返回 cached=false 以便下条消息重试。
func (p *ProfileCache) loadGroupProfile(ctx context.Context, groupID string) (*entity.GroupProfile, bool) {
	prof, err := p.store.GetGroupProfile(ctx, groupID)
	if err != nil {
		if errors.Is(err, entity.ErrNotFound) {
			return nil, true
		}
		logger.Warn("加载群画像失败",
			logger.S("group_id", groupID), logger.Err(err))
		return nil, false
	}
	return prof, true
}
