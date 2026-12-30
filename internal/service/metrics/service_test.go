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
	storageHook  func()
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
	hook := f.storageHook
	f.storageCalls++
	b := f.storageBytes
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	return []entity.AppStorageItem{{Key: "database", Label: "SQLite 数据库", Bytes: b}}, b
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
	svc.sampleCPUOnce(context.Background(), 0)

	// 未满最小窗口（200ms）时 Snapshot 不应请求内补采，避免产生尖刺。
	now = now.Add(50 * time.Millisecond)
	snapEarly, err := svc.Snapshot(context.Background(), false)
	if err != nil {
		t.Fatalf("early Snapshot err: %v", err)
	}
	if snapEarly.CPU.Available {
		t.Fatal("expected CPU unavailable before min on-demand window")
	}

	// 推进超过最小窗口后补采形成差分。
	now = now.Add(200 * time.Millisecond)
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
	svc := New(col,
		WithStorageTTL(30*time.Second),
		WithStorageMinRefreshInterval(2*time.Second),
		WithNow(func() time.Time { return now }),
	)

	ctx := context.Background()
	snap1, _ := svc.Snapshot(ctx, false)
	if snap1.Storage.AppTotalBytes != 1024 || col.storageCalls != 1 {
		t.Fatalf("first snapshot mismatch: total=%d calls=%d", snap1.Storage.AppTotalBytes, col.storageCalls)
	}

	// 冷却期内强制刷新被节流，仍复用缓存。
	now = now.Add(1 * time.Second)
	col.storageBytes = 2048
	snapThrottled, _ := svc.Snapshot(ctx, true)
	if snapThrottled.Storage.AppTotalBytes != 1024 || col.storageCalls != 1 {
		t.Fatalf("expected refresh throttled: total=%d calls=%d", snapThrottled.Storage.AppTotalBytes, col.storageCalls)
	}

	// TTL 内普通请求复用缓存。
	now = now.Add(2 * time.Second)
	snap2, _ := svc.Snapshot(ctx, false)
	if snap2.Storage.AppTotalBytes != 1024 || col.storageCalls != 1 {
		t.Fatalf("expected cache hit: total=%d calls=%d", snap2.Storage.AppTotalBytes, col.storageCalls)
	}

	// 超过冷却期后强制刷新穿透缓存。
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

func TestAppStorageConcurrentSingleflight(t *testing.T) {
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var once sync.Once
	col := &fakeCollector{
		storageBytes: 512,
		storageHook: func() {
			once.Do(func() { started <- struct{}{} })
			<-release
		},
	}
	svc := New(col, WithStorageTTL(30*time.Second), WithStorageMinRefreshInterval(0))
	ctx := context.Background()

	var wg sync.WaitGroup
	results := make([]uint64, 4)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			snap, _ := svc.Snapshot(ctx, true)
			results[idx] = snap.Storage.AppTotalBytes
		}(i)
	}

	<-started
	// 扫盘进行中发起一次普通请求，应合并等待而不触发第二次扫盘。
	wg.Add(1)
	go func() {
		defer wg.Done()
		snap, _ := svc.Snapshot(ctx, false)
		results[3] = snap.Storage.AppTotalBytes
	}()

	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()

	col.mu.Lock()
	calls := col.storageCalls
	col.mu.Unlock()
	if calls != 1 {
		t.Fatalf("expected singleflight 1 scan call, got %d", calls)
	}
	for i, got := range results {
		if got != 512 {
			t.Fatalf("result[%d]=%d, want 512", i, got)
		}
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
