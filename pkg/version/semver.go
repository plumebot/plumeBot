package version

import (
	"fmt"
	"strconv"
	"strings"
)

// Semver 表示遵循 SemVer 2.0.0 规范的语义化版本号。
type Semver struct {
	Major      int
	Minor      int
	Patch      int
	Prerelease string
	Build      string
}

// ParseSemver 解析语义化版本字符串（允许可选单个前导 "v"）。
func ParseSemver(raw string) (Semver, error) {
	if raw == "" {
		return Semver{}, fmt.Errorf("版本号不能为空")
	}
	s := strings.TrimPrefix(raw, "v")
	if s == "" || strings.HasPrefix(s, "v") || strings.HasPrefix(s, "V") {
		return Semver{}, fmt.Errorf("非法版本号 %q", raw)
	}

	var build string
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		build = s[idx+1:]
		s = s[:idx]
		if err := validateIdentifiers(build, false); err != nil {
			return Semver{}, fmt.Errorf("非法 build 元数据 %q: %w", raw, err)
		}
	}

	var prerelease string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		prerelease = s[idx+1:]
		s = s[:idx]
		if err := validateIdentifiers(prerelease, true); err != nil {
			return Semver{}, fmt.Errorf("非法 prerelease 标识 %q: %w", raw, err)
		}
	}

	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return Semver{}, fmt.Errorf("版本号主段必须为 MAJOR.MINOR.PATCH: %q", raw)
	}

	major, err := parseCoreNumber(parts[0])
	if err != nil {
		return Semver{}, fmt.Errorf("非法 major 版本号 %q: %w", raw, err)
	}
	minor, err := parseCoreNumber(parts[1])
	if err != nil {
		return Semver{}, fmt.Errorf("非法 minor 版本号 %q: %w", raw, err)
	}
	patch, err := parseCoreNumber(parts[2])
	if err != nil {
		return Semver{}, fmt.Errorf("非法 patch 版本号 %q: %w", raw, err)
	}

	return Semver{
		Major:      major,
		Minor:      minor,
		Patch:      patch,
		Prerelease: prerelease,
		Build:      build,
	}, nil
}

// IsPrerelease 返回当前版本是否为预发布版本。
func (v Semver) IsPrerelease() bool {
	return v.Prerelease != ""
}

// Canonical 返回规范化的版本串（含 v 前缀与可选 prerelease，不含 build 元数据）。
func (v Semver) Canonical() string {
	base := fmt.Sprintf("v%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.Prerelease != "" {
		return base + "-" + v.Prerelease
	}
	return base
}

// Compare 按 SemVer 2.0.0 优先级规则比较 v 与 other（返回 -1、0 或 1）。
func (v Semver) Compare(other Semver) int {
	if c := cmpInt(v.Major, other.Major); c != 0 {
		return c
	}
	if c := cmpInt(v.Minor, other.Minor); c != 0 {
		return c
	}
	if c := cmpInt(v.Patch, other.Patch); c != 0 {
		return c
	}

	switch {
	case v.Prerelease == "" && other.Prerelease == "":
		return 0
	case v.Prerelease == "":
		return 1
	case other.Prerelease == "":
		return -1
	default:
		return comparePrerelease(v.Prerelease, other.Prerelease)
	}
}

// CompareSemver 解析并比较两个版本字符串；任一非合法 SemVer 返回 (0, false)。
func CompareSemver(a, b string) (int, bool) {
	va, err := ParseSemver(a)
	if err != nil {
		return 0, false
	}
	vb, err := ParseSemver(b)
	if err != nil {
		return 0, false
	}
	return va.Compare(vb), true
}

// IsNewer 判断 candidate 是否严格高于 current（两者任一非法或 current 为 dev 时返回 false）。
func IsNewer(candidate, current string) bool {
	if IsDev(current) {
		return false
	}
	cmp, ok := CompareSemver(candidate, current)
	return ok && cmp > 0
}

func parseCoreNumber(part string) (int, error) {
	if part == "" || !isDigits(part) {
		return 0, fmt.Errorf("必须为非负整数")
	}
	if len(part) > 1 && part[0] == '0' {
		return 0, fmt.Errorf("不允许前导零")
	}
	n, err := strconv.Atoi(part)
	if err != nil {
		return 0, err
	}
	return n, nil
}

func validateIdentifiers(raw string, disallowNumericLeadingZero bool) error {
	if raw == "" {
		return fmt.Errorf("不能为空")
	}
	segments := strings.Split(raw, ".")
	for _, seg := range segments {
		if seg == "" {
			return fmt.Errorf("存在空标识符")
		}
		for i := 0; i < len(seg); i++ {
			c := seg[i]
			if !((c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '-') {
				return fmt.Errorf("包含非法字符 %q", c)
			}
		}
		if disallowNumericLeadingZero && isDigits(seg) && len(seg) > 1 && seg[0] == '0' {
			return fmt.Errorf("纯数字预发布标识不允许前导零")
		}
	}
	return nil
}

func comparePrerelease(a, b string) int {
	pa := strings.Split(a, ".")
	pb := strings.Split(b, ".")
	limit := len(pa)
	if len(pb) < limit {
		limit = len(pb)
	}
	for i := 0; i < limit; i++ {
		if pa[i] == pb[i] {
			continue
		}
		aNum := isDigits(pa[i])
		bNum := isDigits(pb[i])
		switch {
		case aNum && bNum:
			if c := cmpNumericString(pa[i], pb[i]); c != 0 {
				return c
			}
		case aNum && !bNum:
			return -1
		case !aNum && bNum:
			return 1
		default:
			if pa[i] < pb[i] {
				return -1
			}
			return 1
		}
	}
	return cmpInt(len(pa), len(pb))
}

func cmpNumericString(a, b string) int {
	if len(a) != len(b) {
		return cmpInt(len(a), len(b))
	}
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func cmpInt(a, b int) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}
