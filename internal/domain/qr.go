package domain

import (
	"context"

	"plumebot/internal/domain/entity"
)

// QRConnectProvider 抽象各 IM 平台的二维码扫码授权或登录能力。
type QRConnectProvider interface {
	Platform() string
	Start(ctx context.Context, target entity.QRConnectTarget) (entity.QRStartResult, error)
	Poll(ctx context.Context, handle any) (entity.QRPollResult, error)
	Cleanup(handle any)
}
