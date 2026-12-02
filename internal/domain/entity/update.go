package entity

import "time"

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

const (
	ReleaseSourceGitHubAPI = "github_api"
	ReleaseSourceMirror    = "mirror"
)

type VersionInfo struct {
	Version       string
	Commit        string
	BuildTime     string
	OS            string
	Arch          string
	UpdateEnabled bool
	CanUpdate     bool
	UseProxy      bool
	DisableReason string
}

type ReleaseAsset struct {
	Name        string
	OS          string
	Arch        string
	Size        int64
	SHA256      string
	DownloadURL string
}

type ReleaseInfo struct {
	Tag         string
	Name        string
	Body        string
	Prerelease  bool
	Draft       bool
	PublishedAt time.Time
	Assets      []ReleaseAsset
}

type ReleaseSummary struct {
	Tag         string
	Name        string
	PublishedAt time.Time
	Prerelease  bool
	Body        string
	AssetName   string
	AssetSize   int64
}

type ReleaseCheckResult struct {
	CurrentVersion string
	LatestVersion  string
	HasUpdate      bool
	UseProxy       bool
	CheckedAt      time.Time
	Source         string
	Items          []ReleaseSummary
}

type UpdateStatus struct {
	Stage           UpdateStage
	TargetTag       string
	UseProxy        bool
	DownloadedBytes int64
	TotalBytes      int64
	ProgressPercent int
	Message         string
	Error           string
	StartedAt       time.Time
	UpdatedAt       time.Time
}

// StagedUpdate 表示解压校验后在目标同分区暂存的待替换产物路径。
type StagedUpdate struct {
	BinaryPath string
	WebDirPath string
}
