package imagecache

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func md5Name(data []byte) string {
	sum := md5.Sum(data)
	return hex.EncodeToString(sum[:])
}

func TestCacheSaveWritesFile(t *testing.T) {
	dir := t.TempDir()
	c := New(dir)
	data := []byte("hello image")

	path, err := c.Save(data)
	if err != nil {
		t.Fatalf("Save 失败: %v", err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读回缓存文件失败: %v", err)
	}
	if string(got) != string(data) {
		t.Errorf("缓存内容不符: %q", got)
	}
	if !filepath.IsAbs(path) {
		t.Errorf("应返回绝对路径, 实际 %q", path)
	}
	if !strings.Contains(filepath.ToSlash(path), filepath.ToSlash(filepath.Join(dir, "image_cache"))) {
		t.Errorf("路径应位于缓存目录, 实际 %q", path)
	}
}

func TestCacheSaveIdempotent(t *testing.T) {
	dir := t.TempDir()
	c := New(dir)
	data := []byte("same content")

	p1, err := c.Save(data)
	if err != nil {
		t.Fatalf("首次 Save 失败: %v", err)
	}
	p2, err := c.Save(data)
	if err != nil {
		t.Fatalf("二次 Save 失败: %v", err)
	}
	if p1 != p2 {
		t.Errorf("同内容应幂等同路径, %q vs %q", p1, p2)
	}

	entries, err := os.ReadDir(filepath.Join(dir, "image_cache"))
	if err != nil {
		t.Fatalf("读缓存目录失败: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("同内容应只落一个文件, 实际 %d", len(entries))
	}
}

func TestCacheSaveCreatesDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested", "data")
	c := New(dir)
	if _, err := c.Save([]byte("x")); err != nil {
		t.Fatalf("Save 应自动创建目录: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "image_cache")); err != nil {
		t.Errorf("image_cache 目录应存在: %v", err)
	}
}

func TestCacheSaveConcurrentDeduplication(t *testing.T) {
	dir := t.TempDir()
	c := New(dir)
	data := bytes.Repeat([]byte("concurrent-img-"), 1024)

	const workers = 32
	paths := make([]string, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			paths[idx], errs[idx] = c.Save(data)
		}(i)
	}
	wg.Wait()

	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("goroutine %d Save 失败: %v", i, errs[i])
		}
		if paths[i] != paths[0] {
			t.Fatalf("并发保存路径不一致: %q vs %q", paths[i], paths[0])
		}
	}

	entries, err := os.ReadDir(filepath.Join(dir, "image_cache"))
	if err != nil {
		t.Fatalf("ReadDir 失败: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("同图并发保存应仅存在 1 个文件, 实际 %d", len(entries))
	}
	got, err := os.ReadFile(paths[0])
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("落盘内容损坏或读回失败: len=%d err=%v", len(got), err)
	}
}

func TestCacheSaveHealsCorruptSizeFile(t *testing.T) {
	dir := t.TempDir()
	cacheDir := filepath.Join(dir, "image_cache")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatalf("MkdirAll 失败: %v", err)
	}
	data := []byte("valid-image-payload")
	corruptPath := filepath.Join(cacheDir, md5Name(data))
	if err := os.WriteFile(corruptPath, nil, 0o644); err != nil {
		t.Fatalf("预设 0 字节残损文件失败: %v", err)
	}

	c := New(dir)
	p, err := c.Save(data)
	if err != nil {
		t.Fatalf("Save 自愈失败: %v", err)
	}
	got, err := os.ReadFile(p)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("自愈后文件内容不符: got=%q err=%v", got, err)
	}
}

func TestCachePruneByAge(t *testing.T) {
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	c := New(t.TempDir(),
		WithMaxAge(1*time.Hour),
		WithPrunePolicy(0, 0),
		WithNow(func() time.Time { return now }),
	)

	oldPath, err := c.Save([]byte("old-img"))
	if err != nil {
		t.Fatalf("Save old 失败: %v", err)
	}
	now = now.Add(40 * time.Minute)
	newPath, err := c.Save([]byte("new-img"))
	if err != nil {
		t.Fatalf("Save new 失败: %v", err)
	}

	now = now.Add(30 * time.Minute) // old 年龄 70m > 1h，new 年龄 30m <= 1h
	removed, err := c.Prune()
	if err != nil {
		t.Fatalf("Prune 失败: %v", err)
	}
	if removed != 1 {
		t.Fatalf("应清理 1 个超龄文件, 实际 %d", removed)
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("oldPath 应被删除, err=%v", err)
	}
	if _, err := os.Stat(newPath); err != nil {
		t.Fatalf("newPath 应保留, err=%v", err)
	}
}

func TestCachePruneLRUOnHitRefreshMtimeAndLimits(t *testing.T) {
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	c := New(t.TempDir(),
		WithMaxAge(0),
		WithMaxFiles(3),
		WithMaxBytes(1024),
		WithPrunePolicy(0, 0),
		WithNow(func() time.Time { return now }),
	)

	imgA := bytes.Repeat([]byte("A"), 20)
	imgB := bytes.Repeat([]byte("B"), 20)
	imgC := bytes.Repeat([]byte("C"), 20)
	imgD := bytes.Repeat([]byte("D"), 20)

	pA, _ := c.Save(imgA)
	now = now.Add(1 * time.Second)
	pB, _ := c.Save(imgB)
	now = now.Add(1 * time.Second)
	pC, _ := c.Save(imgC)

	// 再次命中 imgA，刷新其 mtime，使其成为比 imgB 更新的文件。
	now = now.Add(5 * time.Second)
	if _, err := c.Save(imgA); err != nil {
		t.Fatalf("命中 Save(A) 失败: %v", err)
	}
	now = now.Add(1 * time.Second)
	pD, _ := c.Save(imgD)

	removed, err := c.Prune()
	if err != nil {
		t.Fatalf("Prune 失败: %v", err)
	}
	if removed != 1 {
		t.Fatalf("MaxFiles=3 应淘汰 1 个最旧文件, 实际 %d", removed)
	}
	if _, err := os.Stat(pB); !os.IsNotExist(err) {
		t.Fatalf("最久未命中的 pB 应被淘汰, err=%v", err)
	}
	for _, keep := range []string{pA, pC, pD} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("活跃/较新文件 %s 应保留, err=%v", keep, err)
		}
	}

	// 再测试 MaxBytes 淘汰最旧的 pC（保留 pA, pD，总字节 40 <= 40）。
	c.maxBytes = 40
	removed, err = c.Prune()
	if err != nil {
		t.Fatalf("Prune MaxBytes 失败: %v", err)
	}
	if removed != 1 {
		t.Fatalf("MaxBytes=40 应淘汰 1 个文件, 实际 %d", removed)
	}
	if _, err := os.Stat(pC); !os.IsNotExist(err) {
		t.Fatalf("pC 应被按容量淘汰, err=%v", err)
	}
}

func TestCacheSaveAutoPruneThrottledAndProtectsCurrent(t *testing.T) {
	now := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	c := New(t.TempDir(),
		WithMaxAge(0),
		WithMaxFiles(2),
		WithMaxBytes(1024),
		WithPrunePolicy(10*time.Minute, 3),
		WithNow(func() time.Time { return now }),
	)

	var paths []string
	for i := 0; i < 3; i++ {
		now = now.Add(1 * time.Second)
		p, err := c.Save([]byte(fmt.Sprintf("img-%d", i)))
		if err != nil {
			t.Fatalf("Save %d 失败: %v", i, err)
		}
		paths = append(paths, p)
	}
	// 第 3 次写入触发了 writeCount=3 自动清理，仅保留 2 个最新文件（paths[1], paths[2]）。
	if _, err := os.Stat(paths[0]); !os.IsNotExist(err) {
		t.Fatalf("触发节流清理后最旧文件应已删除, err=%v", err)
	}
	if _, err := os.Stat(paths[2]); err != nil {
		t.Fatalf("当前刚写入的文件应受保护保留, err=%v", err)
	}

	// 再验证时间间隔触发自动清理（即使仅 1 次新写入且 MaxFiles=1 保护当前文件）。
	c.maxFiles = 1
	now = now.Add(11 * time.Minute)
	pLatest, err := c.Save([]byte("latest-img"))
	if err != nil {
		t.Fatalf("Save latest 失败: %v", err)
	}
	if _, err := os.Stat(pLatest); err != nil {
		t.Fatalf("刚写入的 pLatest 必须受保护存在, err=%v", err)
	}
	if _, err := os.Stat(paths[1]); !os.IsNotExist(err) {
		t.Fatalf("旧文件 paths[1] 应在时间间隔触发清理后被删, err=%v", err)
	}
}

func TestCachePruneSafetyBoundaries(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	c := New(dir,
		WithMaxAge(1*time.Millisecond),
		WithMaxFiles(1),
		WithMaxBytes(1),
		WithPrunePolicy(0, 0),
		WithNow(func() time.Time { return now }),
	)

	// 1. 缓存目录尚不存在时 Prune 不报错且返回 0。
	removed, err := c.Prune()
	if err != nil || removed != 0 {
		t.Fatalf("空目录 Prune = (%d, %v), 期望 (0, nil)", removed, err)
	}

	// 2. 非 32hex 小写文件与子目录应绝对安全保留（时钟推进到真实 mtime 之后并加三重淘汰压力）。
	cacheDir := filepath.Join(dir, "image_cache")
	if err := os.MkdirAll(filepath.Join(cacheDir, "subdir"), 0o755); err != nil {
		t.Fatalf("创建子目录失败: %v", err)
	}
	nonHexFiles := []string{
		filepath.Join(cacheDir, ".keep"),
		filepath.Join(cacheDir, "README.txt"),
		filepath.Join(cacheDir, strings.Repeat("A", 32)), // 大写 hex 非缓存文件
	}
	for _, f := range nonHexFiles {
		if err := os.WriteFile(f, []byte("keep"), 0o644); err != nil {
			t.Fatalf("写入测试文件失败: %v", err)
		}
	}

	now = time.Now().Add(1 * time.Hour)
	removed, err = c.Prune()
	if err != nil || removed != 0 {
		t.Fatalf("仅存在保护文件时 Prune = (%d, %v), 期望 (0, nil)", removed, err)
	}
	for _, f := range nonHexFiles {
		if _, err := os.Stat(f); err != nil {
			t.Fatalf("非缓存文件 %s 不应被清理: %v", f, err)
		}
	}
	if _, err := os.Stat(filepath.Join(cacheDir, "subdir")); err != nil {
		t.Fatalf("子目录不应被清理: %v", err)
	}

	// 3. 目标路径为同名 32hex 目录（非普通文件）时，Save 必须拒绝并返回错误。
	payload := []byte("dir-collision")
	hexDir := filepath.Join(cacheDir, md5Name(payload))
	if err := os.MkdirAll(hexDir, 0o755); err != nil {
		t.Fatalf("创建同名目录失败: %v", err)
	}
	if _, err := c.Save(payload); err == nil {
		t.Fatal("目标路径为非普通文件时 Save 应报错")
	}
	if info, statErr := os.Stat(hexDir); statErr != nil || !info.IsDir() {
		t.Fatalf("同名目录不应被破坏: statErr=%v", statErr)
	}

	// 4. 命中已有完整文件不计入 writesSincePrune，也不触发节流自动清理。
	hitNow := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	cHit := New(t.TempDir(),
		WithMaxAge(0),
		WithMaxFiles(1),
		WithPrunePolicy(0, 3),
		WithNow(func() time.Time { return hitNow }),
	)
	p0, err := cHit.Save([]byte("hit-0"))
	if err != nil {
		t.Fatalf("Save hit-0 失败: %v", err)
	}
	hitNow = hitNow.Add(time.Second)
	if _, err := cHit.Save([]byte("hit-1")); err != nil {
		t.Fatalf("Save hit-1 失败: %v", err)
	}
	for i := 0; i < 5; i++ {
		hitNow = hitNow.Add(time.Second)
		if _, err := cHit.Save([]byte("hit-1")); err != nil {
			t.Fatalf("重复命中 Save hit-1 失败: %v", err)
		}
	}
	if cHit.writesSincePrune != 2 {
		t.Fatalf("重复命中不应增加 writesSincePrune, 实际 %d", cHit.writesSincePrune)
	}
	if _, err := os.Stat(p0); err != nil {
		t.Fatalf("未触发节流清理时旧文件 hit-0 应仍保留: %v", err)
	}

	// 5. 软链保护：即使名为 32hex 小写且处于超龄+超限淘汰压力下，Save 应拒绝且 Prune 绝不删除软链。
	linkPayload := []byte("symlink-collision")
	linkPath := filepath.Join(cacheDir, md5Name(linkPayload))
	if err := os.Symlink(filepath.Join(cacheDir, "README.txt"), linkPath); err != nil {
		t.Logf("当前环境无软链创建权限，跳过软链保护断言: %v", err)
	} else {
		now = time.Now().Add(2 * time.Hour)
		if _, err := c.Save(linkPayload); err == nil {
			t.Fatal("目标路径为软链时 Save 应报错")
		}
		removed, err := c.Prune()
		if err != nil || removed != 0 {
			t.Fatalf("Prune 含软链目录 = (%d, %v), 期望 (0, nil)", removed, err)
		}
		if _, err := os.Lstat(linkPath); err != nil {
			t.Fatalf("软链不应被 Prune 删除: %v", err)
		}
		if _, err := os.Stat(hexDir); err != nil {
			t.Fatalf("同名 32hex 目录不应被 Prune 删除: %v", err)
		}
		readme, err := os.ReadFile(filepath.Join(cacheDir, "README.txt"))
		if err != nil || string(readme) != "keep" {
			t.Fatalf("软链目标 README.txt 应保持完好: content=%q err=%v", readme, err)
		}
	}
}
