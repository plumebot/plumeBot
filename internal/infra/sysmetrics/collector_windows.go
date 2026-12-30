//go:build windows

package sysmetrics

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"

	"plumebot/internal/domain/entity"
)

var (
	modKernel32               = windows.NewLazySystemDLL("kernel32.dll")
	modPSAPI                  = windows.NewLazySystemDLL("psapi.dll")
	procGetTickCount64        = modKernel32.NewProc("GetTickCount64")
	procGetSystemTimes        = modKernel32.NewProc("GetSystemTimes")
	procGlobalMemoryStatusEx  = modKernel32.NewProc("GlobalMemoryStatusEx")
	procGetProcessMemoryInfo  = modPSAPI.NewProc("GetProcessMemoryInfo")
	procK32GetProcessMemInfo  = modKernel32.NewProc("K32GetProcessMemoryInfo")
)

type memoryStatusEx struct {
	Length               uint32
	MemoryLoad           uint32
	TotalPhys            uint64
	AvailPhys            uint64
	TotalPageFile        uint64
	AvailPageFile        uint64
	TotalVirtual         uint64
	AvailVirtual         uint64
	AvailExtendedVirtual uint64
}

type processMemoryCounters struct {
	CB                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

func filetimeToUint64(ft windows.Filetime) uint64 {
	return uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime)
}

func (c *Collector) CollectHostInfo(_ context.Context) entity.HostInfo {
	info := baseHostInfo()
	if err := procGetTickCount64.Find(); err == nil {
		r1, r2, _ := procGetTickCount64.Call()
		var ms uint64
		if unsafe.Sizeof(uintptr(0)) == 4 {
			ms = uint64(r2)<<32 | uint64(r1)
		} else {
			ms = uint64(r1)
		}
		info.UptimeSeconds = ms / 1000
		info.UptimeAvailable = true
	}
	return info
}

func (c *Collector) SampleCPU(_ context.Context) entity.CPUSample {
	if procGetSystemTimes.Find() != nil {
		return entity.CPUSample{}
	}
	var idle, kernel, user windows.Filetime
	r, _, _ := procGetSystemTimes.Call(
		uintptr(unsafe.Pointer(&idle)),
		uintptr(unsafe.Pointer(&kernel)),
		uintptr(unsafe.Pointer(&user)),
	)
	if r == 0 {
		return entity.CPUSample{}
	}
	// Windows 下 kernel 时间已包含 idle 时间。
	idleTicks := filetimeToUint64(idle)
	totalTicks := filetimeToUint64(kernel) + filetimeToUint64(user)
	if totalTicks == 0 {
		return entity.CPUSample{}
	}

	var procTicks uint64
	var creation, exit, pKernel, pUser windows.Filetime
	if err := windows.GetProcessTimes(windows.CurrentProcess(), &creation, &exit, &pKernel, &pUser); err == nil {
		procTicks = filetimeToUint64(pKernel) + filetimeToUint64(pUser)
	}
	return entity.CPUSample{
		TotalTicks:   totalTicks,
		IdleTicks:    idleTicks,
		ProcessTicks: procTicks,
		Valid:        true,
	}
}

func (c *Collector) CollectLoadAvg(_ context.Context) (float64, float64, float64, bool) {
	return 0, 0, 0, false
}

func (c *Collector) CollectHostMemory(_ context.Context) entity.HostMemoryMetrics {
	if procGlobalMemoryStatusEx.Find() != nil {
		return entity.HostMemoryMetrics{}
	}
	var ms memoryStatusEx
	ms.Length = uint32(unsafe.Sizeof(ms))
	r, _, _ := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&ms)))
	if r == 0 || ms.TotalPhys == 0 {
		return entity.HostMemoryMetrics{}
	}
	avail := ms.AvailPhys
	if avail > ms.TotalPhys {
		avail = ms.TotalPhys
	}
	used := ms.TotalPhys - avail
	return entity.HostMemoryMetrics{
		Available:      true,
		TotalBytes:     ms.TotalPhys,
		UsedBytes:      used,
		AvailableBytes: avail,
		UsedPercent:    float64(used) / float64(ms.TotalPhys) * 100,
	}
}

func (c *Collector) CollectProcessRSS(_ context.Context) (uint64, bool) {
	var pmc processMemoryCounters
	pmc.CB = uint32(unsafe.Sizeof(pmc))
	handle := uintptr(windows.CurrentProcess())

	if procGetProcessMemoryInfo.Find() == nil {
		r, _, _ := procGetProcessMemoryInfo.Call(handle, uintptr(unsafe.Pointer(&pmc)), uintptr(pmc.CB))
		if r != 0 {
			return uint64(pmc.WorkingSetSize), true
		}
	}
	if procK32GetProcessMemInfo.Find() == nil {
		r, _, _ := procK32GetProcessMemInfo.Call(handle, uintptr(unsafe.Pointer(&pmc)), uintptr(pmc.CB))
		if r != 0 {
			return uint64(pmc.WorkingSetSize), true
		}
	}
	return 0, false
}

func (c *Collector) CollectDisks(_ context.Context) ([]entity.DiskPartitionMetrics, string) {
	seen := make(map[string]bool)
	var disks []entity.DiskPartitionMetrics

	addDrive := func(root string) {
		root = strings.ToUpper(root)
		if seen[root] {
			return
		}
		ptr, err := windows.UTF16PtrFromString(root)
		if err != nil {
			return
		}
		var freeAvail, total, totalFree uint64
		if err := windows.GetDiskFreeSpaceEx(ptr, &freeAvail, &total, &totalFree); err != nil || total == 0 {
			return
		}
		if freeAvail > total {
			freeAvail = total
		}
		used := total - freeAvail
		fsName := readVolumeFS(ptr)
		seen[root] = true
		disks = append(disks, entity.DiskPartitionMetrics{
			ID:          root,
			MountPoint:  root,
			FileSystem:  fsName,
			TotalBytes:  total,
			UsedBytes:   used,
			FreeBytes:   freeAvail,
			UsedPercent: float64(used) / float64(total) * 100,
		})
	}

	if mask, err := windows.GetLogicalDrives(); err == nil {
		for i := 0; i < 26; i++ {
			if mask&(1<<uint(i)) == 0 {
				continue
			}
			root := string(rune('A'+i)) + `:\`
			ptr, err := windows.UTF16PtrFromString(root)
			if err != nil {
				continue
			}
			if windows.GetDriveType(ptr) == windows.DRIVE_FIXED {
				addDrive(root)
			}
		}
	}

	defaultDisk := ""
	targetDir := c.dataDir
	if targetDir == "" {
		targetDir = "."
	}
	if abs, err := filepath.Abs(targetDir); err == nil {
		if vol := filepath.VolumeName(abs); vol != "" {
			cand := strings.ToUpper(vol) + `\`
			addDrive(cand)
			if seen[cand] {
				defaultDisk = cand
			}
		}
	}

	sort.Slice(disks, func(i, j int) bool {
		return disks[i].ID < disks[j].ID
	})
	if defaultDisk == "" && len(disks) > 0 {
		defaultDisk = disks[0].ID
	}
	return disks, defaultDisk
}

func readVolumeFS(root *uint16) string {
	var volName [windows.MAX_PATH + 1]uint16
	var fsName [windows.MAX_PATH + 1]uint16
	var serial, maxComp, flags uint32
	if err := windows.GetVolumeInformation(
		root,
		&volName[0], uint32(len(volName)),
		&serial, &maxComp, &flags,
		&fsName[0], uint32(len(fsName)),
	); err != nil {
		return ""
	}
	return windows.UTF16ToString(fsName[:])
}
