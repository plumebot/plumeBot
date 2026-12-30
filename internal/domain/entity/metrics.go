package entity

import "time"

// CPUSample 表示一次主机与当前进程的累计 CPU 时间采样快照。
type CPUSample struct {
	TotalTicks   uint64
	IdleTicks    uint64
	ProcessTicks uint64
	Valid        bool
}

// SystemMetrics 汇总主机、进程内存与外存存储监控快照。
type SystemMetrics struct {
	CollectedAt   time.Time
	Host          HostInfo
	CPU           CPUMetrics
	HostMemory    HostMemoryMetrics
	ProcessMemory ProcessMemoryMetrics
	Storage       StorageMetrics
}

// HostInfo 描述宿主机与当前进程的运行概览。
type HostInfo struct {
	Hostname             string
	OS                   string
	Arch                 string
	UptimeSeconds        uint64
	UptimeAvailable      bool
	ProcessUptimeSeconds uint64
}

// CPUMetrics 描述主机与当前进程的 CPU 使用率及系统负载。
type CPUMetrics struct {
	Available      bool
	Cores          int
	UsedPercent    float64
	ProcessPercent float64
	LoadAvailable  bool
	Load1          float64
	Load5          float64
	Load15         float64
}

// HostMemoryMetrics 描述主机（或容器 cgroup 配额）物理内存占用。
type HostMemoryMetrics struct {
	Available      bool
	TotalBytes     uint64
	UsedBytes      uint64
	AvailableBytes uint64
	UsedPercent    float64
}

// ProcessMemoryMetrics 描述 PlumeBot 进程的 RSS 与 Go 运行时内存结构。
type ProcessMemoryMetrics struct {
	RSSBytes            uint64
	RSSAvailable        bool
	HostPercent         float64
	GoHeapAllocBytes    uint64
	GoHeapInuseBytes    uint64
	GoHeapIdleBytes     uint64
	GoHeapReleasedBytes uint64
	GoStackInuseBytes   uint64
	GoSysBytes          uint64
	Goroutines          int
	NumGC               uint32
}

// StorageMetrics 描述宿主机磁盘分区容量与 PlumeBot 本地目录占用。
type StorageMetrics struct {
	Disks         []DiskPartitionMetrics
	DefaultDisk   string
	AppTotalBytes uint64
	AppCachedAt   time.Time
	AppItems      []AppStorageItem
}

// DiskPartitionMetrics 描述单个磁盘分区或挂载点容量。
type DiskPartitionMetrics struct {
	ID          string
	MountPoint  string
	FileSystem  string
	TotalBytes  uint64
	UsedBytes   uint64
	FreeBytes   uint64
	UsedPercent float64
}

// AppStorageItem 描述 PlumeBot 单个本地存储分类的占用字节数。
type AppStorageItem struct {
	Key   string
	Label string
	Path  string
	Bytes uint64
}
