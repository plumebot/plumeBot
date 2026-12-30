package web

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/internal/handler/web/dto/response"
)

// MetricsHandler 处理主机、进程内存与外存存储指标查询（只读）。
type MetricsHandler struct {
	svc domain.MetricsService
}

func newMetricsHandler(svc domain.MetricsService) *MetricsHandler {
	return &MetricsHandler{svc: svc}
}

// RegisterRoutes 注册资源监控路由。
func (h *MetricsHandler) RegisterRoutes(g *gin.RouterGroup) {
	g.GET("/system/metrics", h.get)
}

func (h *MetricsHandler) get(c *gin.Context) {
	refreshStorage := false
	if raw := strings.TrimSpace(c.Query("refresh_storage")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			fail(c, http.StatusBadRequest, response.CodeBadRequest, "refresh_storage 参数非法（仅支持 true/false）")
			return
		}
		refreshStorage = parsed
	}
	if h.svc == nil {
		fail(c, http.StatusServiceUnavailable, response.CodeInternal, "资源监控服务未注入")
		return
	}
	snap, err := h.svc.Snapshot(c.Request.Context(), refreshStorage)
	if err != nil {
		handleError(c, err)
		return
	}
	ok(c, toSystemMetricsDTO(snap))
}

func toSystemMetricsDTO(m entity.SystemMetrics) response.SystemMetrics {
	disks := make([]response.DiskPartitionMetrics, 0, len(m.Storage.Disks))
	for _, d := range m.Storage.Disks {
		disks = append(disks, response.DiskPartitionMetrics{
			ID:          d.ID,
			MountPoint:  d.MountPoint,
			FileSystem:  d.FileSystem,
			TotalBytes:  d.TotalBytes,
			UsedBytes:   d.UsedBytes,
			FreeBytes:   d.FreeBytes,
			UsedPercent: d.UsedPercent,
		})
	}
	appItems := make([]response.AppStorageItem, 0, len(m.Storage.AppItems))
	for _, it := range m.Storage.AppItems {
		appItems = append(appItems, response.AppStorageItem{
			Key:   it.Key,
			Label: it.Label,
			Path:  it.Path,
			Bytes: it.Bytes,
		})
	}
	return response.SystemMetrics{
		CollectedAt: formatOptionalTime(m.CollectedAt),
		Host: response.HostInfo{
			Hostname:             m.Host.Hostname,
			OS:                   m.Host.OS,
			Arch:                 m.Host.Arch,
			UptimeSeconds:        m.Host.UptimeSeconds,
			UptimeAvailable:      m.Host.UptimeAvailable,
			ProcessUptimeSeconds: m.Host.ProcessUptimeSeconds,
		},
		CPU: response.CPUMetrics{
			Available:      m.CPU.Available,
			Cores:          m.CPU.Cores,
			UsedPercent:    m.CPU.UsedPercent,
			ProcessPercent: m.CPU.ProcessPercent,
			LoadAvailable:  m.CPU.LoadAvailable,
			Load1:          m.CPU.Load1,
			Load5:          m.CPU.Load5,
			Load15:         m.CPU.Load15,
		},
		HostMemory: response.HostMemoryMetrics{
			Available:      m.HostMemory.Available,
			TotalBytes:     m.HostMemory.TotalBytes,
			UsedBytes:      m.HostMemory.UsedBytes,
			AvailableBytes: m.HostMemory.AvailableBytes,
			UsedPercent:    m.HostMemory.UsedPercent,
		},
		ProcessMemory: response.ProcessMemoryMetrics{
			RSSBytes:            m.ProcessMemory.RSSBytes,
			RSSAvailable:        m.ProcessMemory.RSSAvailable,
			HostPercent:         m.ProcessMemory.HostPercent,
			GoHeapAllocBytes:    m.ProcessMemory.GoHeapAllocBytes,
			GoHeapInuseBytes:    m.ProcessMemory.GoHeapInuseBytes,
			GoHeapIdleBytes:     m.ProcessMemory.GoHeapIdleBytes,
			GoHeapReleasedBytes: m.ProcessMemory.GoHeapReleasedBytes,
			GoStackInuseBytes:   m.ProcessMemory.GoStackInuseBytes,
			GoSysBytes:          m.ProcessMemory.GoSysBytes,
			Goroutines:          m.ProcessMemory.Goroutines,
			NumGC:               m.ProcessMemory.NumGC,
		},
		Storage: response.StorageMetrics{
			Disks:         disks,
			DefaultDisk:   m.Storage.DefaultDisk,
			AppTotalBytes: m.Storage.AppTotalBytes,
			AppCachedAt:   formatOptionalTime(m.Storage.AppCachedAt),
			AppItems:      appItems,
		},
	}
}
