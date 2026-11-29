// Package imagecache 提供图片内容缓存落盘：base64:// 入链图片解码后的本地缓存
// （data/image_cache/<md5>），URL 存路径闭合（base64 不入库原则不变）。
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
	// DefaultMaxAge 默认缓存文件最大空闲时长（7 天未命中自动清理）。
	DefaultMaxAge = 7 * 24 * time.Hour
	// DefaultMaxBytes 默认缓存目录总容量上限（256 MiB）。
	DefaultMaxBytes int64 = 256 << 20
	// DefaultMaxFiles 默认缓存目录最大文件数上限（4096 个）。
	DefaultMaxFiles = 4096
	// DefaultPruneInterval 默认两次写入触发自动清理的最短时间间隔。
	DefaultPruneInterval = 10 * time.Minute
	// DefaultPruneWriteCount 默认累计写入新文件次数触发自动清理的阈值。
	DefaultPruneWriteCount = 64
)

// Option 配置 Cache 的清理阈值与时钟函数。
type Option func(*Cache)

// WithMaxAge 设置缓存文件最大空闲时长（<= 0 表示不按文件年龄淘汰）。
func WithMaxAge(d time.Duration) Option {
	return func(c *Cache) { c.maxAge = d }
}

// WithMaxBytes 设置缓存目录总字节上限（<= 0 表示不按总字节淘汰）。
func WithMaxBytes(n int64) Option {
	return func(c *Cache) { c.maxBytes = n }
}

// WithMaxFiles 设置缓存目录最大文件数上限（<= 0 表示不按文件数淘汰）。
func WithMaxFiles(n int) Option {
	return func(c *Cache) { c.maxFiles = n }
}

// WithPrunePolicy 设置写入期间自动清理的节流触发策略（时间间隔与新写入次数；<= 0 禁用对应条件）。
func WithPrunePolicy(interval time.Duration, writeCount int) Option {
	return func(c *Cache) {
		c.pruneInterval = interval
		c.pruneEveryWrites = writeCount
	}
}

// WithNow 注入时钟函数（用于单测与压测控制时间推进）。
func WithNow(nowFn func() time.Time) Option {
	return func(c *Cache) {
		if nowFn != nil {
			c.now = nowFn
		}
	}
}

// Cache 将图片字节按内容哈希原子落盘到 <dir>/image_cache/，返回绝对路径。
// 内容级去重：同内容通过 O_CREATE|O_EXCL 原子去重并刷新 mtime，支持按年龄与容量/文件数淘汰。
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

// New 创建 Cache，dir 为数据根目录（如 "data"），缓存子目录为 <dir>/image_cache。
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

// Save 写入图片字节并返回绝对路径（持久化无歧义，重启/换 cwd 仍可读）。
// 使用 O_CREATE|O_EXCL 原子创建防并发半写，命中已有完整文件时刷新 mtime 实现磁盘 LRU；
// 写关失败立即清理残损文件并返回 error（调用方回退占位，不断链）。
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
			// 已存在完整文件：刷新 mtime 维持真 LRU，不计入新写入触发清理。
			_ = os.Chtimes(path, now, now)
			return filepath.Abs(path)
		}
		// 同名文件大小异常（如上次崩溃残余 0 字节文件）：清理后重建。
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
	// Windows 下必须先关闭句柄再执行 os.Remove，否则删除残损文件会因句柄占用失败。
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

// Prune 按文件年龄与总容量/总文件数双阈值清理 <dir>/image_cache/ 中的过期及最旧缓存文件，
// 返回实际删除的文件数。目录不存在视为空目录返回 (0, nil)。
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
		// 严格保护：仅操作直接子项中的 32 位小写 hex 普通文件，跳过目录、软链与异常文件。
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
