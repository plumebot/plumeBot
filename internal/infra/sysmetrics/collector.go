// Package sysmetrics 提供零新增第三方依赖的跨平台系统资源与目录占用采集器。
package sysmetrics

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"plumebot/internal/domain/entity"
)

// Collector 实现 domain.MetricsCollector 接口。
type Collector struct {
	dataDir    string
	logDir     string
	pluginsDir string
}

// NewCollector 构造系统资源采集器。
func NewCollector(dataDir, logDir, pluginsDir string) *Collector {
	return &Collector{
		dataDir:    strings.TrimSpace(dataDir),
		logDir:     strings.TrimSpace(logDir),
		pluginsDir: strings.TrimSpace(pluginsDir),
	}
}

func baseHostInfo() entity.HostInfo {
	host, err := os.Hostname()
	if err != nil {
		host = ""
	}
	return entity.HostInfo{
		Hostname: host,
		OS:       runtime.GOOS,
		Arch:     runtime.GOARCH,
	}
}

// CollectAppStorage 统计 PlumeBot 本地数据库、图片缓存、日志与插件目录占用。
func (c *Collector) CollectAppStorage(ctx context.Context) ([]entity.AppStorageItem, uint64) {
	dbBytes := sumDatabaseFiles(ctx, c.dataDir)
	imgCacheDir := ""
	if c.dataDir != "" {
		imgCacheDir = filepath.Join(c.dataDir, "image_cache")
	}
	imgBytes := sumDirBytes(ctx, imgCacheDir)
	logBytes := sumDirBytes(ctx, c.logDir)
	pluginBytes := sumDirBytes(ctx, c.pluginsDir)

	items := []entity.AppStorageItem{
		{Key: "database", Label: "SQLite 数据库", Path: c.dataDir, Bytes: dbBytes},
		{Key: "image_cache", Label: "图片缓存", Path: imgCacheDir, Bytes: imgBytes},
		{Key: "logs", Label: "运行日志", Path: c.logDir, Bytes: logBytes},
		{Key: "plugins", Label: "插件目录", Path: c.pluginsDir, Bytes: pluginBytes},
	}
	var total uint64
	for _, it := range items {
		total += it.Bytes
	}
	return items, total
}

func sumDatabaseFiles(ctx context.Context, dir string) uint64 {
	if dir == "" || (ctx != nil && ctx.Err() != nil) {
		return 0
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var total uint64
	for _, e := range entries {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		if e.IsDir() {
			continue
		}
		name := strings.ToLower(e.Name())
		if !strings.HasSuffix(name, ".db") &&
			!strings.HasSuffix(name, ".db-wal") &&
			!strings.HasSuffix(name, ".db-shm") &&
			!strings.HasSuffix(name, ".db-journal") {
			continue
		}
		info, err := e.Info()
		if err != nil || info.Size() <= 0 {
			continue
		}
		total += uint64(info.Size())
	}
	return total
}

func sumDirBytes(ctx context.Context, dir string) uint64 {
	if dir == "" || (ctx != nil && ctx.Err() != nil) {
		return 0
	}
	var total uint64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || d == nil || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() <= 0 {
			return nil
		}
		total += uint64(info.Size())
		return nil
	})
	return total
}
