package updater

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/config"
)

func TestRedactURL(t *testing.T) {
	got := RedactURL("http://alice:super-secret@127.0.0.1:7890")
	if strings.Contains(got, "super-secret") {
		t.Fatalf("脱敏后不应包含密码明文: %q", got)
	}
	if !strings.Contains(got, "127.0.0.1:7890") {
		t.Fatalf("脱敏后应保留主机端口: %q", got)
	}
}

func TestFetchReleasesGitHubAPI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/plumebot/plumeBot/releases" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"tag_name":   "v0.2.0",
				"name":       "v0.2.0",
				"body":       "release notes",
				"prerelease": false,
				"draft":      false,
				"assets": []map[string]any{
					{"name": "plumebot_v0.2.0_linux_amd64.tar.gz", "size": 123, "browser_download_url": "https://example.invalid/linux_amd64.tar.gz"},
					{"name": "plumebot_v0.2.0_windows_amd64.zip", "size": 456, "browser_download_url": "https://example.invalid/windows_amd64.zip"},
					{"name": "checksums.txt", "size": 80, "browser_download_url": "https://example.invalid/checksums.txt"},
				},
			},
		})
	}))
	defer srv.Close()

	u, err := New(Config{
		APIBaseURL:     srv.URL,
		ExecutablePath: filepath.Join(t.TempDir(), "bot.exe"),
	})
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}

	releases, source, err := u.FetchReleases(context.Background())
	if err != nil {
		t.Fatalf("FetchReleases 失败: %v", err)
	}
	if source != entity.ReleaseSourceGitHubAPI {
		t.Fatalf("source = %q，期望 %q", source, entity.ReleaseSourceGitHubAPI)
	}
	if len(releases) != 1 || releases[0].Tag != "v0.2.0" {
		t.Fatalf("releases 解析不符: %+v", releases)
	}
	if releases[0].Assets[0].OS != "linux" || releases[0].Assets[0].Arch != "amd64" {
		t.Fatalf("linux 资产平台解析错误: %+v", releases[0].Assets[0])
	}
	if releases[0].Assets[1].OS != "windows" || releases[0].Assets[1].Arch != "amd64" {
		t.Fatalf("windows 资产平台解析错误: %+v", releases[0].Assets[1])
	}
}

func TestFetchReleasesFallbackMirror(t *testing.T) {
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "rate limited", http.StatusForbidden)
	}))
	defer apiSrv.Close()

	var webBase string
	mirrorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/releases/latest"):
			w.Header().Set("Location", webBase+"/plumebot/plumeBot/releases/tag/v0.3.0")
			w.WriteHeader(http.StatusFound)
		case strings.HasSuffix(r.URL.Path, "/releases/download/v0.3.0/manifest.json"):
			_ = json.NewEncoder(w).Encode(manifestDTO{
				TagName: "v0.3.0",
				Body:    "mirror notes",
				Assets: []manifestAssetDTO{
					{
						Name:               "plumebot_v0.3.0_windows_amd64.zip",
						OS:                 "windows",
						Arch:               "amd64",
						Size:               2048,
						SHA256:             "abc123",
						BrowserDownloadURL: webBase + "/plumebot/plumeBot/releases/download/v0.3.0/plumebot_v0.3.0_windows_amd64.zip",
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer mirrorSrv.Close()
	webBase = "https://github.example.invalid"

	u, err := New(Config{
		APIBaseURL:     apiSrv.URL,
		WebBaseURL:     webBase,
		Mirrors:        []string{mirrorSrv.URL + "/"},
		ExecutablePath: filepath.Join(t.TempDir(), "bot.exe"),
	})
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}

	releases, source, err := u.FetchReleases(context.Background())
	if err != nil {
		t.Fatalf("镜像兜底应成功: %v", err)
	}
	if source != entity.ReleaseSourceMirror {
		t.Fatalf("source = %q，期望 %q", source, entity.ReleaseSourceMirror)
	}
	if len(releases) != 1 || releases[0].Tag != "v0.3.0" || len(releases[0].Assets) != 1 || releases[0].Assets[0].SHA256 != "abc123" {
		t.Fatalf("镜像返回清单不符: %+v", releases)
	}
}

func TestDownloadArchiveMirrorFallbackAndChecksums(t *testing.T) {
	payload := buildTestZipBytes(t, "plumebot.exe", []byte("binary-payload"))
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	// 主站返回 502，镜像返回正常 checksums.txt 与压缩包。
	directSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad gateway", http.StatusBadGateway)
	}))
	defer directSrv.Close()

	mirrorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/checksums.txt"):
			fmt.Fprintf(w, "%s  plumebot_v0.2.0_windows_amd64.zip\n", hexSum)
		case strings.HasSuffix(r.URL.Path, "/plumebot_v0.2.0_windows_amd64.zip"):
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mirrorSrv.Close()

	exePath := filepath.Join(t.TempDir(), "bot.exe")
	u, err := New(Config{
		WebBaseURL:     directSrv.URL,
		Mirrors:        []string{mirrorSrv.URL},
		ExecutablePath: exePath,
	})
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}

	var lastDownloaded int64
	archivePath, gotSHA, err := u.DownloadArchive(context.Background(), "v0.2.0", entity.ReleaseAsset{
		Name:        "plumebot_v0.2.0_windows_amd64.zip",
		Size:        int64(len(payload)),
		DownloadURL: directSrv.URL + "/plumebot/plumeBot/releases/download/v0.2.0/plumebot_v0.2.0_windows_amd64.zip",
	}, func(downloaded, total int64) {
		lastDownloaded = downloaded
	})
	if err != nil {
		t.Fatalf("镜像回退下载失败: %v", err)
	}
	defer os.Remove(archivePath)

	if gotSHA != hexSum {
		t.Fatalf("SHA256 = %q，期望 %q", gotSHA, hexSum)
	}
	if lastDownloaded != int64(len(payload)) {
		t.Fatalf("进度回调最终字节 = %d，期望 %d", lastDownloaded, len(payload))
	}
}

func TestVerifyAndExtractZipTarGzAndSecurity(t *testing.T) {
	exeDir := t.TempDir()
	u, err := New(Config{
		ExecutablePath: filepath.Join(exeDir, "bot.exe"),
		MaxBinaryBytes: 32,
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("正常zip解压", func(t *testing.T) {
		payload := buildTestZipBytes(t, "plumebot.exe", []byte("ok-win"))
		arcPath, hexSum := writeTempArchive(t, exeDir, "ok.zip", payload)
		staged, err := u.VerifyAndExtract(arcPath, "plumebot_v0.2.0_windows_amd64.zip", hexSum)
		if err != nil {
			t.Fatalf("zip 解压失败: %v", err)
		}
		defer os.Remove(staged)
		b, _ := os.ReadFile(staged)
		if string(b) != "ok-win" {
			t.Fatalf("解压内容不符: %q", string(b))
		}
		if _, err := os.Stat(arcPath); !os.IsNotExist(err) {
			t.Fatal("VerifyAndExtract 后应清理临时压缩包")
		}
	})

	t.Run("正常tar.gz解压", func(t *testing.T) {
		payload := buildTestTarGzBytes(t, "plumebot", []byte("ok-linux"))
		arcPath, hexSum := writeTempArchive(t, exeDir, "ok.tar.gz", payload)
		staged, err := u.VerifyAndExtract(arcPath, "plumebot_v0.2.0_linux_amd64.tar.gz", hexSum)
		if err != nil {
			t.Fatalf("tar.gz 解压失败: %v", err)
		}
		defer os.Remove(staged)
		b, _ := os.ReadFile(staged)
		if string(b) != "ok-linux" {
			t.Fatalf("解压内容不符: %q", string(b))
		}
	})

	t.Run("SHA256不匹配拒绝", func(t *testing.T) {
		payload := buildTestZipBytes(t, "plumebot.exe", []byte("ok"))
		arcPath, _ := writeTempArchive(t, exeDir, "badsha.zip", payload)
		_, err := u.VerifyAndExtract(arcPath, "plumebot_v0.2.0_windows_amd64.zip", strings.Repeat("0", 64))
		if !errors.Is(err, entity.ErrChecksumMismatch) {
			t.Fatalf("期望 ErrChecksumMismatch，实际 %v", err)
		}
	})

	t.Run("ZipSlip路径穿越拒绝", func(t *testing.T) {
		payload := buildTestZipBytes(t, "../evil/plumebot.exe", []byte("evil"))
		arcPath, hexSum := writeTempArchive(t, exeDir, "slip.zip", payload)
		if _, err := u.VerifyAndExtract(arcPath, "plumebot_v0.2.0_windows_amd64.zip", hexSum); err == nil {
			t.Fatal("Zip Slip 条目应被拒绝")
		}
	})

	t.Run("超过解压体积上限拒绝", func(t *testing.T) {
		payload := buildTestZipBytes(t, "plumebot.exe", bytes.Repeat([]byte("a"), 64))
		arcPath, hexSum := writeTempArchive(t, exeDir, "big.zip", payload)
		if _, err := u.VerifyAndExtract(arcPath, "plumebot_v0.2.0_windows_amd64.zip", hexSum); err == nil {
			t.Fatal("超过 MaxBinaryBytes 应被拒绝")
		}
		if _, err := os.Stat(u.exePath + ".new"); !os.IsNotExist(err) {
			t.Fatal("超限失败后应清理 .new 暂存文件")
		}
	})
}

func TestApplyBinaryReplaceAndPendingMarker(t *testing.T) {
	t.Run("Unix直接覆盖", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, "bot-linux")
		staged := filepath.Join(dir, "bot-linux.new")
		_ = os.WriteFile(exe, []byte("old"), 0o755)
		_ = os.WriteFile(staged, []byte("new"), 0o755)

		if err := applyBinaryReplace(exe, staged, false, os.Rename); err != nil {
			t.Fatalf("Unix 替换失败: %v", err)
		}
		got, _ := os.ReadFile(exe)
		if string(got) != "new" {
			t.Fatalf("替换后内容 = %q，期望 new", string(got))
		}
	})

	t.Run("Windows两步替换与失败回滚", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, "bot.exe")
		staged := filepath.Join(dir, "bot.exe.new")
		_ = os.WriteFile(exe, []byte("old-win"), 0o644)
		_ = os.WriteFile(staged, []byte("new-win"), 0o644)

		if err := applyBinaryReplace(exe, staged, true, os.Rename); err != nil {
			t.Fatalf("Windows 两步替换失败: %v", err)
		}
		got, _ := os.ReadFile(exe)
		if string(got) != "new-win" {
			t.Fatalf("替换后内容 = %q，期望 new-win", string(got))
		}
		if oldBytes, err := os.ReadFile(exe + ".old"); err != nil || string(oldBytes) != "old-win" {
			t.Fatalf(".old 备份异常: err=%v bytes=%q", err, string(oldBytes))
		}

		// 模拟第二步重命名失败 → 自动把 .old 回滚为原 exe。
		_ = os.WriteFile(staged, []byte("bad-new"), 0o644)
		failSecond := func(src, dst string) error {
			if src == staged {
				return errors.New("simulated move failure")
			}
			return os.Rename(src, dst)
		}
		if err := applyBinaryReplace(exe, staged, true, failSecond); err == nil {
			t.Fatal("第二步失败应返回错误")
		}
		restored, _ := os.ReadFile(exe)
		if string(restored) != "new-win" {
			t.Fatalf("失败后应回滚旧文件内容，实际 %q", string(restored))
		}
	})

	t.Run("Apply写入更新标记", func(t *testing.T) {
		dir := t.TempDir()
		dataDir := filepath.Join(dir, "data")
		exe := filepath.Join(dir, "bot")
		staged := filepath.Join(dir, "bot.new")
		_ = os.WriteFile(exe, []byte("v1"), 0o755)
		_ = os.WriteFile(staged, []byte("v2"), 0o755)

		u, err := New(Config{
			ExecutablePath: exe,
			DataDir:        dataDir,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := u.CheckWritable(); err != nil {
			t.Fatalf("CheckWritable 失败: %v", err)
		}
		if err := u.Apply(staged, "v0.1.0", "v0.2.0"); err != nil {
			t.Fatalf("Apply 失败: %v", err)
		}
		if _, err := os.Stat(config.UpdatePendingPath(dataDir)); err != nil {
			t.Fatalf("Apply 后应写入更新标记: %v", err)
		}
	})
}

func buildTestZipBytes(t *testing.T, entryName string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create(entryName)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildTestTarGzBytes(t *testing.T, entryName string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	if err := tw.WriteHeader(&tar.Header{
		Name: entryName,
		Mode: 0o755,
		Size: int64(len(content)),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func writeTempArchive(t *testing.T, dir, name string, data []byte) (string, string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return p, hex.EncodeToString(sum[:])
}
