package metricssvc

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"

	"plumebot/internal/domain/entity"
)

type fakeCollector struct {
	mu           sync.Mutex
	cpuSamples   []entity.CPUSample
	cpuIdx       int
	storageCalls int
	storageBytes uint64
	hostMem      entity.HostMemoryMetrics
	rss          uint64
	rssOK        bool
	loadOK       bool
	load1        float64
	disks        []entity.DiskPartitionMetrics
	defaultDisk  string
}

func (f *fakeCollector) CollectHostInfo(_ context.Context) entity.HostInfo {
	return entity.HostInfo{Hostname: "node-1", OS: "linux", Arch: "amd64", UptimeSeconds: 120, UptimeAvailable: true}
}

func (f *fakeCollector) SampleCPU(_ context.Context) entity.CPUSample {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.cpuSamples) == 0 {
		return entity.CPUSample{}
	}
	idx := f.cpuIdx
	if idx >= len(f.cpuSamples) {
		idx = len(f.cpuSamples) - 1
	}
	s := f.cpuSamples[idx]
	f.cpuIdx++
	return s
}

func (f *fakeCollector) CollectLoadAvg(_ context.Context) (float64, float64, float64, bool) {
	return f.load1, f.load1 * 0.8, f.load1 * 0.5, f.loadOK
}

func (f *fakeCollector) CollectHostMemory(_ context.Context) entity.HostMemoryMetrics {
	return f.hostMem
}

func (f *fakeCollector) CollectProcessRSS(_ context.Context) (uint64, bool) {
	return f.rss, f.rssOK
}

func (f *fakeCollector) CollectDisks(_ context.Context) ([]entity.DiskPartitionMetrics, string) {
	return f.disks, f.defaultDisk
}

func (f *fakeCollector) CollectAppStorage(_ context.Context) ([]entity.AppStorageItem, uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.storageCalls++
	return []entity.AppStorageItem{{Key: "database", Label: "SQLite 数据库", Bytes: f.storageBytes}}, f.storageBytes
}

func TestCPUDiffAndClamping(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	col := &fakeCollector{
		cpuSamples: []entity.CPUSample{
			{TotalTicks: 1000, IdleTicks: 800, ProcessTicks: 100, Valid: true},
			// totalDelta=200, idleDelta=100 => used=50%; procDelta=120 => raw 60% 应钳制到 <=50%。
			{TotalTicks: 1200, IdleTicks: 900, ProcessTicks: 220, Valid: true},
		},
		hostMem: entity.HostMemoryMetrics{Available: true, TotalBytes: 1000, UsedBytes: 500, AvailableBytes: 500, UsedPercent: 50},
		rss:     250,
		rssOK:   true,
		loadOK:  true,
		load1:   1.5,
		disks: []entity.DiskPartitionMetrics{
			{ID: "/", MountPoint: "/", FileSystem: "ext4", TotalBytes: 1000, UsedBytes: 400, FreeBytes: 600, UsedPercent: 40},
		},
		defaultDisk: "/",
	}

	svc := New(col, WithNow(func() time.Time { return now }))
	// 首次采样只建立基准。
	svc.sampleCPUOnce(context.Background())
	// Snapshot 发现未就绪会补采一次形成差分。
	snap, err := svc.Snapshot(context.Background(), false)
	if err != nil {
		t.Fatalf("Snapshot err: %v", err)
	}
	if !snap.CPU.Available {
		t.Fatal("expected CPU available after second sample")
	}
	if math.Abs(snap.CPU.UsedPercent-50) > 0.01 {
		t.Fatalf("used=%v, want 50", snap.CPU.UsedPercent)
	}
	if math.Abs(snap.CPU.ProcessPercent-50) > 0.01 {
		t.Fatalf("proc=%v, want clamped 50", snap.CPU.ProcessPercent)
	}
	if math.Abs(snap.ProcessMemory.HostPercent-25) > 0.01 {
		t.Fatalf("hostPercent=%v, want 25", snap.ProcessMemory.HostPercent)
	}
	if !snap.CPU.LoadAvailable || snap.CPU.Load1 != 1.5 {
		t.Fatalf("unexpected load: %+v", snap.CPU)
	}
}

func TestAppStorageCacheAndRefresh(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	col := &fakeCollector{storageBytes: 1024}
	svc := New(col, WithStorageTTL(30*time.Second), WithNow(func() time.Time { return now }))

	ctx := context.Background()
	snap1, _ := svc.Snapshot(ctx, false)
	if snap1.Storage.AppTotalBytes != 1024 || col.storageCalls != 1 {
		t.Fatalf("first snapshot mismatch: total=%d calls=%d", snap1.Storage.AppTotalBytes, col.storageCalls)
	}

	// TTL 内复用缓存。
	now = now.Add(10 * time.Second)
	col.storageBytes = 2048
	snap2, _ := svc.Snapshot(ctx, false)
	if snap2.Storage.AppTotalBytes != 1024 || col.storageCalls != 1 {
		t.Fatalf("expected cache hit: total=%d calls=%d", snap2.Storage.AppTotalBytes, col.storageCalls)
	}

	// 强制刷新穿透缓存。
	snap3, _ := svc.Snapshot(ctx, true)
	if snap3.Storage.AppTotalBytes != 2048 || col.storageCalls != 2 {
		t.Fatalf("expected forced refresh: total=%d calls=%d", snap3.Storage.AppTotalBytes, col.storageCalls)
	}

	// TTL 过期后自动重新扫描。
	now = now.Add(31 * time.Second)
	col.storageBytes = 4096
	snap4, _ := svc.Snapshot(ctx, false)
	if snap4.Storage.AppTotalBytes != 4096 || col.storageCalls != 3 {
		t.Fatalf("expected expired reload: total=%d calls=%d", snap4.Storage.AppTotalBytes, col.storageCalls)
	}
}

func TestStartCloseIdempotent(t *testing.T) {
	col := &fakeCollector{
		cpuSamples: []entity.CPUSample{
			{TotalTicks: 100, IdleTicks: 50, ProcessTicks: 10, Valid: true},
			{TotalTicks: 200, IdleTicks: 100, ProcessTicks: 20, Valid: true},
		},
	}
	svc := New(col, WithSampleInterval(15*time.Millisecond))
	svc.Start()
	svc.Start() // 幂等
	time.Sleep(40 * time.Millisecond)
	svc.Close()
	svc.Close() // 幂等
}
