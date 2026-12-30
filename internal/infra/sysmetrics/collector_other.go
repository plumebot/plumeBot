//go:build !windows && !linux

package sysmetrics

import (
	"context"

	"plumebot/internal/domain/entity"
)

func (c *Collector) CollectHostInfo(_ context.Context) entity.HostInfo {
	return baseHostInfo()
}

func (c *Collector) SampleCPU(_ context.Context) entity.CPUSample {
	return entity.CPUSample{}
}

func (c *Collector) CollectLoadAvg(_ context.Context) (float64, float64, float64, bool) {
	return 0, 0, 0, false
}

func (c *Collector) CollectHostMemory(_ context.Context) entity.HostMemoryMetrics {
	return entity.HostMemoryMetrics{}
}

func (c *Collector) CollectProcessRSS(_ context.Context) (uint64, bool) {
	return 0, false
}

func (c *Collector) CollectDisks(_ context.Context) ([]entity.DiskPartitionMetrics, string) {
	return nil, ""
}
