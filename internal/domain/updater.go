package domain

import (
	"context"

	"plumebot/internal/domain/entity"
)

// DownloadProgressFunc 在流式下载更新包时回调已下载字节数与总字节数（未知总大小时 total 为 0 或 -1）。
type DownloadProgressFunc func(downloaded, total int64)

// UpdateProvider 定义与远端发布源及本地文件系统交互的底层能力（由 infra/updater 实现）。
type UpdateProvider interface {
	// FetchReleases 拉取远端 Release 列表并返回数据来源（github_api 或 mirror）。
	FetchReleases(ctx context.Context) ([]entity.ReleaseInfo, string, error)
	// FetchReleaseByTag 按指定版本 tag 获取单版本元数据（供 API 限流/不可达或非 latest/预发布版升级兜底）。
	FetchReleaseByTag(ctx context.Context, tag string) (*entity.ReleaseInfo, string, error)
	// CheckWritable 检查当前可执行文件所在目录是否具备写权限。
	CheckWritable() error
	// DownloadArchive 下载指定版本资产压缩包并解析其期望 SHA256 哈希。
	DownloadArchive(ctx context.Context, tag string, asset entity.ReleaseAsset, onProgress DownloadProgressFunc) (archivePath, expectedSHA256 string, err error)
	// VerifyAndExtract 校验压缩包 SHA256，安全解压目标二进制与前端目录并返回同分区暂存路径。
	VerifyAndExtract(archivePath, archiveName, expectedSHA256 string) (entity.StagedUpdate, error)
	// Precheck 对新二进制执行子进程干跑预检（--version 与 --check-config）并校验前端入口文件。
	Precheck(ctx context.Context, staged entity.StagedUpdate) error
	// Apply 原子替换当前可执行文件与前端目录，并在数据目录写入更新标记待下次启动按需补全配置。
	Apply(staged entity.StagedUpdate, fromVersion, toVersion string) error
}

// UpdateService 定义在线更新业务编排接口（由 service/update 实现，供 handler/web 注入）。
type UpdateService interface {
	// VersionInfo 返回当前进程版本信息与是否允许在线更新。
	VersionInfo() entity.VersionInfo
	// CheckReleases 检查远端版本并返回严格高于当前版本的同平台可升级列表。
	CheckReleases(ctx context.Context, refresh bool) (*entity.ReleaseCheckResult, error)
	// StartUpdate 校验目标版本后发起异步下载、预检、替换与重启流程。
	StartUpdate(ctx context.Context, by, targetTag string) (entity.UpdateStatus, error)
	// Status 返回当前异步更新状态机的最新快照。
	Status() entity.UpdateStatus
	// RequestRestart 发起一键优雅重启（与在线更新任务互斥，更新进行中返回 entity.ErrUpdateInProgress）。
	RequestRestart(ctx context.Context, by string) error
}
