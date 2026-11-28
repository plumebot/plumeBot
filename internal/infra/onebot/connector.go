package onebot

import (
	"context"
	"errors"
	"strings"
	"sync"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/handler"
	"plumebot/internal/infra/imagecache"
	"plumebot/pkg/config"
)

// 编译期校验：Connector 实现 domain.Connector。
var _ domain.Connector = (*Connector)(nil)

// Connector 将既有 *Client 薄包装为可插拔的 domain.Connector，
// 采用 BindHandlers 两阶段绑定解耦 SelfID 读取与 EventService / Handler 构造顺序，
// 保持既有 onebot 业务与单测文件零改动，且对真实数字 QQ 号/群号不做任何数值范围拦截。
type Connector struct {
	cfg      config.OnebotConfig
	logLevel string
	cache    *imagecache.Cache
	store    domain.Storage
	selfID   string

	mu        sync.RWMutex
	client    *Client
	bound     bool
	runFn     func()
	started   bool
	closed    bool
	closeOnce sync.Once
	closeCh   chan struct{}
}

// NewConnector 创建第一阶段 OneBot 连接器实例；此时 SelfID() 立即可用，
// 待上层完成 EventService 与 Handler 组装后再经 BindHandlers 挂载事件处理入口。
func NewConnector(cfg config.OnebotConfig, logLevel string, cache *imagecache.Cache, store domain.Storage, selfID string) *Connector {
	if cfg.WsURL == "" {
		cfg.WsURL = config.DefaultWsURL
	}
	trimmedSelf := strings.TrimSpace(selfID)
	return &Connector{
		cfg:      cfg,
		logLevel: logLevel,
		cache:    cache,
		store:    store,
		selfID:   trimmedSelf,
		client:   New(cfg, logLevel, nil, nil, cache, store, trimmedSelf),
		closeCh:  make(chan struct{}),
	}
}

// Platform 返回平台唯一标识 "onebot"。
func (c *Connector) Platform() string {
	return entity.PlatformOneBot
}

// SelfID 返回注入业务层的 bot 自身 QQ 号标识。
func (c *Connector) SelfID() string {
	return c.selfID
}

// BindHandlers 完成第二阶段事件入口挂载，在不重复触发全局日志级别改写的前提下挂载处理器。
func (c *Connector) BindHandlers(msg *handler.MessageHandler, notice *handler.NoticeHandler) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.started {
		return
	}
	var botID int64
	if c.client != nil {
		botID = c.client.botID
	}
	c.client = &Client{
		cfg:    c.cfg,
		cache:  c.cache,
		msg:    msg,
		notice: notice,
		store:  c.store,
		botID:  botID,
	}
	c.bound = true
	if c.runFn == nil {
		c.runFn = c.client.Run
	}
}

// SessionContext 为无入站事件的主动场景（插件定时计划回调）构造会话上下文。
// 直接委托底层 *Client，对所有真实数字 QQ 号与群号不做任何数值范围拦截。
func (c *Connector) SessionContext(ctx context.Context, session entity.Session) context.Context {
	c.mu.RLock()
	client := c.client
	c.mu.RUnlock()
	return client.SessionContext(ctx, session)
}

// Run 启动底层 OneBot 客户端并阻塞等待 ctx 取消或 Close 调用。
// ZeroBot v1.8.2 的 RunAndBlock 无官方停止 API，监听到 ctx.Done() 后直接释放等待，由进程退出回收后台循环。
func (c *Connector) Run(ctx context.Context) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return entity.ErrClosed
	}
	if !c.bound || c.client == nil || c.runFn == nil {
		c.mu.Unlock()
		return errors.New("onebot: 连接器尚未绑定事件处理器（需先调用 BindHandlers）")
	}
	if c.started {
		c.mu.Unlock()
		return errors.New("onebot: 连接器已在运行中")
	}
	if ctx.Err() != nil {
		c.mu.Unlock()
		return nil
	}
	c.started = true
	runFn := c.runFn
	c.mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		runFn()
	}()

	select {
	case <-ctx.Done():
		return nil
	case <-c.closeCh:
		return nil
	case <-done:
		return nil
	}
}

// Close 幂等标记连接器关闭并唤醒可能正在阻塞的 Run。
func (c *Connector) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		close(c.closeCh)
	})
	return nil
}
