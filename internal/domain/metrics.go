package domain

import (
	"context"

	"plumebot/internal/domain/entity"
)

// MetricsCollector 定义底层跨平台系统资源与目录占用采集能力。
type MetricsCollector interface {
	CollectHostInfo(ctx context.Context) entity.HostInfo
	SampleCPU(ctx context.Context) entity.CPUSample
	CollectLoadAvg(ctx context.Context) (load1, load5, load15 float64, ok bool)
	CollectHostMemory(ctx context.Context) entity.HostMemoryMetrics
	CollectProcessRSS(ctx context.Context) (uint64, bool)
	CollectDisks(ctx context.Context) ([]entity.DiskPartitionMetrics, string)
	CollectAppStorage(ctx context.Context) ([]entity.AppStorageItem, uint64)
}

// MetricsService 提供主机与进程资源监控快照读取能力。
type MetricsService interface {
	Snapshot(ctx context.Context, refreshStorage bool) (entity.SystemMetrics, error)
}
