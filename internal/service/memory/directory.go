package memory

import (
	"context"
	"strings"
	"time"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
	"plumebot/pkg/ttlcache"
)

const (
	defaultDirectoryTTL        = 10 * time.Minute
	defaultDirectoryMaxGroups  = 4096
	defaultDirectoryMaxMembers = 16384
)

// directoryTracker 对入站消息提取的群/成员展示名与活跃时间做内存节流，避免高频重复写 SQLite。
type directoryTracker struct {
	groups  *ttlcache.Cache[string, struct{}]
	members *ttlcache.Cache[string, string]
}

func newDirectoryTracker(nowFn func() time.Time) *directoryTracker {
	return &directoryTracker{
		groups: ttlcache.New[string, struct{}](ttlcache.Options[string, struct{}]{
			MaxEntries: defaultDirectoryMaxGroups,
			TTL:        defaultDirectoryTTL,
			Now:        nowFn,
		}),
		members: ttlcache.New[string, string](ttlcache.Options[string, string]{
			MaxEntries: defaultDirectoryMaxMembers,
			TTL:        defaultDirectoryTTL,
			Now:        nowFn,
		}),
	}
}

func (d *directoryTracker) TouchMessage(ctx context.Context, store domain.Storage, msg entity.Message) {
	if d == nil || store == nil || strings.HasPrefix(msg.MessageID, "self:") {
		return
	}
	ts := msg.Timestamp
	if ts < 0 {
		ts = 0
	}

	gid := strings.TrimSpace(msg.GroupID)
	if gid != "" {
		if _, ok := d.groups.Get(gid); !ok {
			d.groups.Set(gid, struct{}{})
			if err := store.UpsertChatGroupMeta(ctx, gid, "", ts); err != nil {
				logger.From(ctx).Warn("记录群聊活跃目录失败", logger.S("group_id", gid), logger.Err(err))
			}
		}
	}

	uid := strings.TrimSpace(msg.UserID)
	if uid != "" {
		key := gid + "\x00" + uid
		name := strings.TrimSpace(msg.SenderName)
		cachedName, ok := d.members.Get(key)
		if !ok || (name != "" && name != cachedName) {
			nextName := cachedName
			if name != "" {
				nextName = name
			}
			d.members.Set(key, nextName)
			if err := store.UpsertChatMemberMeta(ctx, gid, uid, name, ts); err != nil {
				logger.From(ctx).Warn("记录成员目录失败",
					logger.S("group_id", gid), logger.S("user_id", uid), logger.Err(err))
			}
		}
	}
}

func (d *directoryTracker) PurgeExpired() {
	if d == nil {
		return
	}
	d.groups.PurgeExpired()
	d.members.PurgeExpired()
}
