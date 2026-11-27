package entity

import "time"

// UpdateStage 表示自更新任务所处的阶段。
type UpdateStage string

const (
	UpdateStageIdle        UpdateStage = "idle"
	UpdateStageFetching    UpdateStage = "fetching"
	UpdateStageDownloading UpdateStage = "downloading"
	UpdateStageVerifying   UpdateStage = "verifying"
	UpdateStagePrechecking UpdateStage = "prechecking"
	UpdateStageApplying    UpdateStage = "applying"
	UpdateStageRestarting  UpdateStage = "restarting"
	UpdateStageFailed      UpdateStage = "failed"
)

// 版本元数据来源标识。
const (
	ReleaseSourceGitHubAPI = "github_api"
	ReleaseSourceMirror    = "mirror"
)

// VersionInfo 描述当前运行实例的版本与在线更新可用性（纯结构，无 json tag）。
type VersionInfo struct {
	Version       string
	Commit        string
	BuildTime     string
	OS            string
	Arch          string
	UpdateEnabled bool
	CanUpdate     bool
	DisableReason string
}

// ReleaseAsset 描述单个平台对应的发布压缩包资产。
type ReleaseAsset struct {
	Name        string
	OS          string
	Arch        string
	Size        int64
	SHA256      string
	DownloadURL string
}

// ReleaseInfo 描述远端单个发布版本的完整元数据。
type ReleaseInfo struct {
	Tag         string
	Name        string
	Body        string
	Prerelease  bool
	Draft       bool
	PublishedAt time.Time
	Assets      []ReleaseAsset
}

// ReleaseSummary 是过滤后可供前端展示与选择升级的单个版本摘要。
type ReleaseSummary struct {
	Tag         string
	Name        string
	PublishedAt time.Time
	Prerelease  bool
	Body        string
	AssetName   string
	AssetSize   int64
}

// ReleaseCheckResult 是检查远端可升级版本的汇总结果。
type ReleaseCheckResult struct {
	CurrentVersion string
	LatestVersion  string
	HasUpdate      bool
	CheckedAt      time.Time
	Source         string
	Items          []ReleaseSummary
}

// UpdateStatus 表示异步自更新任务的实时进度与状态快照。
type UpdateStatus struct {
	Stage           UpdateStage
	TargetTag       string
	DownloadedBytes int64
	TotalBytes      int64
	ProgressPercent int
	Message         string
	Error           string
	StartedAt       time.Time
	UpdatedAt       time.Time
}

// StagedUpdate 描述更新包校验解压后在目标同分区暂存的待替换产物路径。
type StagedUpdate struct {
	BinaryPath string
	WebDirPath string
}
