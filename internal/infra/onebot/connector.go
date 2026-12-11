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

// Connector 将 OneBot Client 包装为 domain.Connector，支持两阶段绑定事件处理器。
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

func (c *Connector) Platform() string {
	return entity.PlatformOneBot
}

func (c *Connector) SelfID() string {
	return c.selfID
}

// BindHandlers 绑定消息与通知事件处理器。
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
		cfg:       c.cfg,
		cache:     c.cache,
		msg:       msg,
		notice:    notice,
		store:     c.store,
		botID:     botID,
		groupInfo: newGroupInfoSyncer(),
	}
	c.bound = true
	if c.runFn == nil {
		c.runFn = c.client.Run
	}
}

// SessionContext 为主动发送场景构造会话上下文。
func (c *Connector) SessionContext(ctx context.Context, session entity.Session) context.Context {
	c.mu.RLock()
	client := c.client
	c.mu.RUnlock()
	return client.SessionContext(ctx, session)
}

func (c *Connector) SyncGroupName(ctx context.Context, groupID string) (string, error) {
	c.mu.RLock()
	client := c.client
	c.mu.RUnlock()
	if client == nil {
		return "", entity.DirectorySyncErrorf("OneBot 连接器未就绪")
	}
	return client.SyncGroupName(ctx, groupID)
}

func (c *Connector) SyncPrivateName(ctx context.Context, userID string) (string, error) {
	c.mu.RLock()
	client := c.client
	c.mu.RUnlock()
	if client == nil {
		return "", entity.DirectorySyncErrorf("OneBot 连接器未就绪")
	}
	return client.SyncPrivateName(ctx, userID)
}

func (c *Connector) SyncMemberName(ctx context.Context, groupID, userID string) (string, error) {
	c.mu.RLock()
	client := c.client
	c.mu.RUnlock()
	if client == nil {
		return "", entity.DirectorySyncErrorf("OneBot 连接器未就绪")
	}
	return client.SyncMemberName(ctx, groupID, userID)
}

// Run 启动底层客户端，直到 ctx 取消、Close 调用或运行结束。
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

// Close 幂等关闭连接器并唤醒阻塞中的 Run。
func (c *Connector) Close() error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		close(c.closeCh)
	})
	return nil
}
