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

type requestRoute struct {
	apiClient        *http.Client
	dlClient         *http.Client
	noRedirectClient *http.Client
	mirrors          []string
	preferMirrors    bool
}

func (u *Updater) resolveRoute(ctx context.Context) requestRoute {
	useProxy, hasFlag := domain.UpdateProxyFrom(ctx)
	if hasFlag {
		if !useProxy {
			return requestRoute{
				apiClient:        u.directAPIClient,
				dlClient:         u.directDLClient,
				noRedirectClient: u.directNoRedirectClient,
			}
		}
		return requestRoute{
			apiClient:        u.apiClient,
			dlClient:         u.dlClient,
			noRedirectClient: u.noRedirectClient,
			mirrors:          u.mergedProxyMirrors(),
			preferMirrors:    true,
		}
	}
	return requestRoute{
		apiClient:        u.apiClient,
		dlClient:         u.dlClient,
		noRedirectClient: u.noRedirectClient,
		mirrors:          u.mirrors,
		preferMirrors:    false,
	}
}

func (u *Updater) mergedProxyMirrors() []string {
	seen := make(map[string]struct{}, 1+len(u.mirrors))
	out := make([]string, 0, 1+len(u.mirrors))
	if u.builtinProxy != "" {
		seen[u.builtinProxy] = struct{}{}
		out = append(out, u.builtinProxy)
	}
	for _, m := range u.mirrors {
		if _, ok := seen[m]; ok {
			continue
		}
		seen[m] = struct{}{}
		out = append(out, m)
	}
	return out
}

// FetchReleases 按代理路由策略拉取版本列表：开启代理时优先走内置加速镜像并回退 GitHub API，关闭代理时强制纯直连。
func (u *Updater) FetchReleases(ctx context.Context) ([]entity.ReleaseInfo, string, error) {
	route := u.resolveRoute(ctx)

	if route.preferMirrors && len(route.mirrors) > 0 && !u.allowPrerelease {
		mirrorReleases, mirrorErr := u.fetchReleasesFromMirrorsWith(ctx, route)
		if mirrorErr == nil {
			return mirrorReleases, entity.ReleaseSourceMirror, nil
		}
		releases, apiErr := u.fetchReleasesFromGitHubAPIWith(ctx, route)
		if apiErr == nil {
			return releases, entity.ReleaseSourceGitHubAPI, nil
		}
		return nil, "", fmt.Errorf("%w: 镜像加速(%v); GitHub API回退(%v)", entity.ErrUpstreamUnavailable, mirrorErr, apiErr)
	}

	releases, apiErr := u.fetchReleasesFromGitHubAPIWith(ctx, route)
	if apiErr == nil {
		return releases, entity.ReleaseSourceGitHubAPI, nil
	}

	if len(route.mirrors) == 0 {
		return nil, "", fmt.Errorf("%w: %v", entity.ErrUpstreamUnavailable, apiErr)
	}

	mirrorReleases, mirrorErr := u.fetchReleasesFromMirrorsWith(ctx, route)
	if mirrorErr == nil {
		return mirrorReleases, entity.ReleaseSourceMirror, nil
	}

	return nil, "", fmt.Errorf("%w: GitHub API(%v); 镜像回退(%v)", entity.ErrUpstreamUnavailable, apiErr, mirrorErr)
}

func (u *Updater) fetchReleasesFromGitHubAPIWith(ctx context.Context, route requestRoute) ([]entity.ReleaseInfo, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/releases?per_page=20", u.apiBaseURL, u.repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "PlumeBot-Updater")

	resp, err := route.apiClient.Do(req)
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

func (u *Updater) fetchReleasesFromMirrorsWith(ctx context.Context, route requestRoute) ([]entity.ReleaseInfo, error) {
	var lastErr error
	for _, mirror := range route.mirrors {
		tag, err := u.resolveLatestTagViaMirror(ctx, route, mirror)
		if err != nil {
			lastErr = err
			continue
		}
		manifestRawURL := fmt.Sprintf("%s/%s/releases/download/%s/manifest.json",
			u.webBaseURL, u.repo, url.PathEscape(tag))
		body, err := u.getBytes(ctx, route, mirror+manifestRawURL, 2<<20)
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

// FetchReleaseByTag 按指定版本 tag 拉取单版本 manifest.json（按当前代理路由策略排序候选源）。
func (u *Updater) FetchReleaseByTag(ctx context.Context, tag string) (*entity.ReleaseInfo, string, error) {
	route := u.resolveRoute(ctx)
	manifestRawURL := fmt.Sprintf("%s/%s/releases/download/%s/manifest.json",
		u.webBaseURL, u.repo, url.PathEscape(tag))
	candidates := route.candidateURLs(manifestRawURL)
	var lastErr error
	for _, target := range candidates {
		body, err := u.getBytes(ctx, route, target, 2<<20)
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
		if target != manifestRawURL {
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

func (u *Updater) resolveLatestTagViaMirror(ctx context.Context, route requestRoute, mirror string) (string, error) {
	latestURL := fmt.Sprintf("%s%s/%s/releases/latest", mirror, u.webBaseURL, u.repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, latestURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "PlumeBot-Updater")

	resp, err := route.noRedirectClient.Do(req)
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
	route := u.resolveRoute(ctx)
	expectedSHA := strings.ToLower(strings.TrimSpace(asset.SHA256))
	if expectedSHA == "" {
		checksumURL := fmt.Sprintf("%s/%s/releases/download/%s/checksums.txt",
			u.webBaseURL, u.repo, url.PathEscape(tag))
		rawChecksums, err := u.fetchBytesWithFallback(ctx, route, checksumURL, 1<<20)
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

	archivePath, err := u.downloadFileWithFallback(ctx, route, dlURL, asset.Size, onProgress)
	if err != nil {
		return "", "", err
	}
	return archivePath, expectedSHA, nil
}

func (u *Updater) fetchBytesWithFallback(ctx context.Context, route requestRoute, rawURL string, limit int64) ([]byte, error) {
	candidates := route.candidateURLs(rawURL)
	var lastErr error
	for _, target := range candidates {
		b, err := u.getBytes(ctx, route, target, limit)
		if err == nil {
			return b, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func (u *Updater) getBytes(ctx context.Context, route requestRoute, targetURL string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "PlumeBot-Updater")

	resp, err := route.apiClient.Do(req)
	if err != nil {
		return nil, sanitizeNetErr(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("请求 %s 返回 HTTP %d", RedactURL(targetURL), resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

func (u *Updater) downloadFileWithFallback(ctx context.Context, route requestRoute, rawURL string, fallbackTotal int64, onProgress domain.DownloadProgressFunc) (string, error) {
	dir := filepath.Dir(u.exePath)
	tmpFile, err := os.CreateTemp(dir, ".plumebot-dl-*.tmp")
	if err != nil {
		return "", fmt.Errorf("创建下载临时文件失败: %w", err)
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()

	candidates := route.candidateURLs(rawURL)
	var lastErr error
	for _, target := range candidates {
		if err := u.downloadOnce(ctx, route, target, tmpPath, fallbackTotal, onProgress); err == nil {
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

func (u *Updater) downloadOnce(ctx context.Context, route requestRoute, targetURL, dstPath string, fallbackTotal int64, onProgress domain.DownloadProgressFunc) error {
	reqCtx, cancelReq := context.WithCancelCause(ctx)
	defer cancelReq(nil)

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "PlumeBot-Updater")

	resp, err := route.dlClient.Do(req)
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

func (r requestRoute) candidateURLs(rawURL string) []string {
	urls := make([]string, 0, 1+len(r.mirrors))
	appendMirrors := func() {
		for _, m := range r.mirrors {
			if strings.HasPrefix(rawURL, m) {
				urls = append(urls, rawURL)
				continue
			}
			urls = append(urls, m+rawURL)
		}
	}
	if r.preferMirrors {
		appendMirrors()
		urls = append(urls, rawURL)
		return urls
	}
	urls = append(urls, rawURL)
	appendMirrors()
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
