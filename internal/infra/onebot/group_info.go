package onebot

import (
	"context"
	"strconv"
	"strings"
	"time"

	zero "github.com/wdvxdr1123/ZeroBot"

	"plumebot/internal/domain"
	"plumebot/pkg/logger"
	"plumebot/pkg/ttlcache"
)

const (
	groupInfoSyncTTL     = 24 * time.Hour
	groupInfoMaxEntries  = 2048
	groupInfoCallTimeout = 3 * time.Second
)

// groupInfoSyncer 按群做 24 小时节流，异步拉取 OneBot 群名称并写入本地群目录。
type groupInfoSyncer struct {
	cache *ttlcache.Cache[int64, struct{}]
}

func newGroupInfoSyncer() *groupInfoSyncer {
	return &groupInfoSyncer{
		cache: ttlcache.New[int64, struct{}](ttlcache.Options[int64, struct{}]{
			MaxEntries: groupInfoMaxEntries,
			TTL:        groupInfoSyncTTL,
		}),
	}
}

func (s *groupInfoSyncer) syncAsync(ctx *zero.Ctx, groupID int64, ts int64, store domain.Storage) {
	if s == nil || ctx == nil || store == nil || groupID <= 0 {
		return
	}
	if _, ok := s.cache.Get(groupID); ok {
		return
	}
	s.cache.Set(groupID, struct{}{})

	go func() {
		callCtx, cancel := context.WithTimeout(context.Background(), groupInfoCallTimeout)
		defer cancel()
		rsp := ctx.CallActionWithContext(callCtx, "get_group_info", zero.Params{
			"group_id": groupID,
			"no_cache": false,
		})
		if rsp.Status != "ok" || rsp.RetCode != 0 {
			logger.Debug("异步获取 OneBot 群信息失败",
				logger.I64("group_id", groupID),
				logger.S("status", rsp.Status),
				logger.I64("retcode", rsp.RetCode))
			return
		}
		name := strings.TrimSpace(rsp.Data.Get("group_name").String())
		if name == "" {
			return
		}
		if err := store.UpsertChatGroupMeta(callCtx, strconv.FormatInt(groupID, 10), name, ts); err != nil {
			logger.Debug("写入群名称目录失败", logger.I64("group_id", groupID), logger.Err(err))
		}
	}()
}
