package sysmetrics

import (
	"strconv"
	"strings"
)

type procMount struct {
	Device     string
	MountPoint string
	FileSystem string
}

var allowedLinuxFS = map[string]bool{
	"ext2":     true,
	"ext3":     true,
	"ext4":     true,
	"xfs":      true,
	"btrfs":    true,
	"zfs":      true,
	"f2fs":     true,
	"ntfs":     true,
	"ntfs3":    true,
	"fuseblk":  true,
	"vfat":     true,
	"exfat":    true,
	"overlay":  true,
	"nfs":      true,
	"nfs4":     true,
	"cifs":     true,
	"smb3":     true,
	"virtiofs": true,
	"apfs":     true,
}

func parseProcStatCPU(content string) (total, idle uint64, ok bool) {
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || fields[0] != "cpu" {
			continue
		}
		var sum uint64
		vals := make([]uint64, 0, len(fields)-1)
		for _, f := range fields[1:] {
			v, err := strconv.ParseUint(f, 10, 64)
			if err != nil {
				return 0, 0, false
			}
			sum += v
			vals = append(vals, v)
		}
		idleVal := vals[3]
		if len(vals) >= 5 {
			idleVal += vals[4] // iowait
		}
		return sum, idleVal, sum > 0
	}
	return 0, 0, false
}

func parseProcSelfStatTicks(content string) (uint64, bool) {
	idx := strings.LastIndexByte(content, ')')
	if idx < 0 || idx+1 >= len(content) {
		return 0, false
	}
	fields := strings.Fields(content[idx+1:])
	// 索引 0 为 state，索引 11 为 utime，索引 12 为 stime。
	if len(fields) < 13 {
		return 0, false
	}
	utime, err1 := strconv.ParseUint(fields[11], 10, 64)
	stime, err2 := strconv.ParseUint(fields[12], 10, 64)
	if err1 != nil || err2 != nil {
		return 0, false
	}
	return utime + stime, true
}

func parseProcUptime(content string) (uint64, bool) {
	fields := strings.Fields(content)
	if len(fields) == 0 {
		return 0, false
	}
	val, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || val < 0 {
		return 0, false
	}
	return uint64(val), true
}

func parseProcLoadAvg(content string) (l1, l5, l15 float64, ok bool) {
	fields := strings.Fields(content)
	if len(fields) < 3 {
		return 0, 0, 0, false
	}
	var err error
	if l1, err = strconv.ParseFloat(fields[0], 64); err != nil {
		return 0, 0, 0, false
	}
	if l5, err = strconv.ParseFloat(fields[1], 64); err != nil {
		return 0, 0, 0, false
	}
	if l15, err = strconv.ParseFloat(fields[2], 64); err != nil {
		return 0, 0, 0, false
	}
	return l1, l5, l15, true
}

func parseProcMeminfo(content string) (totalBytes, availBytes uint64, ok bool) {
	var memTotalKB, memAvailKB, memFreeKB, buffersKB, cachedKB uint64
	var hasTotal, hasAvail bool
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		v, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			memTotalKB = v
			hasTotal = true
		case "MemAvailable:":
			memAvailKB = v
			hasAvail = true
		case "MemFree:":
			memFreeKB = v
		case "Buffers:":
			buffersKB = v
		case "Cached:":
			cachedKB = v
		}
	}
	if !hasTotal || memTotalKB == 0 {
		return 0, 0, false
	}
	if !hasAvail {
		memAvailKB = memFreeKB + buffersKB + cachedKB
		if memAvailKB > memTotalKB {
			memAvailKB = memTotalKB
		}
	}
	return memTotalKB * 1024, memAvailKB * 1024, true
}

func parseProcStatusVmRSS(content string) (uint64, bool) {
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "VmRSS:" {
			continue
		}
		kb, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			return 0, false
		}
		return kb * 1024, true
	}
	return 0, false
}

func parseCgroupMemoryLimit(maxRaw, curRaw string, hostTotal uint64) (totalBytes, usedBytes, availBytes uint64, ok bool) {
	maxStr := strings.TrimSpace(maxRaw)
	if maxStr == "" || maxStr == "max" {
		return 0, 0, 0, false
	}
	limit, err := strconv.ParseUint(maxStr, 10, 64)
	if err != nil || limit == 0 || (hostTotal > 0 && limit >= hostTotal) {
		return 0, 0, 0, false
	}
	cur, err := strconv.ParseUint(strings.TrimSpace(curRaw), 10, 64)
	if err != nil {
		return 0, 0, 0, false
	}
	if cur > limit {
		cur = limit
	}
	return limit, cur, limit - cur, true
}

func parseProcMounts(content string) []procMount {
	seenMount := make(map[string]bool)
	seenDev := make(map[string]bool)
	var out []procMount

	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		dev := decodeMountField(fields[0])
		mp := decodeMountField(fields[1])
		fsType := fields[2]
		if !allowedLinuxFS[fsType] {
			continue
		}
		if shouldSkipMountPoint(mp) {
			continue
		}
		if seenMount[mp] {
			continue
		}
		// 跳过同一块物理设备重复 bind-mount 到非根子路径。
		if strings.HasPrefix(dev, "/dev/") && seenDev[dev] {
			continue
		}
		seenMount[mp] = true
		if strings.HasPrefix(dev, "/dev/") {
			seenDev[dev] = true
		}
		out = append(out, procMount{
			Device:     dev,
			MountPoint: mp,
			FileSystem: fsType,
		})
	}
	return out
}

func shouldSkipMountPoint(mp string) bool {
	if mp == "" || !strings.HasPrefix(mp, "/") {
		return true
	}
	prefixes := []string{"/proc", "/sys", "/dev", "/run", "/snap/"}
	for _, p := range prefixes {
		if mp == p || strings.HasPrefix(mp, strings.TrimSuffix(p, "/")+"/") {
			return true
		}
	}
	// 容器常见只读单文件挂载（如 /etc/hosts、/etc/resolv.conf）
	if mp == "/etc/hosts" || mp == "/etc/hostname" || mp == "/etc/resolv.conf" {
		return true
	}
	return false
}

func decodeMountField(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	r := strings.NewReplacer(
		`\040`, " ",
		`\011`, "\t",
		`\012`, "\n",
		`\134`, `\`,
	)
	return r.Replace(s)
}
