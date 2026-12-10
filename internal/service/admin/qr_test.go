package admin

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"plumebot/internal/domain/entity"
	"plumebot/internal/infra/sqlite"
	"plumebot/pkg/jwt"
)

type fakeQRProvider struct {
	platform string
	cleanups atomic.Int32
	startFn  func(ctx context.Context, target entity.QRConnectTarget) (entity.QRStartResult, error)
	pollFn   func(ctx context.Context, handle any) (entity.QRPollResult, error)
}

func (f *fakeQRProvider) Platform() string { return f.platform }
func (f *fakeQRProvider) Start(ctx context.Context, target entity.QRConnectTarget) (entity.QRStartResult, error) {
	return f.startFn(ctx, target)
}
func (f *fakeQRProvider) Poll(ctx context.Context, handle any) (entity.QRPollResult, error) {
	return f.pollFn(ctx, handle)
}
func (f *fakeQRProvider) Cleanup(_ any) {
	f.cleanups.Add(1)
}

func TestQRConnectServiceCreateUpdateCancelAndBounds(t *testing.T) {
	store, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	qqProv := &fakeQRProvider{
		platform: entity.PlatformQQBot,
		startFn: func(_ context.Context, target entity.QRConnectTarget) (entity.QRStartResult, error) {
			return entity.QRStartResult{
				QRImage:   "data:image/png;base64,AAAA",
				QRURL:     "https://q.qq.com/qqbot/openclaw/connect.html?task_id=t1",
				ExpiresAt: time.Now().Add(5 * time.Minute).Unix(),
				Handle:    target.ConfigName,
			}, nil
		},
		pollFn: func(_ context.Context, handle any) (entity.QRPollResult, error) {
			return entity.QRPollResult{
				Status:       entity.QRStatusSucceeded,
				Message:      "ok",
				AccountHint:  "10203040",
				AppID:        "10203040",
				ClientSecret: "plain-secret-never-return",
			}, nil
		},
	}

	svc := NewService(
		store,
		nil,
		jwt.NewManager("test-secret", time.Hour),
		WithPlatformDefaults(
			entity.OneBotPlatformConfig{WsURL: "ws://127.0.0.1:3001"},
			entity.QQBotPlatformConfig{},
			entity.PlatformQQBot,
		),
		WithRuntimePlatformConfig("qqbot-qr"),
		WithEnvLookup(func(string) string { return "" }),
		WithQRProviders(qqProv),
	)
	ctx := context.Background()

	// 1. QQBot 扫码新建配置：成功后写入 DB，返回脱敏视图（绝不含明文密钥），并清理会话。
	sess, err := svc.StartQRConnect(ctx, "admin", entity.QRConnectStartRequest{
		Mode:        "create",
		ConfigName:  "qqbot-qr",
		DisplayName: "扫码新建号",
		Platform:    entity.PlatformQQBot,
		Sandbox:     true,
	})
	if err != nil {
		t.Fatalf("StartQRConnect(create) 失败: %v", err)
	}
	pollRes, err := svc.PollQRConnect(ctx, "admin", sess.SessionID)
	if err != nil || pollRes.Status != entity.QRStatusSucceeded {
		t.Fatalf("PollQRConnect 失败: %+v err=%v", pollRes, err)
	}
	if pollRes.Config == nil || pollRes.Config.QQBot == nil || pollRes.Config.QQBot.AppID != "10203040" || !pollRes.Config.QQBot.ClientSecretSet {
		t.Fatalf("扫码创建后的脱敏配置异常: %+v", pollRes.Config)
	}
	if strings.Contains(pollRes.Config.QQBot.ClientSecretMasked, "plain-secret") {
		t.Fatalf("掩码不得包含明文: %q", pollRes.Config.QQBot.ClientSecretMasked)
	}
	if !pollRes.RestartRequired {
		t.Fatal("运行中同名配置应标记 restart_required=true")
	}
	if _, err := svc.PollQRConnect(ctx, "admin", sess.SessionID); !errors.Is(err, entity.ErrNotFound) {
		t.Fatalf("完成后的会话应已销毁, 实际: %v", err)
	}
	if qqProv.cleanups.Load() != 1 {
		t.Fatalf("应调用 Cleanup 释放密钥, 实际: %d", qqProv.cleanups.Load())
	}

	// 2. 对 onebot 配置发起扫码应被明确拒绝。
	if _, err := svc.StartQRConnect(ctx, "admin", entity.QRConnectStartRequest{
		Mode:       "update",
		ConfigName: entity.PlatformOneBot,
	}); !isValidation(err) {
		t.Fatalf("onebot 暂不支持扫码应返回 ValidationError, 实际: %v", err)
	}

	// 3. 对已有 qqbot 配置发起 update 扫码；取消会话会清理资源；会话池上限拦截超过 16 个并发会话。
	updSess, err := svc.StartQRConnect(ctx, "admin", entity.QRConnectStartRequest{
		Mode:       "update",
		ConfigName: "qqbot-qr",
	})
	if err != nil {
		t.Fatalf("StartQRConnect(update) 失败: %v", err)
	}
	if err := svc.CancelQRConnect(ctx, updSess.SessionID); err != nil {
		t.Fatalf("CancelQRConnect 失败: %v", err)
	}
	if qqProv.cleanups.Load() != 2 {
		t.Fatalf("CancelQRConnect 应调用 Cleanup, 实际: %d", qqProv.cleanups.Load())
	}

	for i := 0; i < maxActiveQRSessions; i++ {
		if _, err := svc.StartQRConnect(ctx, "admin", entity.QRConnectStartRequest{
			Mode:       "update",
			ConfigName: "qqbot-qr",
		}); err != nil {
			t.Fatalf("第 %d 个并发会话应成功: %v", i+1, err)
		}
	}
	if _, err := svc.StartQRConnect(ctx, "admin", entity.QRConnectStartRequest{
		Mode:       "update",
		ConfigName: "qqbot-qr",
	}); !isValidation(err) {
		t.Fatalf("超出并发会话上限应返回 ValidationError, 实际: %v", err)
	}
}
