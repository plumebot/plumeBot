// Package qqbot 实现 QQ 官方机器人连接器及私有 ID 映射层。
package qqbot

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/handler"
	"plumebot/pkg/config"
	"plumebot/pkg/logger"
)

const (
	rateLimitedReply   = "消息太多了，等会再说吧"
	sensitiveWordReply = "我拒绝回答"

	defaultImageFetchTimeout = 15 * time.Second
	defaultMsgDedupCap       = 1024
)

// ClientOptions 配置 QQBot Client 的可选运行与测试覆盖项。
type ClientOptions struct {
	TokenOptions   *TokenSourceOptions
	OpenAPIOptions *OpenAPIOptions
	GatewayOptions *GatewayOptions
	HTTPClient     *http.Client
	MsgDedupSize   int
}

// Client 实现 QQ 官方机器人连接器，管理网关连接、事件分发与生命周期。
type Client struct {
	appID       string
	selfID      string
	store       domain.Storage
	idmap       *IDMap
	tokenSource *TokenSource
	api         *OpenAPIClient
	gateway     *Gateway
	httpClient  *http.Client
	dedup       *msgIDDedup

	mu        sync.RWMutex
	msg       *handler.MessageHandler
	notice    *handler.NoticeHandler
	bound     bool
	started   bool
	closed    bool
	runWG     sync.WaitGroup
	closeOnce sync.Once
	closeErr  error
}

// New 创建 QQBot 连接器，初始化凭证、映射库与网关客户端。
func New(cfg config.QQBotConfig, dataDir string, store domain.Storage, opts ...ClientOptions) (*Client, error) {
	var opt ClientOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	var tsOpts []TokenSourceOptions
	if opt.TokenOptions != nil {
		tsOpts = append(tsOpts, *opt.TokenOptions)
	}
	tokenSource, err := NewTokenSource(cfg.AppID, cfg.ClientSecret, tsOpts...)
	if err != nil {
		return nil, err
	}

	idmap, err := OpenIDMap(dataDir)
	if err != nil {
		return nil, fmt.Errorf("qqbot: 打开私有映射库失败: %w", err)
	}

	selfID, err := idmap.ResolveOrCreate(IDKindBot, tokenSource.AppID())
	if err != nil {
		_ = idmap.Close()
		return nil, fmt.Errorf("qqbot: 初始化机器人自身映射 ID 失败: %w", err)
	}

	apiOpt := OpenAPIOptions{Sandbox: cfg.Sandbox}
	if opt.OpenAPIOptions != nil {
		apiOpt = *opt.OpenAPIOptions
	}
	api, err := NewOpenAPIClient(tokenSource.AppID(), tokenSource, apiOpt)
	if err != nil {
		_ = idmap.Close()
		return nil, err
	}

	httpClient := opt.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultImageFetchTimeout}
	}

	client := &Client{
		appID:       tokenSource.AppID(),
		selfID:      selfID,
		store:       store,
		idmap:       idmap,
		tokenSource: tokenSource,
		api:         api,
		httpClient:  httpClient,
		dedup:       newMsgIDDedup(opt.MsgDedupSize),
	}

	var gwOpts []GatewayOptions
	if opt.GatewayOptions != nil {
		gwOpts = append(gwOpts, *opt.GatewayOptions)
	}
	gw, err := NewGateway(api, tokenSource, client.handleDispatch, gwOpts...)
	if err != nil {
		_ = idmap.Close()
		return nil, err
	}
	client.gateway = gw

	return client, nil
}

func (c *Client) Platform() string {
	return entity.PlatformQQBot
}

func (c *Client) SelfID() string {
	return c.selfID
}

// BindHandlers 绑定消息与通知事件处理器。
func (c *Client) BindHandlers(msg *handler.MessageHandler, notice *handler.NoticeHandler) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.started {
		return
	}
	c.msg = msg
	c.notice = notice
	c.bound = true
}

// SessionContext 为主动发送场景构造绑定目标会话的上下文。
func (c *Client) SessionContext(ctx context.Context, session entity.Session) context.Context {
	traceID := "private:" + session.UserID
	if session.GroupID != "" {
		traceID = "group:" + session.GroupID
	}
	sctx := logger.Context(ctx, logger.S("trace_id", traceID))
	sctx = domain.WithSender(sctx, &qqSessionSender{
		api:        c.api,
		idmap:      c.idmap,
		httpClient: c.httpClient,
		session:    session,
	})
	sctx = domain.WithGroupManager(sctx, &qqSessionGroupManager{
		api:     c.api,
		idmap:   c.idmap,
		store:   c.store,
		session: session,
	})
	return sctx
}

// Run 启动网关长连接并阻塞至 ctx 取消或 Close 被调用。
func (c *Client) Run(ctx context.Context) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return entity.ErrClosed
	}
	if !c.bound || c.msg == nil {
		c.mu.Unlock()
		return errors.New("qqbot: 连接器尚未绑定事件处理器（需先调用 BindHandlers）")
	}
	if c.started {
		c.mu.Unlock()
		return errors.New("qqbot: 连接器已在运行中")
	}
	if ctx.Err() != nil {
		c.mu.Unlock()
		return nil
	}
	c.started = true
	c.runWG.Add(1)
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		c.started = false
		c.mu.Unlock()
		c.runWG.Done()
	}()

	return c.gateway.Run(ctx)
}

// Close 幂等关闭网关，等待在途任务结束后关闭映射库。
func (c *Client) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		gw := c.gateway
		api := c.api
		ts := c.tokenSource
		idmap := c.idmap
		c.mu.Unlock()

		var errs []error
		if gw != nil {
			if err := gw.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		c.runWG.Wait()
		if api != nil {
			api.CloseIdleConnections()
		}
		if ts != nil {
			ts.CloseIdleConnections()
		}
		if idmap != nil {
			if err := idmap.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		c.closeErr = errors.Join(errs...)
	})
	return c.closeErr
}

func (c *Client) handleDispatch(ctx context.Context, ev DispatchEvent) {
	c.mu.RLock()
	msgHandler := c.msg
	noticeHandler := c.notice
	c.mu.RUnlock()

	conv, isMsg, err := convertMessageEvent(ev, c.idmap, c.appID)
	if err != nil {
		logger.Warn("QQBot 入站消息转换失败",
			logger.S("event_type", ev.Type),
			logger.Err(err))
		return
	}
	if isMsg {
		if msgHandler == nil {
			return
		}
		if c.dedup.SeenOrAdd(conv.RawMsgID) {
			logger.Debug("忽略重复推送的 QQBot 入站消息",
				logger.S("event_type", ev.Type),
				logger.S("message_id", conv.RawMsgID),
				logger.I64("seq", ev.Seq))
			return
		}
		sender := newEventSender(c.api, c.idmap, c.httpClient, conv)
		sendCtx := domain.WithSender(ctx, sender)
		sendCtx = domain.WithGroupManager(sendCtx, newEventGroupManager(c.api, c.idmap, c.store, conv))
		if conv.Message.MessageType == "group" && conv.GroupOpenID != "" {
			if reader := newGroupMemberReader(c.api, c.idmap, conv.GroupOpenID); reader != nil {
				sendCtx = domain.WithGroupMemberReader(sendCtx, reader)
			}
		}
		sendCtx = logger.Context(sendCtx, logger.S("trace_id", msgTraceID(conv.Message)))
		logger.From(sendCtx).Debug("QQBot 入站消息已转换",
			logger.S("event_type", ev.Type),
			logger.S("message_id", conv.Message.MessageID),
			logger.B("mentioned", conv.Message.Mentioned),
			logger.I("mentions_count", conv.MentionsCount))

		if err := msgHandler.Handle(sendCtx, conv.Message); err != nil {
			if fixed := decideFixedReply(err); fixed != "" {
				replyErr := sender.Send(sendCtx, entity.Reply{
					Segments: []entity.Segment{{Kind: entity.SegmentKindText, Text: fixed}},
				})
				if replyErr != nil {
					logger.From(sendCtx).Warn("QQBot 固定文案回复失败（限流/敏感词）",
						logger.S("message_id", conv.Message.MessageID),
						logger.S("group_id", conv.Message.GroupID),
						logger.S("user_id", conv.Message.UserID),
						logger.Err(replyErr))
				} else {
					logger.From(sendCtx).Debug("QQBot 固定文案已发送（限流/敏感词）",
						logger.S("message_id", conv.Message.MessageID),
						logger.S("group_id", conv.Message.GroupID),
						logger.S("user_id", conv.Message.UserID))
				}
				return
			}
			logger.From(sendCtx).Warn("消息处理失败", logger.Err(err))
		}
		return
	}

	evt, isNotice, err := convertNoticeEvent(ev, c.idmap)
	if err != nil {
		logger.Warn("QQBot 通知事件转换失败",
			logger.S("event_type", ev.Type),
			logger.Err(err))
		return
	}
	if isNotice {
		logger.Info("收到通知事件",
			logger.S("platform", entity.PlatformQQBot),
			logger.S("type", string(evt.Type)),
			logger.S("sub_type", evt.SubType),
			logger.S("group_id", evt.GroupID),
			logger.S("user_id", evt.UserID))
		if noticeHandler != nil {
			if err := noticeHandler.Handle(ctx, evt); err != nil {
				logger.Warn("通知处理失败", logger.Err(err))
			}
		}
		return
	}

	logger.Debug("忽略未处理的 QQBot 网关事件",
		logger.S("event_type", ev.Type),
		logger.I64("seq", ev.Seq))
}

func msgTraceID(msg entity.Message) string {
	if msg.GroupID != "" {
		return "group:" + msg.GroupID
	}
	return "private:" + msg.UserID
}

func decideFixedReply(err error) string {
	if errors.Is(err, entity.ErrRateLimited) {
		return rateLimitedReply
	}
	if errors.Is(err, entity.ErrSensitiveWord) {
		return sensitiveWordReply
	}
	return ""
}

type msgIDDedup struct {
	mu   sync.Mutex
	ring []string
	seen map[string]struct{}
	next int
	cap  int
}

func newMsgIDDedup(capacity int) *msgIDDedup {
	if capacity <= 0 {
		capacity = defaultMsgDedupCap
	}
	return &msgIDDedup{
		ring: make([]string, 0, capacity),
		seen: make(map[string]struct{}, capacity),
		cap:  capacity,
	}
}

func (d *msgIDDedup) SeenOrAdd(id string) bool {
	if d == nil || id == "" {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.seen[id]; ok {
		return true
	}
	if len(d.ring) < d.cap {
		d.ring = append(d.ring, id)
	} else {
		evicted := d.ring[d.next]
		delete(d.seen, evicted)
		d.ring[d.next] = id
		d.next = (d.next + 1) % d.cap
	}
	d.seen[id] = struct{}{}
	return false
}
