// Package metricssvc 提供主机 CPU 差分采样与外存目录占用缓存编排服务。
package metricssvc

import (
	"context"
	"runtime"
	"sync"
	"time"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
)

const (
	DefaultSampleInterval          = 2 * time.Second
	DefaultStorageTTL              = 30 * time.Second
	DefaultStorageMinRefreshInterval = 2 * time.Second
	DefaultMinOnDemandCPUWindow    = 200 * time.Millisecond
)

// Option 配置指标服务参数。
type Option func(*Service)

// WithSampleInterval 设置后台 CPU 差分采样周期。
func WithSampleInterval(d time.Duration) Option {
	return func(s *Service) {
		if d > 0 {
			s.sampleInterval = d
		}
	}
}

// WithStorageTTL 设置外存目录占用缓存有效期。
func WithStorageTTL(d time.Duration) Option {
	return func(s *Service) {
		if d > 0 {
			s.storageTTL = d
		}
	}
}

// WithStorageMinRefreshInterval 设置强制重扫外存的最小冷却间隔（传 0 关闭冷却）。
func WithStorageMinRefreshInterval(d time.Duration) Option {
	return func(s *Service) {
		if d >= 0 {
			s.storageMinRefresh = d
		}
	}
}

// WithNow 注入时钟函数（用于单测）。
func WithNow(fn func() time.Time) Option {
	return func(s *Service) {
		if fn != nil {
			s.now = fn
		}
	}
}

// Service 实现 domain.MetricsService 接口。
type Service struct {
	collector         domain.MetricsCollector
	sampleInterval    time.Duration
	storageTTL        time.Duration
	storageMinRefresh time.Duration
	now               func() time.Time
	startedAt         time.Time

	cpuMu       sync.Mutex
	prevCPU     entity.CPUSample
	prevCPUTime time.Time
	cpuReady    bool
	cpuUsedPct  float64
	cpuProcPct  float64

	storageMu         sync.Mutex
	storageCachedAt   time.Time
	storageItems      []entity.AppStorageItem
	storageTotal      uint64
	storageRefreshing bool
	storageDone       chan struct{}

	lifeMu  sync.Mutex
	running bool
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// New 创建指标采样与缓存服务。
func New(collector domain.MetricsCollector, opts ...Option) *Service {
	s := &Service{
		collector:         collector,
		sampleInterval:    DefaultSampleInterval,
		storageTTL:        DefaultStorageTTL,
		storageMinRefresh: DefaultStorageMinRefreshInterval,
		now:               time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.startedAt = s.now()
	return s
}

// Start 幂等启动后台 CPU 差分采样协程。
func (s *Service) Start() {
	if s == nil || s.collector == nil {
		return
	}
	s.lifeMu.Lock()
	defer s.lifeMu.Unlock()
	if s.running {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.running = true

	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		// 后台协程首行取一次基准样本（不持有 lifeMu），避免阻塞 Start。
		s.sampleCPUOnce(ctx, 0)
		ticker := time.NewTicker(s.sampleInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.sampleCPUOnce(ctx, 0)
			}
		}
	}()
}

// Close 幂等停止后台采样协程并等待其退出。
func (s *Service) Close() {
	if s == nil {
		return
	}
	s.lifeMu.Lock()
	if !s.running {
		s.lifeMu.Unlock()
		return
	}
	cancel := s.cancel
	s.running = false
	s.cancel = nil
	s.lifeMu.Unlock()

	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
}

// Snapshot 返回当前主机、进程内存与外存存储快照。
func (s *Service) Snapshot(ctx context.Context, refreshStorage bool) (entity.SystemMetrics, error) {
	now := s.now()
	out := entity.SystemMetrics{
		CollectedAt: now,
		Host: entity.HostInfo{
			OS:   runtime.GOOS,
			Arch: runtime.GOARCH,
		},
		CPU: entity.CPUMetrics{
			Cores: runtime.NumCPU(),
		},
	}
	if s.collector == nil {
		return out, nil
	}

	host := s.collector.CollectHostInfo(ctx)
	if host.OS == "" {
		host.OS = runtime.GOOS
	}
	if host.Arch == "" {
		host.Arch = runtime.GOARCH
	}
	if !now.Before(s.startedAt) {
		host.ProcessUptimeSeconds = uint64(now.Sub(s.startedAt).Seconds())
	}
	out.Host = host

	// 若后台尚未完成至少一次差分，仅在距上次采样已达最小窗口时补采一次，避免毫秒级尖刺。
	usedPct, procPct, ready := s.cpuState()
	if !ready {
		s.sampleCPUOnce(ctx, DefaultMinOnDemandCPUWindow)
		usedPct, procPct, ready = s.cpuState()
	}
	out.CPU.Available = ready
	out.CPU.UsedPercent = usedPct
	out.CPU.ProcessPercent = procPct
	if l1, l5, l15, ok := s.collector.CollectLoadAvg(ctx); ok {
		out.CPU.LoadAvailable = true
		out.CPU.Load1 = l1
		out.CPU.Load5 = l5
		out.CPU.Load15 = l15
	}

	hostMem := s.collector.CollectHostMemory(ctx)
	out.HostMemory = hostMem

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	rss, rssOK := s.collector.CollectProcessRSS(ctx)
	procMem := entity.ProcessMemoryMetrics{
		RSSBytes:            rss,
		RSSAvailable:        rssOK,
		GoHeapAllocBytes:    ms.HeapAlloc,
		GoHeapInuseBytes:    ms.HeapInuse,
		GoHeapIdleBytes:     ms.HeapIdle,
		GoHeapReleasedBytes: ms.HeapReleased,
		GoStackInuseBytes:   ms.StackInuse,
		GoSysBytes:          ms.Sys,
		Goroutines:          runtime.NumGoroutine(),
		NumGC:               ms.NumGC,
	}
	if hostMem.Available && hostMem.TotalBytes > 0 && rssOK {
		pct := float64(rss) / float64(hostMem.TotalBytes) * 100
		if pct > 100 {
			pct = 100
		}
		procMem.HostPercent = pct
	}
	out.ProcessMemory = procMem

	disks, defaultDisk := s.collector.CollectDisks(ctx)
	appItems, appTotal, cachedAt := s.appStorageSnapshot(ctx, refreshStorage, now)
	out.Storage = entity.StorageMetrics{
		Disks:         disks,
		DefaultDisk:   defaultDisk,
		AppTotalBytes: appTotal,
		AppCachedAt:   cachedAt,
		AppItems:      appItems,
	}
	return out, nil
}

func (s *Service) sampleCPUOnce(ctx context.Context, minGap time.Duration) {
	s.cpuMu.Lock()
	defer s.cpuMu.Unlock()

	now := s.now()
	if s.prevCPU.Valid && minGap > 0 && !s.prevCPUTime.IsZero() && now.Sub(s.prevCPUTime) < minGap {
		return
	}

	cur := s.collector.SampleCPU(ctx)
	if !cur.Valid {
		return
	}

	if !s.cpuReady && !s.prevCPU.Valid {
		s.prevCPU = cur
		s.prevCPUTime = now
		return
	}
	prev := s.prevCPU
	if cur.TotalTicks == prev.TotalTicks {
		// 尚未积累到有效 tick 增量，保留原基准继续等待。
		return
	}
	if cur.TotalTicks < prev.TotalTicks || cur.IdleTicks < prev.IdleTicks {
		// 仅刷新基准，避免异常回绕污染使用率。
		s.prevCPU = cur
		s.prevCPUTime = now
		return
	}
	totalDelta := cur.TotalTicks - prev.TotalTicks
	idleDelta := cur.IdleTicks - prev.IdleTicks
	if idleDelta > totalDelta {
		idleDelta = totalDelta
	}
	usedPct := clampPercent(float64(totalDelta-idleDelta) / float64(totalDelta) * 100)

	var procPct float64
	if cur.ProcessTicks >= prev.ProcessTicks {
		procDelta := cur.ProcessTicks - prev.ProcessTicks
		procPct = clampPercent(float64(procDelta) / float64(totalDelta) * 100)
		if procPct > usedPct {
			procPct = usedPct
		}
	}

	s.prevCPU = cur
	s.prevCPUTime = now
	s.cpuUsedPct = usedPct
	s.cpuProcPct = procPct
	s.cpuReady = true
}

func (s *Service) cpuState() (usedPct, procPct float64, ready bool) {
	s.cpuMu.Lock()
	defer s.cpuMu.Unlock()
	return s.cpuUsedPct, s.cpuProcPct, s.cpuReady
}

func (s *Service) appStorageSnapshot(ctx context.Context, refresh bool, now time.Time) ([]entity.AppStorageItem, uint64, time.Time) {
	s.storageMu.Lock()
	hasCache := !s.storageCachedAt.IsZero()
	expired := !hasCache || now.Sub(s.storageCachedAt) >= s.storageTTL
	allowForceRefresh := refresh && (!hasCache || s.storageMinRefresh <= 0 || now.Sub(s.storageCachedAt) >= s.storageMinRefresh)

	if !expired && !allowForceRefresh {
		items := cloneStorageItems(s.storageItems)
		total := s.storageTotal
		cachedAt := s.storageCachedAt
		s.storageMu.Unlock()
		return items, total, cachedAt
	}

	if s.storageRefreshing {
		if hasCache && !refresh {
			// 普通轮询直接返回旧缓存，避免被正在进行的扫盘阻塞。
			items := cloneStorageItems(s.storageItems)
			total := s.storageTotal
			cachedAt := s.storageCachedAt
			s.storageMu.Unlock()
			return items, total, cachedAt
		}
		done := s.storageDone
		s.storageMu.Unlock()
		if done != nil {
			select {
			case <-done:
			case <-ctx.Done():
			}
		}
		s.storageMu.Lock()
		items := cloneStorageItems(s.storageItems)
		total := s.storageTotal
		cachedAt := s.storageCachedAt
		s.storageMu.Unlock()
		return items, total, cachedAt
	}

	if ctx.Err() != nil {
		items := cloneStorageItems(s.storageItems)
		total := s.storageTotal
		cachedAt := s.storageCachedAt
		s.storageMu.Unlock()
		return items, total, cachedAt
	}

	s.storageRefreshing = true
	done := make(chan struct{})
	s.storageDone = done
	s.storageMu.Unlock()

	scanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	defer func() {
		s.storageMu.Lock()
		s.storageRefreshing = false
		if s.storageDone == done {
			s.storageDone = nil
		}
		close(done)
		s.storageMu.Unlock()
	}()

	scannedItems, scannedTotal := s.collector.CollectAppStorage(scanCtx)

	s.storageMu.Lock()
	if scanCtx.Err() == nil {
		s.storageItems = cloneStorageItems(scannedItems)
		s.storageTotal = scannedTotal
		s.storageCachedAt = now
	}
	items := cloneStorageItems(s.storageItems)
	total := s.storageTotal
	cachedAt := s.storageCachedAt
	s.storageMu.Unlock()
	return items, total, cachedAt
}

func cloneStorageItems(in []entity.AppStorageItem) []entity.AppStorageItem {
	if len(in) == 0 {
		return nil
	}
	out := make([]entity.AppStorageItem, len(in))
	copy(out, in)
	return out
}

func clampPercent(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}
