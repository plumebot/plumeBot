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
	DefaultProfileIdleTTL    = 6 * time.Hour
	DefaultProfileMaxEntries = 1024
)

type ProfileCacheOption func(*ProfileCache)

func WithProfileCacheBounds(idleTTL time.Duration, maxEntries int) ProfileCacheOption {
	return func(p *ProfileCache) {
		p.idleTTL = idleTTL
		p.maxEntries = maxEntries
	}
}

func WithProfileCacheClock(nowFn func() time.Time) ProfileCacheOption {
	return func(p *ProfileCache) {
		if nowFn != nil {
			p.now = nowFn
		}
	}
}

// ProfileCache 缓存群画像并支持按需加载与按代数防脏回填。
type ProfileCache struct {
	store      domain.Storage
	idleTTL    time.Duration
	maxEntries int
	now        func() time.Time
	genMu      sync.Mutex // 仅保护 gen 与缓存写删顺序，不包裹 DB IO
	gen        uint64
	cache      *ttlcache.Cache[string, *entity.GroupProfile]
}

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

// TouchMessage 在群消息到达时按需预热群画像缓存。
func (p *ProfileCache) TouchMessage(ctx context.Context, msg entity.Message) {
	if msg.MessageType != "group" || msg.GroupID == "" {
		return
	}
	_, _ = p.ensureLoaded(ctx, msg.GroupID)
}

// GetGroupProfile 读取缓存中的群画像，ok 为 false 表示未命中。
func (p *ProfileCache) GetGroupProfile(groupID string) (*entity.GroupProfile, bool) {
	return p.cache.Get(groupID)
}

// GetOrLoad 读取或回源加载群画像并写入缓存。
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

// Invalidate 删除指定群画像缓存并递增代数，防止在途查库回填旧值。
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

func (p *ProfileCache) Len() int {
	return p.cache.Len()
}

func (p *ProfileCache) PurgeExpired() int {
	return p.cache.PurgeExpired()
}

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
