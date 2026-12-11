package qqbot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/RomiChan/websocket"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
)

const (
	IntentGroupAndC2C = 1 << 25

	opDispatch       = 0
	opHeartbeat      = 1
	opIdentify       = 2
	opResume         = 6
	opReconnect      = 7
	opInvalidSession = 9
	opHello          = 10
	opHeartbeatACK   = 11

	wsCloseAuthFailed        = 4004
	wsCloseInvalidSession    = 4006
	wsCloseInvalidSeq        = 4007
	wsCloseSessionTimedOut   = 4009
	wsCloseInvalidShard      = 4010
	wsCloseShardingRequired  = 4011
	wsCloseInvalidAPIVersion = 4012
	wsCloseInvalidIntent     = 4013
	wsCloseDisallowedIntent  = 4014

	defaultWorkerCount        = 32
	defaultDispatchQueueSize  = 256
	defaultDrainTimeout       = 15 * time.Second
	defaultCancelGraceTimeout = 2 * time.Second
	defaultInitialBackoff     = 1 * time.Second
	defaultMaxBackoff         = 30 * time.Second
	defaultReconnectDelay     = 200 * time.Millisecond
	defaultHelloTimeout       = 10 * time.Second
	defaultWSWriteTimeout     = 5 * time.Second
	defaultHeartbeatFallback  = 41250 * time.Millisecond
	gatewayURLCacheTTL        = 15 * time.Minute
)

// DispatchEvent 表示网关下发的单条业务事件。
type DispatchEvent struct {
	Type        string
	Seq         int64
	Data        json.RawMessage
	SessionID   string
	BotUserID   string
	BotUsername string
}

// DispatchHandler 处理网关异步派发的业务事件。
type DispatchHandler func(ctx context.Context, event DispatchEvent)

// GatewayOptions 配置 WebSocket Gateway 运行参数。
type GatewayOptions struct {
	Intents            int
	Shard              [2]int
	Dialer             *websocket.Dialer
	WorkerCount        int
	DispatchQueueSize  int
	DrainTimeout       time.Duration
	InitialBackoff     time.Duration
	MaxBackoff         time.Duration
	ReconnectDelay     time.Duration
	HelloTimeout       time.Duration
	GatewayURLCacheTTL time.Duration
	Now                func() time.Time
}

type wsPayload struct {
	Op int             `json:"op"`
	D  json.RawMessage `json:"d,omitempty"`
	S  *int64          `json:"s,omitempty"`
	T  string          `json:"t,omitempty"`
}

type wsOutPayload struct {
	Op int `json:"op"`
	D  any `json:"d"`
}

type helloPayload struct {
	HeartbeatInterval int64 `json:"heartbeat_interval"`
}

type identifyPayload struct {
	Token      string            `json:"token"`
	Intents    int               `json:"intents"`
	Shard      [2]int            `json:"shard"`
	Properties map[string]string `json:"properties"`
}

type resumePayload struct {
	Token     string `json:"token"`
	SessionID string `json:"session_id"`
	Seq       int64  `json:"seq"`
}

type readyPayload struct {
	Version   int    `json:"version"`
	SessionID string `json:"session_id"`
	User      struct {
		ID       string `json:"id"`
		Username string `json:"username"`
		Bot      bool   `json:"bot"`
	} `json:"user"`
}

type connAction int

const (
	connActionBackoff connAction = iota
	connActionReconnectImmediate
)

// Gateway 管理 QQ 官方机器人 WebSocket 长连接、心跳、重连与异步派发。
type Gateway struct {
	api         *OpenAPIClient
	tokenSource *TokenSource
	opts        GatewayOptions

	mu                 sync.RWMutex
	handler            DispatchHandler
	sessionID          string
	botUserID          string
	botUsername        string
	lastSeq            int64
	hasSeq             bool
	cachedGatewayURL   string
	cachedGatewayURLAt time.Time
	started            bool
	closed             bool
	closeOnce          sync.Once
	closeCh            chan struct{}
	lastACKUnixNano    atomic.Int64
}

func NewGateway(api *OpenAPIClient, tokenSource *TokenSource, handler DispatchHandler, opts ...GatewayOptions) (*Gateway, error) {
	if api == nil {
		return nil, errors.New("qqbot ws: api 客户端不能为空")
	}
	if tokenSource == nil {
		return nil, errors.New("qqbot ws: tokenSource 不能为空")
	}

	var opt GatewayOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	if opt.Intents == 0 {
		opt.Intents = IntentGroupAndC2C
	}
	if opt.Shard == [2]int{0, 0} {
		opt.Shard = [2]int{0, 1}
	}
	if opt.Dialer == nil {
		dialerCopy := *websocket.DefaultDialer
		opt.Dialer = &dialerCopy
	}
	if opt.WorkerCount <= 0 {
		opt.WorkerCount = defaultWorkerCount
	}
	if opt.DispatchQueueSize <= 0 {
		opt.DispatchQueueSize = defaultDispatchQueueSize
	}
	if opt.DrainTimeout <= 0 {
		opt.DrainTimeout = defaultDrainTimeout
	}
	if opt.InitialBackoff <= 0 {
		opt.InitialBackoff = defaultInitialBackoff
	}
	if opt.MaxBackoff <= 0 {
		opt.MaxBackoff = defaultMaxBackoff
	}
	if opt.MaxBackoff < opt.InitialBackoff {
		opt.MaxBackoff = opt.InitialBackoff
	}
	if opt.ReconnectDelay <= 0 {
		opt.ReconnectDelay = defaultReconnectDelay
	}
	if opt.HelloTimeout <= 0 {
		opt.HelloTimeout = defaultHelloTimeout
	}
	if opt.GatewayURLCacheTTL <= 0 {
		opt.GatewayURLCacheTTL = gatewayURLCacheTTL
	}
	if opt.Now == nil {
		opt.Now = time.Now
	}

	return &Gateway{
		api:         api,
		tokenSource: tokenSource,
		opts:        opt,
		handler:     handler,
		closeCh:     make(chan struct{}),
	}, nil
}

func (g *Gateway) SetDispatchHandler(h DispatchHandler) {
	g.mu.Lock()
	g.handler = h
	g.mu.Unlock()
}

func (g *Gateway) SessionID() string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.sessionID
}

func (g *Gateway) BotUserID() string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.botUserID
}

func (g *Gateway) BotUsername() string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.botUsername
}

func (g *Gateway) LastSeq() (int64, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.lastSeq, g.hasSeq
}

func (g *Gateway) LastHeartbeatACK() time.Time {
	ns := g.lastACKUnixNano.Load()
	if ns <= 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

// Close 幂等关闭网关并通知主循环退出。
func (g *Gateway) Close() error {
	g.closeOnce.Do(func() {
		g.mu.Lock()
		g.closed = true
		g.mu.Unlock()
		close(g.closeCh)
	})
	return nil
}

// Run 启动长连接主循环并在退出前排空在途派发任务。
func (g *Gateway) Run(ctx context.Context) error {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return entity.ErrClosed
	}
	if g.started {
		g.mu.Unlock()
		return errors.New("qqbot ws: Gateway 已在运行中")
	}
	if ctx.Err() != nil {
		g.mu.Unlock()
		return nil
	}
	g.started = true
	g.mu.Unlock()

	defer func() {
		g.mu.Lock()
		g.started = false
		g.mu.Unlock()
	}()

	dispatchCh := make(chan DispatchEvent, g.opts.DispatchQueueSize)
	workerCtx, workerCancel := context.WithCancel(context.Background())

	var workerWG sync.WaitGroup
	for i := 0; i < g.opts.WorkerCount; i++ {
		workerWG.Add(1)
		go func() {
			defer workerWG.Done()
			for ev := range dispatchCh {
				g.invokeDispatchHandler(workerCtx, ev)
			}
		}()
	}

	loopCtx, loopCancel := context.WithCancel(ctx)
	defer loopCancel()
	go func() {
		select {
		case <-g.closeCh:
			loopCancel()
		case <-loopCtx.Done():
		}
	}()

	var tokenRefreshWG sync.WaitGroup
	tokenRefreshWG.Add(1)
	go func() {
		defer tokenRefreshWG.Done()
		g.tokenSource.RunAutoRefresh(loopCtx)
	}()

	backoff := g.opts.InitialBackoff
	resumeFastPath := false

	for !g.shouldStop(loopCtx) {
		fastResume := resumeFastPath
		resumeFastPath = false

		gwURL, err := g.resolveGatewayURL(loopCtx, fastResume)
		if err != nil {
			if g.shouldStop(loopCtx) {
				break
			}
			logger.Warn("QQBot 获取 Gateway 接入点失败，准备退避重试", logger.Err(err), logger.Any("backoff", backoff))
			if !g.sleep(loopCtx, backoff) {
				break
			}
			backoff = nextBackoff(backoff, g.opts.MaxBackoff)
			continue
		}

		tok, err := g.tokenSource.Token(loopCtx)
		if err != nil {
			if g.shouldStop(loopCtx) {
				break
			}
			logger.Warn("QQBot 连接前获取凭证失败，准备退避重试", logger.Err(err), logger.Any("backoff", backoff))
			if !g.sleep(loopCtx, backoff) {
				break
			}
			backoff = nextBackoff(backoff, g.opts.MaxBackoff)
			continue
		}

		conn, resp, err := g.opts.Dialer.DialContext(loopCtx, gwURL, nil)
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		if err != nil {
			g.clearGatewayURLCache()
			if g.shouldStop(loopCtx) {
				break
			}
			logger.Warn("QQBot WebSocket 握手失败，准备退避重试",
				logger.S("gateway_url", gwURL),
				logger.Err(err),
				logger.Any("backoff", backoff))
			if !g.sleep(loopCtx, backoff) {
				break
			}
			backoff = nextBackoff(backoff, g.opts.MaxBackoff)
			continue
		}

		action, sessionHealthy := g.serveConn(loopCtx, conn, tok, dispatchCh)
		if !sessionHealthy {
			g.clearGatewayURLCache()
		}
		if sessionHealthy {
			backoff = g.opts.InitialBackoff
		}
		resumeFastPath = action == connActionReconnectImmediate && sessionHealthy && g.SessionID() != ""
		if g.shouldStop(loopCtx) {
			break
		}

		switch action {
		case connActionReconnectImmediate:
			if !g.sleep(loopCtx, g.opts.ReconnectDelay) {
				break
			}
		default:
			if !g.sleep(loopCtx, backoff) {
				break
			}
			backoff = nextBackoff(backoff, g.opts.MaxBackoff)
		}
	}

	loopCancel()
	tokenRefreshWG.Wait()
	close(dispatchCh)

	workersDone := make(chan struct{})
	go func() {
		workerWG.Wait()
		close(workersDone)
	}()

	timer := time.NewTimer(g.opts.DrainTimeout)
	defer timer.Stop()

	select {
	case <-workersDone:
		workerCancel()
	case <-timer.C:
		logger.Warn("QQBot Gateway 在途 Worker 排空超时，取消剩余上下文",
			logger.Any("drain_timeout", g.opts.DrainTimeout))
		workerCancel()
		graceTimer := time.NewTimer(min(defaultCancelGraceTimeout, g.opts.DrainTimeout))
		select {
		case <-workersDone:
		case <-graceTimer.C:
		}
		graceTimer.Stop()
	}

	return nil
}

func (g *Gateway) serveConn(
	ctx context.Context,
	rawConn *websocket.Conn,
	accessToken string,
	dispatchCh chan<- DispatchEvent,
) (action connAction, sessionHealthy bool) {
	sc := newSafeWSConn(rawConn)
	connDone := make(chan struct{})
	defer func() {
		close(connDone)
		sc.closeRaw()
	}()

	// 收到停止信号时发送 1000 关闭帧并断开连接，唤醒阻塞的读循环。
	go func() {
		select {
		case <-ctx.Done():
			sc.gracefulClose()
		case <-g.closeCh:
			sc.gracefulClose()
		case <-connDone:
		}
	}()

	_ = rawConn.SetReadDeadline(time.Now().Add(g.opts.HelloTimeout))
	helloFrame, err := readWSFrame(rawConn)
	if err != nil {
		if !g.shouldStop(ctx) {
			logger.Warn("QQBot Gateway 读取 Hello 帧失败", logger.Err(err))
		}
		return connActionBackoff, false
	}
	_ = rawConn.SetReadDeadline(time.Time{})

	if helloFrame.Op != opHello {
		logger.Warn("QQBot Gateway 首帧非 Hello (op=10)", logger.I("op", helloFrame.Op))
		return connActionBackoff, false
	}

	var hello helloPayload
	if err := json.Unmarshal(helloFrame.D, &hello); err != nil {
		logger.Warn("QQBot Gateway 解析 Hello 载荷失败", logger.Err(err))
		return connActionBackoff, false
	}
	hbInterval := time.Duration(hello.HeartbeatInterval) * time.Millisecond
	if hbInterval <= 0 {
		hbInterval = defaultHeartbeatFallback
	}

	wasResume, err := g.sendAuthFrame(sc, accessToken)
	if err != nil {
		if !g.shouldStop(ctx) {
			logger.Warn("QQBot Gateway 发送鉴权/恢复帧失败", logger.Err(err))
		}
		return connActionBackoff, false
	}

	var unackedHeartbeats atomic.Int32
	g.lastACKUnixNano.Store(time.Now().UnixNano())

	hbStop := make(chan struct{})
	defer close(hbStop)

	go g.heartbeatLoop(sc, hbInterval, &unackedHeartbeats, hbStop, connDone)

	for {
		frame, err := readWSFrame(rawConn)
		if err != nil {
			if g.shouldStop(ctx) {
				return connActionBackoff, sessionHealthy
			}
			var closeErr *websocket.CloseError
			if errors.As(err, &closeErr) {
				safeText := redactSensitive(closeErr.Text, accessToken)
				switch closeErr.Code {
				case wsCloseAuthFailed:
					g.tokenSource.Invalidate(accessToken)
					g.clearSession()
					logger.Warn("QQBot Gateway 鉴权失败断开 (4004)，已失效凭证并清空会话",
						logger.I("close_code", closeErr.Code),
						logger.S("close_text", safeText))
					return connActionBackoff, false
				case wsCloseInvalidSession, wsCloseInvalidSeq:
					g.clearSession()
					logger.Warn("QQBot Gateway 会话或序列号无效断开，已清空会话并将重新 Identify",
						logger.I("close_code", closeErr.Code),
						logger.S("close_text", safeText))
					return connActionBackoff, false
				case wsCloseSessionTimedOut:
					if wasResume && !sessionHealthy {
						g.clearSession()
						logger.Warn("QQBot Gateway Resume 会话已过期 (4009)，已清空会话并将重新 Identify",
							logger.I("close_code", closeErr.Code),
							logger.S("close_text", safeText))
					} else {
						logger.Warn("QQBot Gateway 会话超时断开 (4009)，准备重连",
							logger.I("close_code", closeErr.Code),
							logger.S("close_text", safeText))
					}
					return connActionBackoff, false
				case wsCloseInvalidShard, wsCloseShardingRequired, wsCloseInvalidAPIVersion:
					g.clearSession()
					logger.Warn("QQBot Gateway 协议/分片参数错误断开，已清空会话",
						logger.I("close_code", closeErr.Code),
						logger.S("close_text", safeText))
					return connActionBackoff, false
				case wsCloseInvalidIntent, wsCloseDisallowedIntent:
					g.clearSession()
					logger.Warn("QQBot Gateway 事件订阅权限被拒断开，请检查 QQ 开放平台后台事件订阅权限配置",
						logger.I("close_code", closeErr.Code),
						logger.I("intents", g.opts.Intents),
						logger.S("close_text", safeText))
					return connActionBackoff, false
				}
			}
			logger.Warn("QQBot Gateway 连接断开", logger.Err(err))
			return connActionBackoff, sessionHealthy
		}

		switch frame.Op {
		case opDispatch:
			var seq int64
			if frame.S != nil {
				seq = *frame.S
				g.setLastSeq(seq)
			} else {
				seq, _ = g.LastSeq()
			}

			switch frame.T {
			case "READY":
				var ready readyPayload
				if err := json.Unmarshal(frame.D, &ready); err != nil || strings.TrimSpace(ready.SessionID) == "" {
					logger.Warn("QQBot Gateway READY 事件无效或缺少 session_id，清空会话并重连",
						logger.Err(err))
					g.clearSession()
					return connActionBackoff, false
				}
				g.setReadyState(ready.SessionID, ready.User.ID, ready.User.Username)
				sessionHealthy = true
				logger.Info("QQBot Gateway 会话已建立 (READY)",
					logger.S("session_id", ready.SessionID),
					logger.S("bot_user_id", ready.User.ID),
					logger.S("bot_username", ready.User.Username))
				continue
			case "RESUMED":
				sessionHealthy = true
				logger.Info("QQBot Gateway 会话已恢复 (RESUMED)",
					logger.S("session_id", g.SessionID()))
				continue
			}

			sessID, botUID, botName := g.snapshotIdentity()
			ev := DispatchEvent{
				Type:        frame.T,
				Seq:         seq,
				Data:        append(json.RawMessage(nil), frame.D...),
				SessionID:   sessID,
				BotUserID:   botUID,
				BotUsername: botName,
			}
			select {
			case dispatchCh <- ev:
			default:
				logger.Warn("QQBot Gateway 异步派发队列已满，丢弃事件以保护心跳读循环",
					logger.S("event_type", frame.T),
					logger.I64("seq", seq))
			}

		case opHeartbeat:
			if err := g.sendHeartbeat(sc); err != nil && !g.shouldStop(ctx) {
				logger.Warn("QQBot Gateway 响应服务端心跳失败", logger.Err(err))
				return connActionBackoff, sessionHealthy
			}

		case opHeartbeatACK:
			unackedHeartbeats.Store(0)
			g.lastACKUnixNano.Store(time.Now().UnixNano())

		case opReconnect:
			logger.Info("QQBot Gateway 收到服务端 Reconnect (op=7)，即将使用 Resume 重连",
				logger.S("session_id", g.SessionID()))
			return connActionReconnectImmediate, sessionHealthy

		case opInvalidSession:
			logger.Warn("QQBot Gateway 收到 Invalid Session (op=9)，清空会话并退避重连")
			g.clearSession()
			return connActionBackoff, false
		}
	}
}

func (g *Gateway) sendAuthFrame(sc *safeWSConn, accessToken string) (bool, error) {
	sessID, seq, _ := g.snapshotSession()
	bearer := "QQBot " + accessToken

	if sessID != "" {
		logger.Info("QQBot Gateway 发送 Resume (op=6)",
			logger.S("session_id", sessID),
			logger.I64("seq", seq))
		return true, sc.writeJSON(wsOutPayload{
			Op: opResume,
			D: resumePayload{
				Token:     bearer,
				SessionID: sessID,
				Seq:       seq,
			},
		})
	}

	logger.Info("QQBot Gateway 发送 Identify (op=2)",
		logger.I("intents", g.opts.Intents))
	return false, sc.writeJSON(wsOutPayload{
		Op: opIdentify,
		D: identifyPayload{
			Token:   bearer,
			Intents: g.opts.Intents,
			Shard:   g.opts.Shard,
			Properties: map[string]string{
				"$os":      runtime.GOOS,
				"$browser": "plumebot",
				"$device":  "plumebot",
			},
		},
	})
}

func (g *Gateway) heartbeatLoop(
	sc *safeWSConn,
	interval time.Duration,
	unacked *atomic.Int32,
	hbStop <-chan struct{},
	connDone <-chan struct{},
) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-hbStop:
			return
		case <-connDone:
			return
		case <-ticker.C:
			if unacked.Load() >= 2 {
				logger.Warn("QQBot Gateway 连续两个心跳周期未收到 ACK，主动断开触发重连")
				sc.closeRaw()
				return
			}
			unacked.Add(1)
			if err := g.sendHeartbeat(sc); err != nil {
				sc.closeRaw()
				return
			}
		}
	}
}

func (g *Gateway) sendHeartbeat(sc *safeWSConn) error {
	seq, hasSeq := g.LastSeq()
	var d any
	if hasSeq {
		d = seq
	}
	return sc.writeJSON(wsOutPayload{
		Op: opHeartbeat,
		D:  d,
	})
}

func (g *Gateway) invokeDispatchHandler(ctx context.Context, ev DispatchEvent) {
	g.mu.RLock()
	h := g.handler
	g.mu.RUnlock()
	if h == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			logger.Error("QQBot Dispatch 处理器发生 panic",
				logger.S("event_type", ev.Type),
				logger.I64("seq", ev.Seq),
				logger.Any("panic", r))
		}
	}()
	h(ctx, ev)
}

func (g *Gateway) setLastSeq(seq int64) {
	g.mu.Lock()
	g.lastSeq = seq
	g.hasSeq = true
	g.mu.Unlock()
}

func (g *Gateway) setReadyState(sessionID, botUserID, botUsername string) {
	g.mu.Lock()
	g.sessionID = strings.TrimSpace(sessionID)
	if trimmedUID := strings.TrimSpace(botUserID); trimmedUID != "" {
		g.botUserID = trimmedUID
	}
	if trimmedName := strings.TrimSpace(botUsername); trimmedName != "" {
		g.botUsername = trimmedName
	}
	g.mu.Unlock()
}

func (g *Gateway) clearSession() {
	g.mu.Lock()
	g.sessionID = ""
	g.lastSeq = 0
	g.hasSeq = false
	g.mu.Unlock()
}

func (g *Gateway) resolveGatewayURL(ctx context.Context, allowStaleForResume bool) (string, error) {
	now := g.opts.Now()
	g.mu.RLock()
	cached := g.cachedGatewayURL
	cachedAt := g.cachedGatewayURLAt
	sessID := g.sessionID
	g.mu.RUnlock()

	if cached != "" {
		if allowStaleForResume && sessID != "" {
			return cached, nil
		}
		if !cachedAt.IsZero() && !now.Before(cachedAt) && now.Sub(cachedAt) < g.opts.GatewayURLCacheTTL {
			return cached, nil
		}
	}

	gwURL, err := g.api.GatewayURL(ctx)
	if err != nil {
		return "", err
	}

	g.mu.Lock()
	g.cachedGatewayURL = gwURL
	g.cachedGatewayURLAt = g.opts.Now()
	g.mu.Unlock()
	return gwURL, nil
}

func (g *Gateway) clearGatewayURLCache() {
	g.mu.Lock()
	g.cachedGatewayURL = ""
	g.cachedGatewayURLAt = time.Time{}
	g.mu.Unlock()
}

func (g *Gateway) snapshotIdentity() (sessionID, botUserID, botUsername string) {
	g.mu.RLock()
	sessionID = g.sessionID
	botUserID = g.botUserID
	botUsername = g.botUsername
	g.mu.RUnlock()
	return sessionID, botUserID, botUsername
}

func (g *Gateway) snapshotSession() (sessionID string, seq int64, hasSeq bool) {
	g.mu.RLock()
	sessionID = g.sessionID
	seq = g.lastSeq
	hasSeq = g.hasSeq
	g.mu.RUnlock()
	return sessionID, seq, hasSeq
}

func (g *Gateway) shouldStop(ctx context.Context) bool {
	if ctx.Err() != nil {
		return true
	}
	g.mu.RLock()
	closed := g.closed
	g.mu.RUnlock()
	return closed
}

func (g *Gateway) sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return !g.shouldStop(ctx)
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-g.closeCh:
		return false
	case <-timer.C:
		return true
	}
}

func nextBackoff(cur, maxDur time.Duration) time.Duration {
	next := cur * 2
	if next <= 0 || next > maxDur {
		return maxDur
	}
	return next
}

func readWSFrame(conn *websocket.Conn) (wsPayload, error) {
	_, data, err := conn.ReadMessage()
	if err != nil {
		return wsPayload{}, err
	}
	var frame wsPayload
	if err := json.Unmarshal(data, &frame); err != nil {
		return wsPayload{}, fmt.Errorf("解析网关 JSON 帧失败: %w", err)
	}
	return frame, nil
}

// safeWSConn 串行化单个 WebSocket 连接的并发写操作。
type safeWSConn struct {
	conn      *websocket.Conn
	writeMu   sync.Mutex
	closed    bool
	closeOnce sync.Once
}

func newSafeWSConn(conn *websocket.Conn) *safeWSConn {
	return &safeWSConn{conn: conn}
}

func (s *safeWSConn) writeJSON(v any) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.closed {
		return entity.ErrClosed
	}
	_ = s.conn.SetWriteDeadline(time.Now().Add(defaultWSWriteTimeout))
	return s.conn.WriteJSON(v)
}

func (s *safeWSConn) gracefulClose() {
	s.writeMu.Lock()
	if !s.closed {
		s.closed = true
		_ = s.conn.SetWriteDeadline(time.Now().Add(defaultWSWriteTimeout))
		_ = s.conn.WriteMessage(
			websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""),
		)
	}
	s.writeMu.Unlock()
	s.closeRaw()
}

func (s *safeWSConn) closeRaw() {
	s.closeOnce.Do(func() {
		s.writeMu.Lock()
		s.closed = true
		s.writeMu.Unlock()
		_ = s.conn.Close()
	})
}
