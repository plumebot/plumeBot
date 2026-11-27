package version

import (
	"runtime"
	"strings"
	"testing"
)

func TestCurrentAndBuildInfoString(t *testing.T) {
	origVer, origCommit, origTime := Version, Commit, BuildTime
	t.Cleanup(func() {
		Version, Commit, BuildTime = origVer, origCommit, origTime
	})

	Version = ""
	Commit = ""
	BuildTime = ""

	info := Current()
	if info.Version != DevVersion {
		t.Fatalf("空 Version 应兜底为 %q，实际 %q", DevVersion, info.Version)
	}
	if info.OS != runtime.GOOS || info.Arch != runtime.GOARCH {
		t.Fatalf("平台信息不匹配: %s/%s", info.OS, info.Arch)
	}
	if got := info.String(); !strings.Contains(got, "PlumeBot dev (commit=unknown, built=unknown,") {
		t.Fatalf("默认输出格式不符: %q", got)
	}

	Version = "v0.2.0"
	Commit = "abc1234"
	BuildTime = "2026-11-26T12:00:00Z"
	info = Current()
	wantPrefix := "PlumeBot v0.2.0 (commit=abc1234, built=2026-11-26T12:00:00Z, "
	if got := info.String(); !strings.HasPrefix(got, wantPrefix) {
		t.Fatalf("String() = %q，期望前缀 %q", got, wantPrefix)
	}
}

func TestIsDev(t *testing.T) {
	for _, tc := range []struct {
		v    string
		want bool
	}{
		{"", true},
		{"   ", true},
		{"dev", true},
		{"v0.1.0", false},
		{"0.1.0", false},
	} {
		if got := IsDev(tc.v); got != tc.want {
			t.Errorf("IsDev(%q) = %v，期望 %v", tc.v, got, tc.want)
		}
	}
}

func TestParseSemver(t *testing.T) {
	valid := []struct {
		raw        string
		wantCanon  string
		wantPre    bool
		wantBuild  string
	}{
		{"v0.1.0", "v0.1.0", false, ""},
		{"0.1.0", "v0.1.0", false, ""},
		{"v1.2.3-rc.1", "v1.2.3-rc.1", true, ""},
		{"v1.2.3-beta.11+exp.sha.5114f85", "v1.2.3-beta.11", true, "exp.sha.5114f85"},
		{"v0.0.0+20261126", "v0.0.0", false, "20261126"},
	}
	for _, tc := range valid {
		sv, err := ParseSemver(tc.raw)
		if err != nil {
			t.Fatalf("ParseSemver(%q) 意外失败: %v", tc.raw, err)
		}
		if sv.Canonical() != tc.wantCanon {
			t.Errorf("ParseSemver(%q).Canonical() = %q，期望 %q", tc.raw, sv.Canonical(), tc.wantCanon)
		}
		if sv.IsPrerelease() != tc.wantPre {
			t.Errorf("ParseSemver(%q).IsPrerelease() = %v，期望 %v", tc.raw, sv.IsPrerelease(), tc.wantPre)
		}
		if sv.Build != tc.wantBuild {
			t.Errorf("ParseSemver(%q).Build = %q，期望 %q", tc.raw, sv.Build, tc.wantBuild)
		}
	}

	invalid := []string{
		"",
		"dev",
		"v",
		"vv1.0.0",
		"V1.0.0",
		"v1.2",
		"v1.2.3.4",
		"v01.2.3",
		"v1.02.3",
		"v1.2.03",
		"v-1.2.3",
		"v1.2.3-",
		"v1.2.3-01",
		"v1.2.3-a..b",
		"v1.2.3+",
		"v1.2.3+a..b",
		"v1.2.3-rc_1",
	}
	for _, raw := range invalid {
		if sv, err := ParseSemver(raw); err == nil {
			t.Errorf("ParseSemver(%q) 应报错，实际返回 %+v", raw, sv)
		}
	}
}

func TestCompareSemverAndIsNewer(t *testing.T) {
	cases := []struct {
		a, b   string
		want   int
		wantOK bool
	}{
		{"v0.2.0", "v0.1.9", 1, true},
		{"0.2.0", "v0.2.0", 0, true},
		{"v0.1.0", "v0.2.0", -1, true},
		{"v1.0.0", "v1.0.0-rc.1", 1, true},
		{"v1.0.0-rc.1", "v1.0.0", -1, true},
		{"v1.0.0-beta.11", "v1.0.0-beta.2", 1, true},
		{"v1.0.0-1", "v1.0.0-alpha", -1, true},
		{"v1.0.0-alpha", "v1.0.0-alpha.1", -1, true},
		{"v1.0.0+build.1", "v1.0.0+build.2", 0, true},
		{"dev", "v0.1.0", 0, false},
		{"v0.1.0", "bad", 0, false},
	}
	for _, tc := range cases {
		got, ok := CompareSemver(tc.a, tc.b)
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("CompareSemver(%q, %q) = (%d, %v)，期望 (%d, %v)", tc.a, tc.b, got, ok, tc.want, tc.wantOK)
		}
	}

	newerCases := []struct {
		candidate string
		current   string
		want      bool
	}{
		{"v0.2.0", "v0.1.0", true},
		{"v0.2.0", "v0.2.0", false},
		{"v0.1.0", "v0.2.0", false},
		{"v1.0.0", "v1.0.0-rc.1", true},
		{"v0.2.0", "dev", false},
		{"v0.2.0", "", false},
		{"invalid", "v0.1.0", false},
	}
	for _, tc := range newerCases {
		if got := IsNewer(tc.candidate, tc.current); got != tc.want {
			t.Errorf("IsNewer(%q, %q) = %v，期望 %v", tc.candidate, tc.current, got, tc.want)
		}
	}
}
