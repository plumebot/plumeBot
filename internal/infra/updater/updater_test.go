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
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"plumebot/internal/domain"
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
		payload := buildTestZipEntries(t, map[string][]byte{
			"plumebot.exe":       []byte("ok-win"),
			"web/index.html":     []byte("<html>ok</html>"),
			"web/assets/app.js":  []byte("console.log(1)"),
			"config.yaml":        []byte("should-be-ignored"),
		})
		arcPath, hexSum := writeTempArchive(t, exeDir, "ok.zip", payload)
		staged, err := u.VerifyAndExtract(arcPath, "plumebot_v0.2.0_windows_amd64.zip", hexSum)
		if err != nil {
			t.Fatalf("zip 解压失败: %v", err)
		}
		defer os.Remove(staged.BinaryPath)
		defer os.RemoveAll(staged.WebDirPath)
		b, _ := os.ReadFile(staged.BinaryPath)
		if string(b) != "ok-win" {
			t.Fatalf("解压二进制内容不符: %q", string(b))
		}
		if wb, err := os.ReadFile(filepath.Join(staged.WebDirPath, "assets", "app.js")); err != nil || string(wb) != "console.log(1)" {
			t.Fatalf("解压前端子目录文件不符: err=%v content=%q", err, string(wb))
		}
		if _, err := os.Stat(filepath.Join(exeDir, "config.yaml")); !os.IsNotExist(err) {
			t.Fatal("非白名单条目 config.yaml 不应写入目标目录")
		}
		if _, err := os.Stat(arcPath); !os.IsNotExist(err) {
			t.Fatal("VerifyAndExtract 后应清理临时压缩包")
		}
	})

	t.Run("正常tar.gz解压", func(t *testing.T) {
		payload := buildTestTarGzEntries(t, map[string][]byte{
			"plumebot":          []byte("ok-linux"),
			"web/index.html":    []byte("<html>ok</html>"),
			"web/assets/app.js": []byte("console.log(2)"),
		})
		arcPath, hexSum := writeTempArchive(t, exeDir, "ok.tar.gz", payload)
		staged, err := u.VerifyAndExtract(arcPath, "plumebot_v0.2.0_linux_amd64.tar.gz", hexSum)
		if err != nil {
			t.Fatalf("tar.gz 解压失败: %v", err)
		}
		defer os.Remove(staged.BinaryPath)
		defer os.RemoveAll(staged.WebDirPath)
		b, _ := os.ReadFile(staged.BinaryPath)
		if string(b) != "ok-linux" {
			t.Fatalf("解压内容不符: %q", string(b))
		}
		if wb, err := os.ReadFile(filepath.Join(staged.WebDirPath, "index.html")); err != nil || string(wb) != "<html>ok</html>" {
			t.Fatalf("解压前端 index.html 不符: err=%v content=%q", err, string(wb))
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

	t.Run("缺少web/index.html拒绝并清理暂存", func(t *testing.T) {
		payload := buildTestZipEntries(t, map[string][]byte{
			"plumebot.exe":      []byte("ok-win"),
			"web/assets/app.js": []byte("console.log(1)"),
		})
		arcPath, hexSum := writeTempArchive(t, exeDir, "no-index.zip", payload)
		if _, err := u.VerifyAndExtract(arcPath, "plumebot_v0.2.0_windows_amd64.zip", hexSum); err == nil {
			t.Fatal("缺少 web/index.html 应被拒绝")
		}
		if _, err := os.Stat(u.exePath + ".new"); !os.IsNotExist(err) {
			t.Fatal("失败后应清理 .new 二进制")
		}
		if _, err := os.Stat(u.stagedWebDirPath()); !os.IsNotExist(err) {
			t.Fatal("失败后应清理 .web.new 暂存目录")
		}
	})

	t.Run("超过前端文件数或总大小上限拒绝", func(t *testing.T) {
		uSmall, err := New(Config{
			ExecutablePath:   filepath.Join(exeDir, "bot-small.exe"),
			MaxBinaryBytes:   32,
			MaxWebTotalBytes: 20,
			MaxWebFiles:      2,
		})
		if err != nil {
			t.Fatal(err)
		}
		payloadMany := buildTestZipEntries(t, map[string][]byte{
			"plumebot.exe":    []byte("ok"),
			"web/index.html":  []byte("1"),
			"web/a.js":        []byte("2"),
			"web/b.js":        []byte("3"),
		})
		arcPath, hexSum := writeTempArchive(t, exeDir, "many.zip", payloadMany)
		if _, err := uSmall.VerifyAndExtract(arcPath, "plumebot_v0.2.0_windows_amd64.zip", hexSum); err == nil {
			t.Fatal("超过 MaxWebFiles 应被拒绝")
		}

		payloadLarge := buildTestZipEntries(t, map[string][]byte{
			"plumebot.exe":   []byte("ok"),
			"web/index.html": bytes.Repeat([]byte("x"), 25),
		})
		arcPath2, hexSum2 := writeTempArchive(t, exeDir, "largeweb.zip", payloadLarge)
		if _, err := uSmall.VerifyAndExtract(arcPath2, "plumebot_v0.2.0_windows_amd64.zip", hexSum2); err == nil {
			t.Fatal("超过 MaxWebTotalBytes 应被拒绝")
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

	t.Run("二进制替换失败时联动回滚前端目录", func(t *testing.T) {
		dir := t.TempDir()
		exe := filepath.Join(dir, "bot.exe")
		stagedBin := filepath.Join(dir, "bot.exe.new")
		webDir := filepath.Join(dir, "web")
		stagedWeb := filepath.Join(dir, ".web.new")
		_ = os.WriteFile(exe, []byte("old-bin"), 0o644)
		_ = os.WriteFile(stagedBin, []byte("new-bin"), 0o644)
		_ = os.MkdirAll(webDir, 0o755)
		_ = os.MkdirAll(stagedWeb, 0o755)
		_ = os.WriteFile(filepath.Join(webDir, "index.html"), []byte("old-web"), 0o644)
		_ = os.WriteFile(filepath.Join(stagedWeb, "index.html"), []byte("new-web"), 0o644)

		failBin := func(src, dst string) error {
			if src == stagedBin {
				return errors.New("simulated binary move failure")
			}
			return os.Rename(src, dst)
		}
		err := applyUpdateFiles(exe, webDir, entity.StagedUpdate{BinaryPath: stagedBin, WebDirPath: stagedWeb}, true, failBin)
		if err == nil {
			t.Fatal("二进制替换失败应返回错误")
		}
		if gotBin, _ := os.ReadFile(exe); string(gotBin) != "old-bin" {
			t.Fatalf("二进制应回滚为 old-bin, 实际 %q", string(gotBin))
		}
		if gotWeb, _ := os.ReadFile(filepath.Join(webDir, "index.html")); string(gotWeb) != "old-web" {
			t.Fatalf("前端目录应联动回滚为 old-web, 实际 %q", string(gotWeb))
		}
	})

	t.Run("Apply双资产替换并写入更新标记", func(t *testing.T) {
		dir := t.TempDir()
		dataDir := filepath.Join(dir, "data")
		exe := filepath.Join(dir, "bot")
		stagedBin := filepath.Join(dir, "bot.new")
		webDir := filepath.Join(dir, "web")
		stagedWeb := filepath.Join(dir, ".web.new")
		_ = os.WriteFile(exe, []byte("v1"), 0o755)
		_ = os.WriteFile(stagedBin, []byte("v2"), 0o755)
		_ = os.MkdirAll(webDir, 0o755)
		_ = os.MkdirAll(stagedWeb, 0o755)
		_ = os.WriteFile(filepath.Join(webDir, "index.html"), []byte("web-v1"), 0o644)
		_ = os.WriteFile(filepath.Join(stagedWeb, "index.html"), []byte("web-v2"), 0o644)

		u, err := New(Config{
			ExecutablePath: exe,
			DataDir:        dataDir,
			WebDir:         webDir,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := u.CheckWritable(); err != nil {
			t.Fatalf("CheckWritable 失败: %v", err)
		}
		if err := u.Apply(entity.StagedUpdate{BinaryPath: stagedBin, WebDirPath: stagedWeb}, "v0.1.0", "v0.2.0"); err != nil {
			t.Fatalf("Apply 失败: %v", err)
		}
		if gotWeb, _ := os.ReadFile(filepath.Join(webDir, "index.html")); string(gotWeb) != "web-v2" {
			t.Fatalf("Apply 后前端应更新为 web-v2, 实际 %q", string(gotWeb))
		}
		if _, err := os.Stat(config.UpdatePendingPath(dataDir)); err != nil {
			t.Fatalf("Apply 后应写入更新标记: %v", err)
		}
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestDownloadArchiveStalledDirectFallsBackToMirror(t *testing.T) {
	payload := buildTestZipBytes(t, "plumebot.exe", []byte("mirror-ok"))
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	directURL := "https://github.example.invalid/plumebot/plumeBot/releases/download/v0.2.0/plumebot_v0.2.0_windows_amd64.zip"
	mirrorPrefix := "https://mirror.example.invalid/"

	u, err := New(Config{
		WebBaseURL:        "https://github.example.invalid",
		Mirrors:           []string{mirrorPrefix},
		ExecutablePath:    filepath.Join(t.TempDir(), "bot.exe"),
		StreamIdleTimeout: 40 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	var directHits, mirrorHits int
	u.dlClient = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.String() {
			case directURL:
				directHits++
				pr, pw := io.Pipe()
				go func() {
					_, _ = pw.Write([]byte("partial-"))
					<-req.Context().Done()
					_ = pw.CloseWithError(req.Context().Err())
				}()
				return &http.Response{
					StatusCode:    http.StatusOK,
					ContentLength: int64(len(payload)),
					Body:          pr,
					Header:        make(http.Header),
				}, nil
			case mirrorPrefix + directURL:
				mirrorHits++
				return &http.Response{
					StatusCode:    http.StatusOK,
					ContentLength: int64(len(payload)),
					Body:          io.NopCloser(bytes.NewReader(payload)),
					Header:        make(http.Header),
				}, nil
			default:
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Body:       io.NopCloser(strings.NewReader("not found")),
					Header:     make(http.Header),
				}, nil
			}
		}),
	}

	outerCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	archivePath, gotSHA, err := u.DownloadArchive(outerCtx, "v0.2.0", entity.ReleaseAsset{
		Name:        "plumebot_v0.2.0_windows_amd64.zip",
		Size:        int64(len(payload)),
		SHA256:      hexSum,
		DownloadURL: directURL,
	}, nil)
	if err != nil {
		t.Fatalf("直连僵死后应回退镜像成功: %v", err)
	}
	defer os.Remove(archivePath)

	if outerCtx.Err() != nil {
		t.Fatalf("外层 ctx 不应被单次空闲超时取消: %v", outerCtx.Err())
	}
	if directHits != 1 || mirrorHits != 1 {
		t.Fatalf("请求次数异常: direct=%d mirror=%d", directHits, mirrorHits)
	}
	if gotSHA != hexSum {
		t.Fatalf("SHA256 = %q, want %q", gotSHA, hexSum)
	}
	gotBytes, err := os.ReadFile(archivePath)
	if err != nil || !bytes.Equal(gotBytes, payload) {
		t.Fatalf("镜像下载内容不符: err=%v len=%d", err, len(gotBytes))
	}
}

func TestFetchReleaseByTagMirrorFallback(t *testing.T) {
	u, err := New(Config{
		WebBaseURL:     "https://github.example.invalid",
		Mirrors:        []string{"https://mirror.example.invalid/"},
		ExecutablePath: filepath.Join(t.TempDir(), "bot.exe"),
	})
	if err != nil {
		t.Fatal(err)
	}

	u.apiClient = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			urlStr := req.URL.String()
			if !strings.HasPrefix(urlStr, "https://mirror.example.invalid/") {
				return &http.Response{
					StatusCode: http.StatusBadGateway,
					Body:       io.NopCloser(strings.NewReader("bad gateway")),
					Header:     make(http.Header),
				}, nil
			}
			switch {
			case strings.HasSuffix(urlStr, "/releases/download/v0.2.0/manifest.json"):
				body, _ := json.Marshal(manifestDTO{
					TagName: "v0.2.0",
					Body:    "older target",
					Assets: []manifestAssetDTO{{
						Name:   "plumebot_v0.2.0_windows_amd64.zip",
						OS:     "windows",
						Arch:   "amd64",
						Size:   100,
						SHA256: "sha-v020",
					}},
				})
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header)}, nil
			case strings.HasSuffix(urlStr, "/releases/download/v0.4.0-rc.1/manifest.json"):
				body, _ := json.Marshal(manifestDTO{
					TagName:    "v0.4.0-rc.1",
					Prerelease: true,
					Body:       "rc notes",
					Assets: []manifestAssetDTO{{
						Name:   "plumebot_v0.4.0-rc.1_windows_amd64.zip",
						OS:     "windows",
						Arch:   "amd64",
						Size:   200,
						SHA256: "sha-rc1",
					}},
				})
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header)}, nil
			case strings.HasSuffix(urlStr, "/releases/download/v0.9.9/manifest.json"):
				body, _ := json.Marshal(manifestDTO{TagName: "v0.1.0"})
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header)}, nil
			default:
				return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader("not found")), Header: make(http.Header)}, nil
			}
		}),
	}

	rel, source, err := u.FetchReleaseByTag(context.Background(), "v0.2.0")
	if err != nil {
		t.Fatalf("FetchReleaseByTag(v0.2.0) 失败: %v", err)
	}
	if source != entity.ReleaseSourceMirror || rel.Tag != "v0.2.0" || len(rel.Assets) != 1 || rel.Assets[0].SHA256 != "sha-v020" {
		t.Fatalf("v0.2.0 解析不符: source=%q rel=%+v", source, rel)
	}

	rcRel, source, err := u.FetchReleaseByTag(context.Background(), "v0.4.0-rc.1")
	if err != nil {
		t.Fatalf("FetchReleaseByTag(v0.4.0-rc.1) 失败: %v", err)
	}
	if source != entity.ReleaseSourceMirror || !rcRel.Prerelease || rcRel.Assets[0].SHA256 != "sha-rc1" {
		t.Fatalf("v0.4.0-rc.1 解析不符: source=%q rel=%+v", source, rcRel)
	}

	if _, _, err := u.FetchReleaseByTag(context.Background(), "v0.9.9"); !errors.Is(err, entity.ErrUpstreamUnavailable) {
		t.Fatalf("tag_name 被篡改应拒绝并报 ErrUpstreamUnavailable，实际 %v", err)
	}
}

func TestBuiltinProxyToggleRouting(t *testing.T) {
	payload := buildTestZipBytes(t, "plumebot.exe", []byte("proxy-routing-payload"))
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	t.Run("开启代理优先命中内置加速前缀且失败自动回退直连", func(t *testing.T) {
		var (
			proxyFail  bool
			proxyHits  int
			directHits int
			apiHits    int
		)

		var directWebURL string
		directAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			apiHits++
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"tag_name": "v0.2.0",
					"name":     "v0.2.0",
					"body":     "direct api notes",
					"assets": []map[string]any{
						{
							"name":                 "plumebot_v0.2.0_windows_amd64.zip",
							"size":                 len(payload),
							"browser_download_url": directWebURL + "/plumebot/plumeBot/releases/download/v0.2.0/plumebot_v0.2.0_windows_amd64.zip",
						},
					},
				},
			})
		}))
		defer directAPI.Close()

		directWeb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			directHits++
			switch {
			case strings.HasSuffix(r.URL.Path, "/manifest.json"):
				_ = json.NewEncoder(w).Encode(manifestDTO{
					TagName: "v0.2.0",
					Body:    "direct manifest",
					Assets: []manifestAssetDTO{{
						Name:               "plumebot_v0.2.0_windows_amd64.zip",
						OS:                 "windows",
						Arch:               "amd64",
						Size:               int64(len(payload)),
						SHA256:             hexSum,
						BrowserDownloadURL: directWebURL + "/plumebot/plumeBot/releases/download/v0.2.0/plumebot_v0.2.0_windows_amd64.zip",
					}},
				})
			case strings.HasSuffix(r.URL.Path, "/plumebot_v0.2.0_windows_amd64.zip"):
				_, _ = w.Write(payload)
			default:
				http.NotFound(w, r)
			}
		}))
		defer directWeb.Close()
		directWebURL = directWeb.URL

		proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			proxyHits++
			if proxyFail {
				http.Error(w, "bad gateway", http.StatusBadGateway)
				return
			}
			switch {
			case strings.HasSuffix(r.URL.Path, "/releases/latest"):
				w.Header().Set("Location", directWebURL+"/plumebot/plumeBot/releases/tag/v0.2.0")
				w.WriteHeader(http.StatusFound)
			case strings.HasSuffix(r.URL.Path, "/manifest.json"):
				_ = json.NewEncoder(w).Encode(manifestDTO{
					TagName: "v0.2.0",
					Body:    "proxy manifest",
					Assets: []manifestAssetDTO{{
						Name:               "plumebot_v0.2.0_windows_amd64.zip",
						OS:                 "windows",
						Arch:               "amd64",
						Size:               int64(len(payload)),
						SHA256:             hexSum,
						BrowserDownloadURL: directWebURL + "/plumebot/plumeBot/releases/download/v0.2.0/plumebot_v0.2.0_windows_amd64.zip",
					}},
				})
			case strings.HasSuffix(r.URL.Path, "/plumebot_v0.2.0_windows_amd64.zip"):
				_, _ = w.Write(payload)
			default:
				http.NotFound(w, r)
			}
		}))
		defer proxySrv.Close()

		u, err := New(Config{
			APIBaseURL:         directAPI.URL,
			WebBaseURL:         directWebURL,
			BuiltinProxyPrefix: proxySrv.URL,
			ExecutablePath:     filepath.Join(t.TempDir(), "bot.exe"),
		})
		if err != nil {
			t.Fatalf("New 失败: %v", err)
		}

		proxyCtx := domain.WithUpdateProxy(context.Background(), true)

		// 1. FetchReleases 优先走内置加速前缀，不请求直连 API。
		rels, src, err := u.FetchReleases(proxyCtx)
		if err != nil || src != entity.ReleaseSourceMirror || len(rels) != 1 {
			t.Fatalf("开启代理 FetchReleases 应优先走镜像: src=%q len=%d err=%v", src, len(rels), err)
		}
		if apiHits != 0 || proxyHits == 0 {
			t.Fatalf("开启代理 FetchReleases 不应先命中直连 API: apiHits=%d proxyHits=%d", apiHits, proxyHits)
		}

		// 2. FetchReleaseByTag 优先走内置加速前缀并标记为 mirror。
		relByTag, tagSrc, err := u.FetchReleaseByTag(proxyCtx, "v0.2.0")
		if err != nil || tagSrc != entity.ReleaseSourceMirror || relByTag.Tag != "v0.2.0" {
			t.Fatalf("开启代理 FetchReleaseByTag 应命中镜像: src=%q rel=%+v err=%v", tagSrc, relByTag, err)
		}
		if directHits != 0 {
			t.Fatalf("内置加速可用时 FetchReleaseByTag 不应命中直连: directHits=%d", directHits)
		}

		// 3. DownloadArchive 优先走内置加速前缀。
		arcPath, gotSHA, err := u.DownloadArchive(proxyCtx, "v0.2.0", rels[0].Assets[0], nil)
		if err != nil || gotSHA != hexSum {
			t.Fatalf("开启代理下载失败: sha=%q err=%v", gotSHA, err)
		}
		_ = os.Remove(arcPath)
		if directHits != 0 {
			t.Fatalf("内置加速可用时 DownloadArchive 不应命中直连: directHits=%d", directHits)
		}

		// 4. 内置加速返回 502 时自动回退直连成功。
		proxyFail = true
		relsFB, srcFB, err := u.FetchReleases(proxyCtx)
		if err != nil || srcFB != entity.ReleaseSourceGitHubAPI || len(relsFB) != 1 || apiHits != 1 {
			t.Fatalf("加速失败后 FetchReleases 应回退直连 API: src=%q apiHits=%d err=%v", srcFB, apiHits, err)
		}
		relFB, tagSrcFB, err := u.FetchReleaseByTag(proxyCtx, "v0.2.0")
		if err != nil || tagSrcFB != entity.ReleaseSourceGitHubAPI || relFB.Tag != "v0.2.0" {
			t.Fatalf("加速失败后 FetchReleaseByTag 应回退直连: src=%q err=%v", tagSrcFB, err)
		}
		arcFB, _, err := u.DownloadArchive(proxyCtx, "v0.2.0", relByTag.Assets[0], nil)
		if err != nil {
			t.Fatalf("加速失败后 DownloadArchive 应回退直连: %v", err)
		}
		_ = os.Remove(arcFB)
		if directHits < 2 {
			t.Fatalf("加速失败后应命中直连回退: directHits=%d", directHits)
		}
	})

	t.Run("关闭代理强制纯直连跳过内置前缀与配置代理镜像", func(t *testing.T) {
		var (
			mirrorHits    int
			httpProxyHits int
			apiHits       int
			directHits    int
		)

		var directWebURL string
		directAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			apiHits++
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"tag_name": "v0.2.0",
					"name":     "v0.2.0",
					"assets": []map[string]any{
						{
							"name":                 "plumebot_v0.2.0_windows_amd64.zip",
							"size":                 len(payload),
							"browser_download_url": directWebURL + "/plumebot/plumeBot/releases/download/v0.2.0/plumebot_v0.2.0_windows_amd64.zip",
						},
					},
				},
			})
		}))
		defer directAPI.Close()

		directWeb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			directHits++
			switch {
			case strings.HasSuffix(r.URL.Path, "/manifest.json"):
				_ = json.NewEncoder(w).Encode(manifestDTO{
					TagName: "v0.2.0",
					Assets: []manifestAssetDTO{{
						Name:               "plumebot_v0.2.0_windows_amd64.zip",
						OS:                 "windows",
						Arch:               "amd64",
						Size:               int64(len(payload)),
						SHA256:             hexSum,
						BrowserDownloadURL: directWebURL + "/plumebot/plumeBot/releases/download/v0.2.0/plumebot_v0.2.0_windows_amd64.zip",
					}},
				})
			case strings.HasSuffix(r.URL.Path, "/plumebot_v0.2.0_windows_amd64.zip"):
				_, _ = w.Write(payload)
			default:
				http.NotFound(w, r)
			}
		}))
		defer directWeb.Close()
		directWebURL = directWeb.URL

		mirrorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mirrorHits++
			http.Error(w, "should not be called", http.StatusInternalServerError)
		}))
		defer mirrorSrv.Close()

		httpProxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpProxyHits++
			http.Error(w, "should not use http proxy", http.StatusInternalServerError)
		}))
		defer httpProxySrv.Close()

		u, err := New(Config{
			APIBaseURL:         directAPI.URL,
			WebBaseURL:         directWebURL,
			ProxyURL:           httpProxySrv.URL,
			BuiltinProxyPrefix: mirrorSrv.URL,
			Mirrors:            []string{mirrorSrv.URL},
			ExecutablePath:     filepath.Join(t.TempDir(), "bot.exe"),
		})
		if err != nil {
			t.Fatalf("New 失败: %v", err)
		}

		directCtx := domain.WithUpdateProxy(context.Background(), false)

		rels, src, err := u.FetchReleases(directCtx)
		if err != nil || src != entity.ReleaseSourceGitHubAPI || len(rels) != 1 {
			t.Fatalf("关闭代理 FetchReleases 应纯直连成功: src=%q err=%v", src, err)
		}
		relByTag, tagSrc, err := u.FetchReleaseByTag(directCtx, "v0.2.0")
		if err != nil || tagSrc != entity.ReleaseSourceGitHubAPI {
			t.Fatalf("关闭代理 FetchReleaseByTag 应纯直连成功: src=%q err=%v", tagSrc, err)
		}
		arcPath, _, err := u.DownloadArchive(directCtx, "v0.2.0", relByTag.Assets[0], nil)
		if err != nil {
			t.Fatalf("关闭代理 DownloadArchive 应纯直连成功: %v", err)
		}
		_ = os.Remove(arcPath)

		if mirrorHits != 0 || httpProxyHits != 0 {
			t.Fatalf("关闭代理时绝不应请求镜像或代理: mirrorHits=%d httpProxyHits=%d", mirrorHits, httpProxyHits)
		}
		if apiHits != 1 || directHits != 2 {
			t.Fatalf("直连命中次数不符: apiHits=%d directHits=%d", apiHits, directHits)
		}
	})
}

func TestNewRejectsUnsafeWebDir(t *testing.T) {
	root := t.TempDir()
	exeDir := filepath.Join(root, "app")
	exePath := filepath.Join(exeDir, "bot.exe")
	dataDir := filepath.Join(root, "data")
	cfgPath := filepath.Join(root, "config.yaml")

	cases := []struct {
		name   string
		webDir string
	}{
		{"程序所在目录", exeDir},
		{"程序父目录", root},
		{"根目录", filepath.VolumeName(root) + string(filepath.Separator)},
		{"数据目录", dataDir},
		{"数据目录子目录", filepath.Join(dataDir, "web")},
		{"配置文件路径", cfgPath},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := New(Config{
				ExecutablePath: exePath,
				DataDir:        dataDir,
				ConfigPath:     cfgPath,
				WebDir:         tc.webDir,
			}); err == nil {
				t.Fatalf("%s (%q) 应被 updater.New 拒绝", tc.name, tc.webDir)
			}
		})
	}
}

func buildTestZipBytes(t *testing.T, entryName string, content []byte) []byte {
	t.Helper()
	return buildTestZipEntries(t, map[string][]byte{entryName: content})
}

func buildTestZipEntries(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for entryName, content := range entries {
		w, err := zw.Create(entryName)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildTestTarGzEntries(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for entryName, content := range entries {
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
