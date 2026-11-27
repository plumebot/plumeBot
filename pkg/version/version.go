// Package version 保存构建时注入的版本元数据与 SemVer 解析比较工具。
package version

import (
	"fmt"
	"runtime"
	"strings"
)

// DevVersion 是本地未注入发布版本号时的默认版本标识。
const DevVersion = "dev"

// 构建元数据：发布构建时通过 -ldflags "-X plumebot/pkg/version.xxx=..." 注入。
var (
	Version   = DevVersion
	Commit    = ""
	BuildTime = ""
)

// BuildInfo 描述当前二进制的构建版本与运行平台信息。
type BuildInfo struct {
	Version   string
	Commit    string
	BuildTime string
	OS        string
	Arch      string
}

// Current 返回当前进程的构建信息快照，空字段按约定兜底展示值。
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

// IsDev 判断给定版本号是否属于本地开发版本（不可作为在线自更新基准）。
func IsDev(v string) bool {
	trimmed := strings.TrimSpace(v)
	return trimmed == "" || trimmed == DevVersion
}

// String 返回便于命令行与日志输出的版本信息文本。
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
