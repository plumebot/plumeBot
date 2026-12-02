package domain

import (
	"context"

	"plumebot/internal/domain/entity"
)

// DownloadProgressFunc 回调已下载字节数与总字节数，未知总大小时 total 为 0 或 -1。
type DownloadProgressFunc func(downloaded, total int64)

// UpdateProvider 定义与远端发布源及本地文件系统交互的底层更新能力。
type UpdateProvider interface {
	FetchReleases(ctx context.Context) ([]entity.ReleaseInfo, string, error)
	FetchReleaseByTag(ctx context.Context, tag string) (*entity.ReleaseInfo, string, error)
	CheckWritable() error
	DownloadArchive(ctx context.Context, tag string, asset entity.ReleaseAsset, onProgress DownloadProgressFunc) (archivePath, expectedSHA256 string, err error)
	VerifyAndExtract(archivePath, archiveName, expectedSHA256 string) (entity.StagedUpdate, error)
	Precheck(ctx context.Context, staged entity.StagedUpdate) error
	Apply(staged entity.StagedUpdate, fromVersion, toVersion string) error
}

// UpdateService 定义在线更新与重启编排接口。
type UpdateService interface {
	VersionInfo() entity.VersionInfo
	CheckReleases(ctx context.Context, refresh bool) (*entity.ReleaseCheckResult, error)
	StartUpdate(ctx context.Context, by, targetTag string) (entity.UpdateStatus, error)
	Status() entity.UpdateStatus
	RequestRestart(ctx context.Context, by string) error
}

type updateProxyCtxKey struct{}

// WithUpdateProxy 将本次更新检查或下载的代理开关注入上下文。
func WithUpdateProxy(ctx context.Context, useProxy bool) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, updateProxyCtxKey{}, useProxy)
}

// UpdateProxyFrom 从上下文读取更新代理开关；未注入时返回 (false, false)。
func UpdateProxyFrom(ctx context.Context) (bool, bool) {
	if ctx == nil {
		return false, false
	}
	v, ok := ctx.Value(updateProxyCtxKey{}).(bool)
	return v, ok
}
