package response

type SystemVersion struct {
	Version       string `json:"version"`
	Commit        string `json:"commit"`
	BuildTime     string `json:"build_time"`
	OS            string `json:"os"`
	Arch          string `json:"arch"`
	UpdateEnabled bool   `json:"update_enabled"`
	CanUpdate     bool   `json:"can_update"`
	UseProxy      bool   `json:"use_proxy"`
	DisableReason string `json:"disable_reason,omitempty"`
}

type ReleaseItem struct {
	Tag         string `json:"tag"`
	Name        string `json:"name"`
	PublishedAt string `json:"published_at"`
	Prerelease  bool   `json:"prerelease"`
	Body        string `json:"body"`
	AssetName   string `json:"asset_name"`
	AssetSize   int64  `json:"asset_size"`
}

type ReleaseList struct {
	CurrentVersion string        `json:"current_version"`
	LatestVersion  string        `json:"latest_version"`
	HasUpdate      bool          `json:"has_update"`
	UseProxy       bool          `json:"use_proxy"`
	CheckedAt      string        `json:"checked_at"`
	Source         string        `json:"source"`
	Items          []ReleaseItem `json:"items"`
}

type UpdateStatus struct {
	Stage           string `json:"stage"`
	TargetTag       string `json:"target_tag"`
	UseProxy        bool   `json:"use_proxy"`
	DownloadedBytes int64  `json:"downloaded_bytes"`
	TotalBytes      int64  `json:"total_bytes"`
	ProgressPercent int    `json:"progress_percent"`
	Message         string `json:"message"`
	Error           string `json:"error,omitempty"`
	StartedAt       string `json:"started_at,omitempty"`
	UpdatedAt       string `json:"updated_at,omitempty"`
}

type SystemRestart struct {
	Restarting bool   `json:"restarting"`
	Message    string `json:"message"`
}
