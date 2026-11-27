package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/version"
)

var errStreamIdleTimeout = errors.New("下载流传输超时（连接无响应）")

type githubReleaseDTO struct {
	TagName     string           `json:"tag_name"`
	Name        string           `json:"name"`
	Body        string           `json:"body"`
	Prerelease  bool             `json:"prerelease"`
	Draft       bool             `json:"draft"`
	PublishedAt time.Time        `json:"published_at"`
	Assets      []githubAssetDTO `json:"assets"`
}

type githubAssetDTO struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type manifestDTO struct {
	TagName     string             `json:"tag_name"`
	PublishedAt time.Time          `json:"published_at"`
	Prerelease  bool               `json:"prerelease"`
	Body        string             `json:"body"`
	Assets      []manifestAssetDTO `json:"assets"`
}

type manifestAssetDTO struct {
	Name               string `json:"name"`
	OS                 string `json:"os"`
	Arch               string `json:"arch"`
	Size               int64  `json:"size"`
	SHA256             string `json:"sha256"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

// FetchReleases 优先请求 GitHub Releases API；失败且配置了 mirrors 时自动回退到镜像跳转 + manifest.json。
func (u *Updater) FetchReleases(ctx context.Context) ([]entity.ReleaseInfo, string, error) {
	releases, apiErr := u.fetchReleasesFromGitHubAPI(ctx)
	if apiErr == nil {
		return releases, entity.ReleaseSourceGitHubAPI, nil
	}

	if len(u.mirrors) == 0 {
		return nil, "", fmt.Errorf("%w: %v", entity.ErrUpstreamUnavailable, apiErr)
	}

	mirrorReleases, mirrorErr := u.fetchReleasesFromMirrors(ctx)
	if mirrorErr == nil {
		return mirrorReleases, entity.ReleaseSourceMirror, nil
	}

	return nil, "", fmt.Errorf("%w: GitHub API(%v); 镜像回退(%v)", entity.ErrUpstreamUnavailable, apiErr, mirrorErr)
}

func (u *Updater) fetchReleasesFromGitHubAPI(ctx context.Context) ([]entity.ReleaseInfo, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/releases?per_page=20", u.apiBaseURL, u.repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "PlumeBot-Updater")

	resp, err := u.apiClient.Do(req)
	if err != nil {
		return nil, sanitizeNetErr(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}

	var dtos []githubReleaseDTO
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&dtos); err != nil {
		return nil, fmt.Errorf("解析 releases JSON 失败: %w", err)
	}

	out := make([]entity.ReleaseInfo, 0, len(dtos))
	for _, r := range dtos {
		rel := entity.ReleaseInfo{
			Tag:         r.TagName,
			Name:        r.Name,
			Body:        r.Body,
			Prerelease:  r.Prerelease,
			Draft:       r.Draft,
			PublishedAt: r.PublishedAt,
			Assets:      make([]entity.ReleaseAsset, 0, len(r.Assets)),
		}
		for _, a := range r.Assets {
			osName, arch, _ := parseAssetPlatform(a.Name)
			rel.Assets = append(rel.Assets, entity.ReleaseAsset{
				Name:        a.Name,
				OS:          osName,
				Arch:        arch,
				Size:        a.Size,
				DownloadURL: a.BrowserDownloadURL,
			})
		}
		out = append(out, rel)
	}
	return out, nil
}

func (u *Updater) fetchReleasesFromMirrors(ctx context.Context) ([]entity.ReleaseInfo, error) {
	var lastErr error
	for _, mirror := range u.mirrors {
		tag, err := u.resolveLatestTagViaMirror(ctx, mirror)
		if err != nil {
			lastErr = err
			continue
		}
		manifestRawURL := fmt.Sprintf("%s/%s/releases/download/%s/manifest.json",
			u.webBaseURL, u.repo, url.PathEscape(tag))
		body, err := u.getBytes(ctx, mirror+manifestRawURL, 2<<20)
		if err != nil {
			lastErr = err
			continue
		}
		var m manifestDTO
		if err := json.Unmarshal(body, &m); err != nil {
			lastErr = fmt.Errorf("解析 manifest.json 失败: %w", err)
			continue
		}
		if m.TagName == "" {
			m.TagName = tag
		}
		rel := manifestToReleaseInfo(m, tag, u.webBaseURL, u.repo)
		return []entity.ReleaseInfo{rel}, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("未配置有效镜像")
	}
	return nil, lastErr
}

// FetchReleaseByTag 按指定版本 tag 拉取单版本 manifest.json（直连优先，失败自动回退镜像）。
func (u *Updater) FetchReleaseByTag(ctx context.Context, tag string) (*entity.ReleaseInfo, string, error) {
	manifestRawURL := fmt.Sprintf("%s/%s/releases/download/%s/manifest.json",
		u.webBaseURL, u.repo, url.PathEscape(tag))
	candidates := u.buildCandidateURLs(manifestRawURL)
	var lastErr error
	for i, target := range candidates {
		body, err := u.getBytes(ctx, target, 2<<20)
		if err != nil {
			lastErr = err
			continue
		}
		var m manifestDTO
		if err := json.Unmarshal(body, &m); err != nil {
			lastErr = fmt.Errorf("解析 manifest.json 失败: %w", err)
			continue
		}
		if m.TagName != "" {
			if cmp, ok := version.CompareSemver(m.TagName, tag); !ok || cmp != 0 {
				lastErr = fmt.Errorf("manifest.json 版本 %q 与目标版本 %q 不匹配", m.TagName, tag)
				continue
			}
		}
		rel := manifestToReleaseInfo(m, tag, u.webBaseURL, u.repo)
		source := entity.ReleaseSourceGitHubAPI
		if i > 0 {
			source = entity.ReleaseSourceMirror
		}
		return &rel, source, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("未找到可用下载源")
	}
	return nil, "", fmt.Errorf("%w: %v", entity.ErrUpstreamUnavailable, lastErr)
}

func manifestToReleaseInfo(m manifestDTO, fallbackTag, webBaseURL, repo string) entity.ReleaseInfo {
	tag := m.TagName
	if tag == "" {
		tag = fallbackTag
	}
	rel := entity.ReleaseInfo{
		Tag:         tag,
		Name:        tag,
		Body:        m.Body,
		Prerelease:  m.Prerelease,
		PublishedAt: m.PublishedAt,
		Assets:      make([]entity.ReleaseAsset, 0, len(m.Assets)),
	}
	for _, a := range m.Assets {
		osName, arch := a.OS, a.Arch
		if osName == "" || arch == "" {
			parsedOS, parsedArch, _ := parseAssetPlatform(a.Name)
			if osName == "" {
				osName = parsedOS
			}
			if arch == "" {
				arch = parsedArch
			}
		}
		dlURL := a.BrowserDownloadURL
		if dlURL == "" {
			dlURL = fmt.Sprintf("%s/%s/releases/download/%s/%s",
				webBaseURL, repo, url.PathEscape(rel.Tag), url.PathEscape(a.Name))
		}
		rel.Assets = append(rel.Assets, entity.ReleaseAsset{
			Name:        a.Name,
			OS:          osName,
			Arch:        arch,
			Size:        a.Size,
			SHA256:      a.SHA256,
			DownloadURL: dlURL,
		})
	}
	return rel
}

func (u *Updater) resolveLatestTagViaMirror(ctx context.Context, mirror string) (string, error) {
	latestURL := fmt.Sprintf("%s%s/%s/releases/latest", mirror, u.webBaseURL, u.repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, latestURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "PlumeBot-Updater")

	resp, err := u.noRedirectClient.Do(req)
	if err != nil {
		return "", sanitizeNetErr(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		loc := resp.Header.Get("Location")
		if tag := extractTagFromReleaseLocation(loc); tag != "" {
			return tag, nil
		}
		return "", fmt.Errorf("镜像重定向 Location 未包含版本 tag: %q", loc)
	}
	if resp.StatusCode == http.StatusOK && resp.Request != nil && resp.Request.URL != nil {
		if tag := extractTagFromReleaseLocation(resp.Request.URL.String()); tag != "" {
			return tag, nil
		}
	}
	return "", fmt.Errorf("镜像查询 latest 返回异常状态码 %d", resp.StatusCode)
}

func extractTagFromReleaseLocation(loc string) string {
	if loc == "" {
		return ""
	}
	const marker = "/releases/tag/"
	idx := strings.Index(loc, marker)
	if idx < 0 {
		return ""
	}
	tag := loc[idx+len(marker):]
	if q := strings.IndexAny(tag, "?#/"); q >= 0 {
		tag = tag[:q]
	}
	unescaped, err := url.PathUnescape(tag)
	if err == nil && unescaped != "" {
		return unescaped
	}
	return tag
}

// DownloadArchive 获取目标资产的期望 SHA256 并下载压缩包到可执行文件同目录临时文件。
func (u *Updater) DownloadArchive(ctx context.Context, tag string, asset entity.ReleaseAsset, onProgress domain.DownloadProgressFunc) (string, string, error) {
	expectedSHA := strings.ToLower(strings.TrimSpace(asset.SHA256))
	if expectedSHA == "" {
		checksumURL := fmt.Sprintf("%s/%s/releases/download/%s/checksums.txt",
			u.webBaseURL, u.repo, url.PathEscape(tag))
		rawChecksums, err := u.fetchBytesWithFallback(ctx, checksumURL, 1<<20)
		if err != nil {
			return "", "", fmt.Errorf("获取 checksums.txt 失败: %w", err)
		}
		parsedSHA, ok := parseChecksumForAsset(string(rawChecksums), asset.Name)
		if !ok {
			return "", "", fmt.Errorf("checksums.txt 中未找到 %s 的 SHA256 记录", asset.Name)
		}
		expectedSHA = parsedSHA
	}

	dlURL := strings.TrimSpace(asset.DownloadURL)
	if dlURL == "" {
		dlURL = fmt.Sprintf("%s/%s/releases/download/%s/%s",
			u.webBaseURL, u.repo, url.PathEscape(tag), url.PathEscape(asset.Name))
	}

	archivePath, err := u.downloadFileWithFallback(ctx, dlURL, asset.Size, onProgress)
	if err != nil {
		return "", "", err
	}
	return archivePath, expectedSHA, nil
}

func (u *Updater) fetchBytesWithFallback(ctx context.Context, rawURL string, limit int64) ([]byte, error) {
	candidates := u.buildCandidateURLs(rawURL)
	var lastErr error
	for _, target := range candidates {
		b, err := u.getBytes(ctx, target, limit)
		if err == nil {
			return b, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func (u *Updater) getBytes(ctx context.Context, targetURL string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "PlumeBot-Updater")

	resp, err := u.apiClient.Do(req)
	if err != nil {
		return nil, sanitizeNetErr(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("请求 %s 返回 HTTP %d", RedactURL(targetURL), resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

func (u *Updater) downloadFileWithFallback(ctx context.Context, rawURL string, fallbackTotal int64, onProgress domain.DownloadProgressFunc) (string, error) {
	dir := filepath.Dir(u.exePath)
	tmpFile, err := os.CreateTemp(dir, ".plumebot-dl-*.tmp")
	if err != nil {
		return "", fmt.Errorf("创建下载临时文件失败: %w", err)
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()

	candidates := u.buildCandidateURLs(rawURL)
	var lastErr error
	for _, target := range candidates {
		if err := u.downloadOnce(ctx, target, tmpPath, fallbackTotal, onProgress); err == nil {
			return tmpPath, nil
		} else {
			lastErr = err
		}
		if ctx.Err() != nil {
			break
		}
	}

	_ = os.Remove(tmpPath)
	return "", fmt.Errorf("下载更新包失败: %w", lastErr)
}

func (u *Updater) downloadOnce(ctx context.Context, targetURL, dstPath string, fallbackTotal int64, onProgress domain.DownloadProgressFunc) error {
	reqCtx, cancelReq := context.WithCancelCause(ctx)
	defer cancelReq(nil)

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "PlumeBot-Updater")

	resp, err := u.dlClient.Do(req)
	if err != nil {
		return sanitizeNetErr(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载 %s 返回 HTTP %d", RedactURL(targetURL), resp.StatusCode)
	}

	idleTimeout := u.streamIdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = defaultStreamIdleTimeout
	}
	idleTimer := time.AfterFunc(idleTimeout, func() {
		cancelReq(errStreamIdleTimeout)
	})
	defer idleTimer.Stop()

	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()

	total := resp.ContentLength
	if total <= 0 {
		total = fallbackTotal
	}

	buf := make([]byte, 64*1024)
	var downloaded int64
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			idleTimer.Reset(idleTimeout)
			wn, writeErr := f.Write(buf[:n])
			downloaded += int64(wn)
			if writeErr != nil {
				return writeErr
			}
			if onProgress != nil {
				onProgress(downloaded, total)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			if errors.Is(context.Cause(reqCtx), errStreamIdleTimeout) && ctx.Err() == nil {
				return errStreamIdleTimeout
			}
			return sanitizeNetErr(readErr)
		}
	}
	return f.Sync()
}

func (u *Updater) buildCandidateURLs(rawURL string) []string {
	urls := make([]string, 0, 1+len(u.mirrors))
	urls = append(urls, rawURL)
	for _, m := range u.mirrors {
		urls = append(urls, m+rawURL)
	}
	return urls
}

func parseAssetPlatform(name string) (osName, arch string, ok bool) {
	var base string
	switch {
	case strings.HasSuffix(name, ".tar.gz"):
		base = strings.TrimSuffix(name, ".tar.gz")
	case strings.HasSuffix(name, ".zip"):
		base = strings.TrimSuffix(name, ".zip")
	default:
		return "", "", false
	}
	if !strings.HasPrefix(base, "plumebot_") {
		return "", "", false
	}
	parts := strings.Split(base, "_")
	if len(parts) < 4 {
		return "", "", false
	}
	osPart := parts[len(parts)-2]
	archPart := parts[len(parts)-1]
	if (osPart != "linux" && osPart != "windows") || (archPart != "amd64" && archPart != "arm64") {
		return "", "", false
	}
	return osPart, archPart, true
}

func parseChecksumForAsset(content, assetName string) (string, bool) {
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 2 {
			continue
		}
		digest := strings.ToLower(fields[0])
		name := strings.TrimPrefix(fields[1], "*")
		if len(digest) != 64 || !isHexString(digest) {
			continue
		}
		if name == assetName || filepath.Base(name) == assetName {
			return digest, true
		}
	}
	return "", false
}

func isHexString(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}
