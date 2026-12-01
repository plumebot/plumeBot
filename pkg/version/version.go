// Package version 提供构建版本元数据与 SemVer 比较工具。
package version

import (
	"fmt"
	"runtime"
	"strings"
)

const DevVersion = "dev"

// 发布构建时通过 -ldflags 注入以下变量。
var (
	Version   = DevVersion
	Commit    = ""
	BuildTime = ""
)

type BuildInfo struct {
	Version   string
	Commit    string
	BuildTime string
	OS        string
	Arch      string
}

// Current 返回当前进程的构建信息。
func Current() BuildInfo {
	v := strings.TrimSpace(Version)
	if v == "" {
		v = DevVersion
	}
	return BuildInfo{
		Version:   v,
		Commit:    strings.TrimSpace(Commit),
		BuildTime: strings.TrimSpace(BuildTime),
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
	}
}

func IsDev(v string) bool {
	trimmed := strings.TrimSpace(v)
	return trimmed == "" || trimmed == DevVersion
}

func (b BuildInfo) String() string {
	v := strings.TrimSpace(b.Version)
	if v == "" {
		v = DevVersion
	}
	commit := strings.TrimSpace(b.Commit)
	if commit == "" {
		commit = "unknown"
	}
	built := strings.TrimSpace(b.BuildTime)
	if built == "" {
		built = "unknown"
	}
	return fmt.Sprintf("PlumeBot %s (commit=%s, built=%s, %s/%s)", v, commit, built, b.OS, b.Arch)
}
