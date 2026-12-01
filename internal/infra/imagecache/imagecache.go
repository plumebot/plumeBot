// Package imagecache 提供按内容哈希落盘的本地图片缓存。
package imagecache

import (
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

const (
	DefaultMaxAge          = 7 * 24 * time.Hour
	DefaultMaxBytes  int64 = 256 << 20 // 256 MiB
	DefaultMaxFiles        = 4096
	DefaultPruneInterval   = 10 * time.Minute
	DefaultPruneWriteCount = 64
)

// Option 配置 Cache 的清理阈值与时钟函数。
type Option func(*Cache)

func WithMaxAge(d time.Duration) Option {
	return func(c *Cache) { c.maxAge = d }
}

func WithMaxBytes(n int64) Option {
	return func(c *Cache) { c.maxBytes = n }
}

func WithMaxFiles(n int) Option {
	return func(c *Cache) { c.maxFiles = n }
}

func WithPrunePolicy(interval time.Duration, writeCount int) Option {
	return func(c *Cache) {
		c.pruneInterval = interval
		c.pruneEveryWrites = writeCount
	}
}

func WithNow(nowFn func() time.Time) Option {
	return func(c *Cache) {
		if nowFn != nil {
			c.now = nowFn
		}
	}
}

// Cache 按内容 MD5 原子落盘图片，并按年龄与容量策略自动淘汰旧文件。
type Cache struct {
	dir              string
	mu               sync.Mutex
	maxAge           time.Duration
	maxBytes         int64
	maxFiles         int
	pruneInterval    time.Duration
	pruneEveryWrites int
	now              func() time.Time
	lastPruneAt      time.Time
	writesSincePrune int
}

// New 创建图片缓存，文件落在 <dir>/image_cache 下。
func New(dir string, opts ...Option) *Cache {
	c := &Cache{
		dir:              dir,
		maxAge:           DefaultMaxAge,
		maxBytes:         DefaultMaxBytes,
		maxFiles:         DefaultMaxFiles,
		pruneInterval:    DefaultPruneInterval,
		pruneEveryWrites: DefaultPruneWriteCount,
		now:              time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
	c.lastPruneAt = c.now()
	return c
}

// Save 按内容哈希原子写入图片字节并返回绝对路径。
func (c *Cache) Save(data []byte) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	cacheDir := filepath.Join(c.dir, "image_cache")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", fmt.Errorf("创建图片缓存目录失败: %w", err)
	}

	sum := md5.Sum(data)
	name := hex.EncodeToString(sum[:])
	path := filepath.Join(cacheDir, name)

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		info, statErr := os.Lstat(path)
		if statErr != nil {
			return "", fmt.Errorf("检查图片缓存 %s 失败: %w", path, statErr)
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("图片缓存路径 %s 非普通文件", path)
		}
		if info.Size() == int64(len(data)) {
			// 命中已有完整文件时刷新 mtime 维持 LRU。
			_ = os.Chtimes(path, now, now)
			return filepath.Abs(path)
		}
		// 大小不一致视为上次异常中断遗留，清理后重建。
		if rerr := os.Remove(path); rerr != nil {
			return "", fmt.Errorf("清理残损图片缓存 %s 失败: %w", path, rerr)
		}
		f, err = os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	}
	if err != nil {
		return "", fmt.Errorf("创建图片缓存 %s 失败: %w", path, err)
	}

	n, werr := f.Write(data)
	if werr == nil && n < len(data) {
		werr = io.ErrShortWrite
	}
	// Windows 需先关闭文件句柄，再删除残损文件。
	cerr := f.Close()
	if werr != nil || cerr != nil {
		_ = os.Remove(path)
		if werr != nil {
			return "", fmt.Errorf("写入图片缓存 %s 失败: %w", path, werr)
		}
		return "", fmt.Errorf("关闭图片缓存 %s 失败: %w", path, cerr)
	}

	_ = os.Chtimes(path, now, now)
	c.writesSincePrune++
	if (c.pruneEveryWrites > 0 && c.writesSincePrune >= c.pruneEveryWrites) ||
		(c.pruneInterval > 0 && now.Sub(c.lastPruneAt) >= c.pruneInterval) {
		_, _ = c.pruneLocked(now, name)
	}
	return filepath.Abs(path)
}

// Prune 按年龄、总字节与文件数上限清理缓存，返回删除数量。
func (c *Cache) Prune() (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pruneLocked(c.now(), "")
}

type cachedFile struct {
	name    string
	path    string
	size    int64
	modTime time.Time
}

func (c *Cache) pruneLocked(now time.Time, keepName string) (int, error) {
	c.writesSincePrune = 0
	c.lastPruneAt = now

	cacheDir := filepath.Join(c.dir, "image_cache")
	entries, err := os.ReadDir(cacheDir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("读取图片缓存目录失败: %w", err)
	}

	var (
		remaining  []cachedFile
		totalBytes int64
		removed    int
		firstErr   error
	)

	for _, entry := range entries {
		// 仅清理 32 位小写 hex 普通文件，跳过目录、软链及其他文件。
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 || !isLowerHex32(entry.Name()) {
			continue
		}
		info, infoErr := entry.Info()
		if infoErr != nil || !info.Mode().IsRegular() {
			continue
		}
		item := cachedFile{
			name:    entry.Name(),
			path:    filepath.Join(cacheDir, entry.Name()),
			size:    info.Size(),
			modTime: info.ModTime(),
		}

		if c.maxAge > 0 && item.name != keepName && now.Sub(item.modTime) > c.maxAge {
			if rerr := os.Remove(item.path); rerr == nil {
				removed++
				continue
			} else if firstErr == nil {
				firstErr = rerr
			}
		}

		remaining = append(remaining, item)
		totalBytes += item.size
	}

	totalFiles := len(remaining)
	overBytes := func() bool { return c.maxBytes > 0 && totalBytes > c.maxBytes }
	overFiles := func() bool { return c.maxFiles > 0 && totalFiles > c.maxFiles }

	if overBytes() || overFiles() {
		sort.Slice(remaining, func(i, j int) bool {
			if !remaining[i].modTime.Equal(remaining[j].modTime) {
				return remaining[i].modTime.Before(remaining[j].modTime)
			}
			return remaining[i].name < remaining[j].name
		})
		for _, item := range remaining {
			if !overBytes() && !overFiles() {
				break
			}
			if item.name == keepName {
				continue
			}
			if rerr := os.Remove(item.path); rerr == nil {
				removed++
				totalBytes -= item.size
				totalFiles--
			} else if firstErr == nil {
				firstErr = rerr
			}
		}
	}

	return removed, firstErr
}

func isLowerHex32(name string) bool {
	if len(name) != 32 {
		return false
	}
	for i := 0; i < len(name); i++ {
		ch := name[i]
		if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')) {
			return false
		}
	}
	return true
}
