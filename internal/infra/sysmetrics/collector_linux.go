//go:build linux

package sysmetrics

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/sys/unix"

	"plumebot/internal/domain/entity"
)

func (c *Collector) CollectHostInfo(_ context.Context) entity.HostInfo {
	info := baseHostInfo()
	if raw, err := os.ReadFile("/proc/uptime"); err == nil {
		if sec, ok := parseProcUptime(string(raw)); ok {
			info.UptimeSeconds = sec
			info.UptimeAvailable = true
		}
	}
	return info
}

func (c *Collector) SampleCPU(_ context.Context) entity.CPUSample {
	rawStat, err := os.ReadFile("/proc/stat")
	if err != nil {
		return entity.CPUSample{}
	}
	total, idle, ok := parseProcStatCPU(string(rawStat))
	if !ok {
		return entity.CPUSample{}
	}
	var procTicks uint64
	if rawSelf, err := os.ReadFile("/proc/self/stat"); err == nil {
		if pt, ok := parseProcSelfStatTicks(string(rawSelf)); ok {
			procTicks = pt
		}
	}
	return entity.CPUSample{
		TotalTicks:   total,
		IdleTicks:    idle,
		ProcessTicks: procTicks,
		Valid:        true,
	}
}

func (c *Collector) CollectLoadAvg(_ context.Context) (float64, float64, float64, bool) {
	raw, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0, 0, 0, false
	}
	return parseProcLoadAvg(string(raw))
}

func (c *Collector) CollectHostMemory(_ context.Context) entity.HostMemoryMetrics {
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return entity.HostMemoryMetrics{}
	}
	total, avail, ok := parseProcMeminfo(string(raw))
	if !ok || total == 0 {
		return entity.HostMemoryMetrics{}
	}
	used := total - avail

	// 若运行在带内存配额的 cgroup v2 容器中，优先反映容器可用视角。
	if maxRaw, err1 := os.ReadFile("/sys/fs/cgroup/memory.max"); err1 == nil {
		if curRaw, err2 := os.ReadFile("/sys/fs/cgroup/memory.current"); err2 == nil {
			if cTotal, cUsed, cAvail, cok := parseCgroupMemoryLimit(string(maxRaw), string(curRaw), total); cok {
				total, used, avail = cTotal, cUsed, cAvail
			}
		}
	}

	return entity.HostMemoryMetrics{
		Available:      true,
		TotalBytes:     total,
		UsedBytes:      used,
		AvailableBytes: avail,
		UsedPercent:    float64(used) / float64(total) * 100,
	}
}

func (c *Collector) CollectProcessRSS(_ context.Context) (uint64, bool) {
	raw, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0, false
	}
	return parseProcStatusVmRSS(string(raw))
}

func (c *Collector) CollectDisks(_ context.Context) ([]entity.DiskPartitionMetrics, string) {
	seen := make(map[string]bool)
	var disks []entity.DiskPartitionMetrics

	statMount := func(id, mp, fsType string) bool {
		var st unix.Statfs_t
		if err := unix.Statfs(mp, &st); err != nil || st.Blocks == 0 || st.Bsize <= 0 {
			return false
		}
		bsize := uint64(st.Bsize)
		total := st.Blocks * bsize
		free := st.Bavail * bsize
		if total == 0 {
			return false
		}
		if free > total {
			free = total
		}
		used := total - free
		disks = append(disks, entity.DiskPartitionMetrics{
			ID:          id,
			MountPoint:  mp,
			FileSystem:  fsType,
			TotalBytes:  total,
			UsedBytes:   used,
			FreeBytes:   free,
			UsedPercent: float64(used) / float64(total) * 100,
		})
		seen[id] = true
		return true
	}

	if raw, err := os.ReadFile("/proc/mounts"); err == nil {
		for _, m := range parseProcMounts(string(raw)) {
			if seen[m.MountPoint] {
				continue
			}
			statMount(m.MountPoint, m.MountPoint, m.FileSystem)
		}
	}

	targetDir := c.dataDir
	if targetDir == "" {
		targetDir = "."
	}
	absDir, err := filepath.Abs(targetDir)
	if err != nil {
		absDir = targetDir
	}

	defaultDisk := findLongestMountMatch(disks, absDir)
	if defaultDisk == "" {
		if statMount(absDir, absDir, "") {
			defaultDisk = absDir
		}
	}

	sort.Slice(disks, func(i, j int) bool {
		if disks[i].MountPoint == "/" {
			return true
		}
		if disks[j].MountPoint == "/" {
			return false
		}
		return disks[i].MountPoint < disks[j].MountPoint
	})
	if defaultDisk == "" && len(disks) > 0 {
		defaultDisk = disks[0].ID
	}
	return disks, defaultDisk
}

func findLongestMountMatch(disks []entity.DiskPartitionMetrics, absDir string) string {
	bestID := ""
	bestLen := -1
	cleanTarget := filepath.Clean(absDir)
	for _, d := range disks {
		mp := filepath.Clean(d.MountPoint)
		if mp == "/" || cleanTarget == mp || strings.HasPrefix(cleanTarget, mp+"/") {
			if len(mp) > bestLen {
				bestLen = len(mp)
				bestID = d.ID
			}
		}
	}
	return bestID
}
