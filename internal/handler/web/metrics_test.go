package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"plumebot/internal/domain/entity"
	"plumebot/internal/handler/web/dto/response"
	"plumebot/internal/infra/logfile"
	"plumebot/internal/infra/sqlite"
	"plumebot/internal/service/admin"
	logsvc "plumebot/internal/service/log"
	"plumebot/internal/service/memory"
	"plumebot/pkg/jwt"
)

type fakeMetricsService struct {
	lastRefresh bool
	snapshot    entity.SystemMetrics
}

func (f *fakeMetricsService) Snapshot(_ context.Context, refreshStorage bool) (entity.SystemMetrics, error) {
	f.lastRefresh = refreshStorage
	return f.snapshot, nil
}

func TestSystemMetricsEndpoint(t *testing.T) {
	store, err := sqlite.Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	logDir := t.TempDir()
	writeTestLogs(t, logDir)
	mgr := jwt.NewManager("test-secret", time.Hour)
	memSvc := memory.NewMemoryService(memory.NewWindow(), store, nil, memory.BuilderConfig{})
	admSvc := admin.NewService(store, memSvc, mgr)

	ts := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	fake := &fakeMetricsService{
		snapshot: entity.SystemMetrics{
			CollectedAt: ts,
			Host: entity.HostInfo{
				Hostname:             "plume-host",
				OS:                   "linux",
				Arch:                 "amd64",
				UptimeSeconds:        3600,
				UptimeAvailable:      true,
				ProcessUptimeSeconds: 1800,
			},
			CPU: entity.CPUMetrics{
				Available:      true,
				Cores:          8,
				UsedPercent:    32.5,
				ProcessPercent: 4.2,
				LoadAvailable:  true,
				Load1:          0.6,
				Load5:          0.5,
				Load15:         0.4,
			},
			HostMemory: entity.HostMemoryMetrics{
				Available:      true,
				TotalBytes:     8192,
				UsedBytes:      4096,
				AvailableBytes: 4096,
				UsedPercent:    50,
			},
			ProcessMemory: entity.ProcessMemoryMetrics{
				RSSBytes:          1024,
				RSSAvailable:      true,
				HostPercent:       12.5,
				GoHeapAllocBytes:  256,
				GoHeapInuseBytes:  384,
				GoHeapIdleBytes:   128,
				GoStackInuseBytes: 64,
				GoSysBytes:        512,
				Goroutines:        42,
				NumGC:             9,
			},
			Storage: entity.StorageMetrics{
				DefaultDisk:   "/",
				AppTotalBytes: 200,
				AppCachedAt:   ts,
				Disks: []entity.DiskPartitionMetrics{
					{ID: "/", MountPoint: "/", FileSystem: "ext4", TotalBytes: 10000, UsedBytes: 4000, FreeBytes: 6000, UsedPercent: 40},
				},
				AppItems: []entity.AppStorageItem{
					{Key: "database", Label: "SQLite 数据库", Bytes: 200},
				},
			},
		},
	}

	r := NewRouter(admSvc, logsvc.New(logfile.New(logDir)), nil, mgr, writeTestWebDir(t), WithMetricsService(fake))
	tok := registerAndLogin(t, r)

	// 1. 未认证返回 401。
	wUnauth := httptest.NewRecorder()
	r.ServeHTTP(wUnauth, httptest.NewRequest(http.MethodGet, "/api/v1/system/metrics", nil))
	if wUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth status=%d, want 401", wUnauth.Code)
	}

	// 2. 非法 refresh_storage 返回 400。
	reqBad := httptest.NewRequest(http.MethodGet, "/api/v1/system/metrics?refresh_storage=oops", nil)
	reqBad.Header.Set("Authorization", "Bearer "+tok)
	wBad := httptest.NewRecorder()
	r.ServeHTTP(wBad, reqBad)
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("bad query status=%d, want 400", wBad.Code)
	}

	// 3. 正常请求且 refresh_storage=true 透传。
	reqOK := httptest.NewRequest(http.MethodGet, "/api/v1/system/metrics?refresh_storage=true", nil)
	reqOK.Header.Set("Authorization", "Bearer "+tok)
	wOK := httptest.NewRecorder()
	r.ServeHTTP(wOK, reqOK)
	if wOK.Code != http.StatusOK {
		t.Fatalf("ok status=%d body=%s", wOK.Code, wOK.Body.String())
	}
	if !fake.lastRefresh {
		t.Fatal("expected refresh_storage=true forwarded to service")
	}

	var env struct {
		Code int                    `json:"code"`
		Data response.SystemMetrics `json:"data"`
	}
	if err := json.Unmarshal(wOK.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if env.Code != response.CodeOK {
		t.Fatalf("env code=%d, want 0", env.Code)
	}
	if env.Data.Host.Hostname != "plume-host" || env.Data.CPU.Cores != 8 || env.Data.Storage.DefaultDisk != "/" {
		t.Fatalf("unexpected payload: %+v", env.Data)
	}

	// 4. 未注入服务时返回 503。
	rNil := NewRouter(admSvc, logsvc.New(logfile.New(logDir)), nil, mgr, writeTestWebDir(t))
	reqNil := httptest.NewRequest(http.MethodGet, "/api/v1/system/metrics", nil)
	reqNil.Header.Set("Authorization", "Bearer "+tok)
	wNil := httptest.NewRecorder()
	rNil.ServeHTTP(wNil, reqNil)
	if wNil.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil service status=%d, want 503", wNil.Code)
	}
}
