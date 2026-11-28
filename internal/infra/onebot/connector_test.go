package onebot

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/handler"
	"plumebot/pkg/config"
)

func TestConnectorTwoPhaseWiringAndLifecycle(t *testing.T) {
	conn := NewConnector(config.OnebotConfig{}, "info", nil, nil, "  1527301260  ")

	// 第一阶段：BindHandlers 之前 Platform() 与 SelfID() 立即可用。
	if got := conn.Platform(); got != entity.PlatformOneBot {
		t.Fatalf("Platform() = %q，期望 %q", got, entity.PlatformOneBot)
	}
	if got := conn.SelfID(); got != "1527301260" {
		t.Fatalf("SelfID() = %q，期望 1527301260", got)
	}

	// 未绑定处理器直接 Run 必须报错拒绝。
	if err := conn.Run(context.Background()); err == nil {
		t.Fatal("BindHandlers 之前调用 Run 应返回错误")
	}

	// 注入可控运行函数以避免单测拉起 ZeroBot 全局无限重连循环，同时验证 BindHandlers 构造内部 Client。
	var started atomic.Int32
	blockCh := make(chan struct{})
	conn.runFn = func() {
		started.Add(1)
		<-blockCh
	}

	msgH := handler.NewMessageHandler(nil)
	noticeH := handler.NewNoticeHandler(nil)
	conn.BindHandlers(msgH, noticeH)

	if conn.client == nil {
		t.Fatal("BindHandlers 后内部 client 不应为 nil")
	}
	if conn.client.cfg.WsURL != config.DefaultWsURL {
		t.Fatalf("空 WsURL 应兜底 %q，实际 %q", config.DefaultWsURL, conn.client.cfg.WsURL)
	}
	if conn.client.botID != 1527301260 {
		t.Fatalf("client.botID = %d，期望 1527301260", conn.client.botID)
	}

	// 启动 Run 并验证监听 ctx.Done() 立即释放等待。
	runCtx, cancel := context.WithCancel(context.Background())
	runErrCh := make(chan error, 1)
	go func() {
		runErrCh <- conn.Run(runCtx)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for started.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if started.Load() != 1 {
		cancel()
		close(blockCh)
		t.Fatal("Run 未拉起底层运行循环")
	}

	// 运行期间二次调用 Run 应报错拒绝。
	if err := conn.Run(context.Background()); err == nil {
		t.Fatal("重复调用 Run 应返回错误")
	}

	cancel()
	select {
	case err := <-runErrCh:
		if err != nil {
			t.Fatalf("ctx 取消后 Run 应返回 nil，实际 %v", err)
		}
	case <-time.After(2 * time.Second):
		close(blockCh)
		t.Fatal("ctx 取消后 Run 未及时退出")
	}
	close(blockCh)

	// Close 幂等，关闭后再次 Run 返回 entity.ErrClosed。
	if err := conn.Close(); err != nil {
		t.Fatalf("首次 Close 失败: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("二次幂等 Close 失败: %v", err)
	}
	if err := conn.Run(context.Background()); !errors.Is(err, entity.ErrClosed) {
		t.Fatalf("Close 后调用 Run 期望 ErrClosed，实际 %v", err)
	}
}

func TestConnectorRunPreCanceledContext(t *testing.T) {
	conn := NewConnector(config.OnebotConfig{WsURL: "ws://127.0.0.1:3001"}, "warn", nil, nil, "10001")
	var called atomic.Bool
	conn.runFn = func() {
		called.Store(true)
	}
	conn.BindHandlers(handler.NewMessageHandler(nil), handler.NewNoticeHandler(nil))

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := conn.Run(ctx); err != nil {
		t.Fatalf("预取消 ctx 调用 Run 应返回 nil，实际 %v", err)
	}
	if called.Load() {
		t.Fatal("预取消 ctx 不应启动底层运行循环")
	}
}

func TestConnectorSessionContextZeroNumericRangeInterception(t *testing.T) {
	conn := NewConnector(config.OnebotConfig{}, "error", nil, nil, "10001")
	// BindHandlers 之前调用 SessionContext 也应安全可用（不重复触发全局状态写竞态）。
	preCtx := conn.SessionContext(context.Background(), entity.Session{GroupID: "12345", UserID: "67890"})
	if s, ok := domain.SenderFrom(preCtx); !ok || s == nil {
		t.Fatal("BindHandlers 之前 SessionContext 也应正常注入 Sender")
	}
	conn.BindHandlers(handler.NewMessageHandler(nil), handler.NewNoticeHandler(nil))

	// 验证传统 5~10 位、NTQQ 11 位及更高位纯数字账号/群号均正常注入 Sender 与 GroupManager，不做任何数值范围拦截。
	cases := []entity.Session{
		{GroupID: "12345", UserID: "67890"},
		{GroupID: "9876543210", UserID: "1234567890"},
		{GroupID: "10987654321", UserID: "10123456789"},
		{GroupID: "80000000001", UserID: "80000000002"},
		{GroupID: "123456789012", UserID: "234567890123"},
	}
	for _, sess := range cases {
		sctx := conn.SessionContext(context.Background(), sess)
		sender, ok := domain.SenderFrom(sctx)
		if !ok || sender == nil {
			t.Fatalf("session=%+v 未注入 Sender", sess)
		}
		gm, ok := domain.GroupManagerFrom(sctx)
		if !ok || gm == nil {
			t.Fatalf("session=%+v 未注入 GroupManager", sess)
		}
		// 无在线 ZeroBot 连接时应走到「OneBot 未连接」而非「无效的目标会话」，证明长位数数字 ID 未被拦截。
		err := sender.Send(sctx, entity.Reply{Segments: []entity.Segment{{Kind: entity.SegmentKindText, Text: "ping"}}})
		if err == nil || !strings.Contains(err.Error(), "OneBot 未连接") {
			t.Fatalf("session=%+v 期望走到连接检查而非被号段拦截，实际 err=%v", sess, err)
		}
	}
}
