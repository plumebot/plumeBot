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
		// 仅累加前 8 列（user, nice, system, idle, iowait, irq, softirq, steal）；
		// 第 9/10 列 guest/guest_nice 已包含在 user/nice 中，不能重复累加。
		rawCols := fields[1:]
		if len(rawCols) > 8 {
			rawCols = rawCols[:8]
		}
		var sum uint64
		vals := make([]uint64, 0, len(rawCols))
		for _, f := range rawCols {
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

func parseCgroupMemoryInactiveFile(statRaw string) uint64 {
	for _, line := range strings.Split(statRaw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "inactive_file" {
			continue
		}
		v, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			return 0
		}
		return v
	}
	return 0
}

func parseCgroupMemoryLimit(maxRaw, curRaw, statRaw string, hostTotal uint64) (totalBytes, usedBytes, availBytes uint64, ok bool) {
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
	inactive := parseCgroupMemoryInactiveFile(statRaw)
	var used uint64
	if cur > inactive {
		used = cur - inactive
	}
	if used > limit {
		used = limit
	}
	return limit, used, limit - used, true
}

func parseProcMountEntries(content string) []procMount {
	seenMount := make(map[string]bool)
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
		seenMount[mp] = true
		out = append(out, procMount{
			Device:     dev,
			MountPoint: mp,
			FileSystem: fsType,
		})
	}
	return out
}

func dedupProcMountsByDevice(mounts []procMount, preferAbsDir string) []procMount {
	cleanTarget := ""
	if preferAbsDir != "" {
		cleanTarget = strings.TrimSuffix(preferAbsDir, "/")
		if cleanTarget == "" {
			cleanTarget = "/"
		}
	}

	bestIdxByDev := make(map[string]int)
	matchLen := func(mp string) int {
		if cleanTarget == "" {
			return -1
		}
		cleanMP := strings.TrimSuffix(mp, "/")
		if cleanMP == "" {
			cleanMP = "/"
		}
		if cleanTarget == cleanMP || strings.HasPrefix(cleanTarget, cleanMP+"/") {
			return len(cleanMP)
		}
		return -1
	}

	preferCandidate := func(cand, cur procMount) bool {
		// 1. 根目录最优先。
		if cand.MountPoint == "/" {
			return true
		}
		if cur.MountPoint == "/" {
			return false
		}
		// 2. 命中 preferAbsDir 且路径最长者优先。
		candMatch := matchLen(cand.MountPoint)
		curMatch := matchLen(cur.MountPoint)
		if candMatch != curMatch {
			return candMatch > curMatch
		}
		// 3. 否则路径最短（同长度按字典序最小）优先。
		if len(cand.MountPoint) != len(cur.MountPoint) {
			return len(cand.MountPoint) < len(cur.MountPoint)
		}
		return cand.MountPoint < cur.MountPoint
	}

	for i, m := range mounts {
		if !strings.HasPrefix(m.Device, "/dev/") {
			continue
		}
		prevIdx, exists := bestIdxByDev[m.Device]
		if !exists || preferCandidate(m, mounts[prevIdx]) {
			bestIdxByDev[m.Device] = i
		}
	}

	out := make([]procMount, 0, len(mounts))
	for i, m := range mounts {
		if !strings.HasPrefix(m.Device, "/dev/") {
			out = append(out, m)
			continue
		}
		if bestIdxByDev[m.Device] == i {
			out = append(out, m)
		}
	}
	return out
}

func parseProcMounts(content string) []procMount {
	return dedupProcMountsByDevice(parseProcMountEntries(content), "")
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
