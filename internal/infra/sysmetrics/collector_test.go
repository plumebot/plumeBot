package sysmetrics

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCollectAppStorage(t *testing.T) {
	root := t.TempDir()
	dataDir := filepath.Join(root, "data")
	imgDir := filepath.Join(dataDir, "image_cache")
	logDir := filepath.Join(root, "logs")
	pluginDir := filepath.Join(root, "plugins")

	for _, d := range []string{dataDir, imgDir, logDir, pluginDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	writeBytes := func(p string, n int) {
		t.Helper()
		if err := os.WriteFile(p, make([]byte, n), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	writeBytes(filepath.Join(dataDir, "plumebot.db"), 100)
	writeBytes(filepath.Join(dataDir, "plumebot.db-wal"), 40)
	writeBytes(filepath.Join(dataDir, "plumebot.db-shm"), 10)
	writeBytes(filepath.Join(dataDir, "other.txt"), 999)
	writeBytes(filepath.Join(imgDir, "a.png"), 200)
	writeBytes(filepath.Join(logDir, "info.log"), 300)
	writeBytes(filepath.Join(pluginDir, "demo.exe"), 400)

	c := NewCollector(dataDir, logDir, pluginDir)
	items, total := c.CollectAppStorage(context.Background())

	got := make(map[string]uint64, len(items))
	for _, it := range items {
		got[it.Key] = it.Bytes
	}

	if got["database"] != 150 {
		t.Fatalf("database bytes = %d, want 150", got["database"])
	}
	if got["image_cache"] != 200 {
		t.Fatalf("image_cache bytes = %d, want 200", got["image_cache"])
	}
	if got["logs"] != 300 {
		t.Fatalf("logs bytes = %d, want 300", got["logs"])
	}
	if got["plugins"] != 400 {
		t.Fatalf("plugins bytes = %d, want 400", got["plugins"])
	}
	if total != 1050 {
		t.Fatalf("total bytes = %d, want 1050", total)
	}
}

func TestCollectHostPrimitives(t *testing.T) {
	ctx := context.Background()
	c := NewCollector(t.TempDir(), t.TempDir(), t.TempDir())

	info := c.CollectHostInfo(ctx)
	if info.OS == "" || info.Arch == "" {
		t.Fatalf("host info missing os/arch: %+v", info)
	}

	sample := c.SampleCPU(ctx)
	if !sample.Valid || sample.TotalTicks == 0 {
		t.Fatalf("unexpected cpu sample: %+v", sample)
	}

	mem := c.CollectHostMemory(ctx)
	if !mem.Available || mem.TotalBytes == 0 || mem.UsedBytes > mem.TotalBytes {
		t.Fatalf("unexpected host memory: %+v", mem)
	}

	rss, ok := c.CollectProcessRSS(ctx)
	if !ok || rss == 0 {
		t.Fatalf("unexpected rss: %d ok=%v", rss, ok)
	}

	disks, def := c.CollectDisks(ctx)
	if len(disks) == 0 || def == "" {
		t.Fatalf("unexpected disks: len=%d default=%q", len(disks), def)
	}
}

func TestProcParsers(t *testing.T) {
	t.Run("proc_stat_cpu", func(t *testing.T) {
		// 第 9/10 列 guest=80、guest_nice=20 已包含在 user/nice 中，不应重复累加。
		raw := "cpu  100 20 30 400 50 10 5 0 80 20\ncpu0 50 10 15 200 25 5 2 0 40 10\n"
		total, idle, ok := parseProcStatCPU(raw)
		if !ok || total != 615 || idle != 450 {
			t.Fatalf("got total=%d idle=%d ok=%v", total, idle, ok)
		}
	})

	t.Run("proc_self_stat_special_comm", func(t *testing.T) {
		// 进程名含空格与右括号，确保定位最后一个 ')'。
		raw := "1234 (plume bot (test)) S 1 1 1 0 -1 0 0 0 0 0 111 222 0 0 20 0\n"
		ticks, ok := parseProcSelfStatTicks(raw)
		if !ok || ticks != 333 {
			t.Fatalf("got ticks=%d ok=%v, want 333", ticks, ok)
		}
	})

	t.Run("proc_uptime_and_loadavg", func(t *testing.T) {
		up, ok := parseProcUptime("12345.67 99999.0\n")
		if !ok || up != 12345 {
			t.Fatalf("uptime=%d ok=%v", up, ok)
		}
		l1, l5, l15, ok := parseProcLoadAvg("0.42 0.35 0.28 1/234 5678\n")
		if !ok || l1 != 0.42 || l5 != 0.35 || l15 != 0.28 {
			t.Fatalf("load=(%v,%v,%v) ok=%v", l1, l5, l15, ok)
		}
	})

	t.Run("proc_meminfo_fallback", func(t *testing.T) {
		raw := "MemTotal:       4000 kB\nMemFree:        500 kB\nBuffers:        200 kB\nCached:         300 kB\n"
		total, avail, ok := parseProcMeminfo(raw)
		if !ok || total != 4000*1024 || avail != 1000*1024 {
			t.Fatalf("total=%d avail=%d ok=%v", total, avail, ok)
		}
	})

	t.Run("proc_status_vmrss", func(t *testing.T) {
		raw := "Name:\tplumebot\nVmRSS:\t  12345 kB\n"
		rss, ok := parseProcStatusVmRSS(raw)
		if !ok || rss != 12345*1024 {
			t.Fatalf("rss=%d ok=%v", rss, ok)
		}
	})

	t.Run("cgroup_limit", func(t *testing.T) {
		statRaw := "anon 400000000\ninactive_file 136870912\nactive_file 1000\n"
		total, used, avail, ok := parseCgroupMemoryLimit("2147483648\n", "536870912\n", statRaw, 8*1024*1024*1024)
		if !ok || total != 2147483648 || used != 400000000 || avail != 1747483648 {
			t.Fatalf("cgroup=(%d,%d,%d) ok=%v", total, used, avail, ok)
		}
		// 无 memory.stat 时回退为直接使用 memory.current。
		total, used, avail, ok = parseCgroupMemoryLimit("2147483648\n", "536870912\n", "", 8*1024*1024*1024)
		if !ok || total != 2147483648 || used != 536870912 || avail != 1610612736 {
			t.Fatalf("cgroup fallback=(%d,%d,%d) ok=%v", total, used, avail, ok)
		}
		if _, _, _, ok := parseCgroupMemoryLimit("max\n", "100\n", "", 8*1024*1024*1024); ok {
			t.Fatal("expected max to return false")
		}
	})

	t.Run("proc_mounts_filter_and_dedup", func(t *testing.T) {
		raw := strings.Join([]string{
			"proc /proc proc rw,nosuid 0 0",
			"tmpfs /run tmpfs rw 0 0",
			"/dev/sda1 / ext4 rw 0 0",
			"/dev/sda1 /var/lib/dup ext4 rw 0 0",
			"/dev/sdb1 /data\\040disk xfs rw 0 0",
			"overlay /etc/hosts overlay ro 0 0",
		}, "\n")
		mounts := parseProcMounts(raw)
		if len(mounts) != 2 {
			t.Fatalf("got %d mounts: %+v", len(mounts), mounts)
		}
		if mounts[0].MountPoint != "/" || mounts[1].MountPoint != "/data disk" {
			t.Fatalf("unexpected mounts: %+v", mounts)
		}
	})

	t.Run("proc_mounts_docker_prefer_data_dir", func(t *testing.T) {
		raw := strings.Join([]string{
			"overlay / overlay rw 0 0",
			"/dev/sda1 /app/config ext4 rw 0 0",
			"/dev/sda1 /app/data ext4 rw 0 0",
			"/dev/sda1 /app/logs ext4 rw 0 0",
		}, "\n")
		entries := parseProcMountEntries(raw)
		mounts := dedupProcMountsByDevice(entries, "/app/data")
		if len(mounts) != 2 {
			t.Fatalf("got %d mounts: %+v", len(mounts), mounts)
		}
		if mounts[0].MountPoint != "/" || mounts[1].MountPoint != "/app/data" {
			t.Fatalf("unexpected mounts: %+v", mounts)
		}
	})
}
