package response

// SystemVersion 当前系统版本与更新能力响应（GET /api/v1/system/version）。
type SystemVersion struct {
	Version       string `json:"version"`
	Commit        string `json:"commit"`
	BuildTime     string `json:"build_time"`
	OS            string `json:"os"`
	Arch          string `json:"arch"`
	UpdateEnabled bool   `json:"update_enabled"`
	CanUpdate     bool   `json:"can_update"`
	DisableReason string `json:"disable_reason,omitempty"`
}

// ReleaseItem 单个可升级版本摘要。
type ReleaseItem struct {
	Tag         string `json:"tag"`
	Name        string `json:"name"`
	PublishedAt string `json:"published_at"`
	Prerelease  bool   `json:"prerelease"`
	Body        string `json:"body"`
	AssetName   string `json:"asset_name"`
	AssetSize   int64  `json:"asset_size"`
}

// ReleaseList 检查更新的版本列表响应（GET /api/v1/system/releases）。
type ReleaseList struct {
	CurrentVersion string        `json:"current_version"`
	LatestVersion  string        `json:"latest_version"`
	HasUpdate      bool          `json:"has_update"`
	CheckedAt      string        `json:"checked_at"`
	Source         string        `json:"source"`
	Items          []ReleaseItem `json:"items"`
}

// UpdateStatus 异步更新任务状态快照（POST /api/v1/system/update 与 GET /api/v1/system/update/status）。
type UpdateStatus struct {
	Stage           string `json:"stage"`
	TargetTag       string `json:"target_tag"`
	DownloadedBytes int64  `json:"downloaded_bytes"`
	TotalBytes      int64  `json:"total_bytes"`
	ProgressPercent int    `json:"progress_percent"`
	Message         string `json:"message"`
	Error           string `json:"error,omitempty"`
	StartedAt       string `json:"started_at,omitempty"`
	UpdatedAt       string `json:"updated_at,omitempty"`
}

// SystemRestart 优雅重启触发响应（POST /api/v1/system/restart）。
type SystemRestart struct {
	Restarting bool   `json:"restarting"`
	Message    string `json:"message"`
}
