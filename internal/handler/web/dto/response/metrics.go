package response

type SystemMetrics struct {
	CollectedAt   string               `json:"collected_at"`
	Host          HostInfo             `json:"host"`
	CPU           CPUMetrics           `json:"cpu"`
	HostMemory    HostMemoryMetrics    `json:"host_memory"`
	ProcessMemory ProcessMemoryMetrics `json:"process_memory"`
	Storage       StorageMetrics       `json:"storage"`
}

type HostInfo struct {
	Hostname             string `json:"hostname"`
	OS                   string `json:"os"`
	Arch                 string `json:"arch"`
	UptimeSeconds        uint64 `json:"uptime_seconds"`
	UptimeAvailable      bool   `json:"uptime_available"`
	ProcessUptimeSeconds uint64 `json:"process_uptime_seconds"`
}

type CPUMetrics struct {
	Available      bool    `json:"available"`
	Cores          int     `json:"cores"`
	UsedPercent    float64 `json:"used_percent"`
	ProcessPercent float64 `json:"process_percent"`
	LoadAvailable  bool    `json:"load_available"`
	Load1          float64 `json:"load_1"`
	Load5          float64 `json:"load_5"`
	Load15         float64 `json:"load_15"`
}

type HostMemoryMetrics struct {
	Available      bool    `json:"available"`
	TotalBytes     uint64  `json:"total_bytes"`
	UsedBytes      uint64  `json:"used_bytes"`
	AvailableBytes uint64  `json:"available_bytes"`
	UsedPercent    float64 `json:"used_percent"`
}

type ProcessMemoryMetrics struct {
	RSSBytes            uint64  `json:"rss_bytes"`
	RSSAvailable        bool    `json:"rss_available"`
	HostPercent         float64 `json:"host_percent"`
	GoHeapAllocBytes    uint64  `json:"go_heap_alloc_bytes"`
	GoHeapInuseBytes    uint64  `json:"go_heap_inuse_bytes"`
	GoHeapIdleBytes     uint64  `json:"go_heap_idle_bytes"`
	GoHeapReleasedBytes uint64  `json:"go_heap_released_bytes"`
	GoStackInuseBytes   uint64  `json:"go_stack_inuse_bytes"`
	GoSysBytes          uint64  `json:"go_sys_bytes"`
	Goroutines          int     `json:"goroutines"`
	NumGC               uint32  `json:"num_gc"`
}

type StorageMetrics struct {
	Disks         []DiskPartitionMetrics `json:"disks"`
	DefaultDisk   string                 `json:"default_disk"`
	AppTotalBytes uint64                 `json:"app_total_bytes"`
	AppCachedAt   string                 `json:"app_cached_at,omitempty"`
	AppItems      []AppStorageItem       `json:"app_items"`
}

type DiskPartitionMetrics struct {
	ID          string  `json:"id"`
	MountPoint  string  `json:"mount_point"`
	FileSystem  string  `json:"file_system"`
	TotalBytes  uint64  `json:"total_bytes"`
	UsedBytes   uint64  `json:"used_bytes"`
	FreeBytes   uint64  `json:"free_bytes"`
	UsedPercent float64 `json:"used_percent"`
}

type AppStorageItem struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Path  string `json:"path"`
	Bytes uint64 `json:"bytes"`
}
