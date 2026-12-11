// Package onebot 封装 ZeroBot OneBot v11 连接层。
package onebot

import (
	"context"
	"errors"
	"strconv"

	log "github.com/sirupsen/logrus"
	zero "github.com/wdvxdr1123/ZeroBot"
	"github.com/wdvxdr1123/ZeroBot/driver"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/handler"
	"plumebot/internal/infra/imagecache"
	"plumebot/pkg/config"
	"plumebot/pkg/logger"
)

// Client 封装 OneBot v11 正向 WebSocket 连接与事件分发。
type Client struct {
	cfg            config.OnebotConfig
	cache          *imagecache.Cache
	msg            *handler.MessageHandler
	notice         *handler.NoticeHandler
	store          domain.Storage
	botID          int64
	groupInfo      *groupInfoSyncer
	syncCallAction func(ctx context.Context, action string, params zero.Params) (zero.APIResponse, error)
}

func New(cfg config.OnebotConfig, logLevel string, msg *handler.MessageHandler, notice *handler.NoticeHandler, cache *imagecache.Cache, store domain.Storage, botID string) *Client {
	if cfg.WsURL == "" {
		cfg.WsURL = config.DefaultWsURL
	}
	log.SetLevel(parseLogLevel(logLevel))
	selfID, _ := strconv.ParseInt(botID, 10, 64)
	return &Client{cfg: cfg, cache: cache, msg: msg, notice: notice, store: store, botID: selfID, groupInfo: newGroupInfoSyncer()}
}

// Run 注册事件处理器并阻塞运行 WebSocket 客户端。
func (c *Client) Run() {
	c.registerMatchers()
	zero.RunAndBlock(&zero.Config{
		Driver: []zero.Driver{
			driver.NewWebSocketClient(c.cfg.WsURL, c.cfg.AccessToken),
		},
	}, nil)
}

const (
	rateLimitedReply   = "消息太多了，等会再说吧"
	sensitiveWordReply = "我拒绝回答"
)

func (c *Client) registerMatchers() {
	zero.OnMessage().Handle(func(ctx *zero.Ctx) {
		msg, ok := toMessage(ctx.Event, c.cache)
		if !ok {
			logger.Warn("忽略不支持的 message 事件",
				logger.S("post_type", ctx.Event.PostType),
				logger.S("message_type", ctx.Event.MessageType),
			)
			return
		}
		sendCtx := domain.WithSender(context.Background(), newSender(ctx))
		sendCtx = domain.WithGroupManager(sendCtx, newGroupManager(ctx, c.store, c.botID))
		if memberReader := newGroupMemberReader(ctx); memberReader != nil {
			sendCtx = domain.WithGroupMemberReader(sendCtx, memberReader)
		}
		sendCtx = logger.Context(sendCtx, logger.S("trace_id", msgTraceID(msg)))
		if msg.GroupID != "" && ctx.Event.GroupID > 0 && c.groupInfo != nil {
			c.groupInfo.syncAsync(ctx, ctx.Event.GroupID, msg.Timestamp, c.store)
		}
		if err := c.msg.Handle(sendCtx, msg); err != nil {
			if reply := decideReply(err); reply != "" {
				ctx.Send(reply)
				logger.From(sendCtx).Debug("固定文案已发送（限流/敏感词）",
					logger.S("message_id", msg.MessageID),
					logger.S("group_id", msg.GroupID),
					logger.S("user_id", msg.UserID))
				return
			}
			logger.From(sendCtx).Warn("消息处理失败", logger.Err(err))
		}
	})

	zero.OnNotice().Handle(func(ctx *zero.Ctx) {
		c.dispatchEvent(ctx)
	})
	zero.OnRequest().Handle(func(ctx *zero.Ctx) {
		c.dispatchEvent(ctx)
	})
	zero.OnMetaEvent().Handle(func(ctx *zero.Ctx) {
		logger.Debug("收到元事件",
			logger.S("meta_event_type", ctx.Event.RawEvent.Get("meta_event_type").String()),
		)
	})
}

func msgTraceID(msg entity.Message) string {
	if msg.GroupID != "" {
		return "group:" + msg.GroupID
	}
	return "private:" + msg.UserID
}

func decideReply(err error) string {
	if errors.Is(err, entity.ErrRateLimited) {
		return rateLimitedReply
	}
	if errors.Is(err, entity.ErrSensitiveWord) {
		return sensitiveWordReply
	}
	return ""
}

func (c *Client) dispatchEvent(ctx *zero.Ctx) {
	evt, ok := toEvent(ctx.Event)
	if !ok {
		logger.Warn("忽略不支持的事件", logger.S("post_type", ctx.Event.PostType))
		return
	}
	logger.Info("收到通知事件",
		logger.S("type", string(evt.Type)),
		logger.S("sub_type", evt.SubType),
		logger.S("group_id", evt.GroupID),
		logger.S("user_id", evt.UserID),
	)
	if err := c.notice.Handle(context.Background(), evt); err != nil {
		logger.Warn("通知处理失败", logger.Err(err))
	}
}

func parseLogLevel(s string) log.Level {
	switch s {
	case "debug":
		return log.DebugLevel
	case "warn":
		return log.WarnLevel
	case "error":
		return log.ErrorLevel
	default:
		return log.InfoLevel
	}
}
