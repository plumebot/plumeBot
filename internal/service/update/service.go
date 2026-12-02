package update

import (
	"context"
	"fmt"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/logger"
	"plumebot/pkg/version"
)

const (
	defaultCacheTTL      = 5 * time.Minute
	defaultRestartDelay  = 500 * time.Millisecond
	defaultUpdateTimeout = 15 * time.Minute
)

type Options struct {
	Enabled         bool
	AllowPrerelease bool
	DefaultUseProxy *bool
	CurrentInfo     version.BuildInfo
	CacheTTL        time.Duration
	RestartDelay    time.Duration
	UpdateTimeout   time.Duration
}

// Service 编排在线更新检查、异步替换与优雅重启。
type Service struct {
	opts          Options
	current       version.BuildInfo
	provider      domain.UpdateProvider
	onRestart     func()
	cacheTTL      time.Duration
	restartDelay  time.Duration
	updateTimeout time.Duration
	now           func() time.Time

	mu             sync.RWMutex
	running        bool
	useProxy       bool
	status         entity.UpdateStatus
	hasCache       bool
	cachedUseProxy bool
	cacheAt        time.Time
	cachedSource   string
	cachedReleases []entity.ReleaseInfo
}

func NewService(opts Options, provider domain.UpdateProvider, onRestart func()) *Service {
	cur := opts.CurrentInfo
	if strings.TrimSpace(cur.Version) == "" {
		cur = version.Current()
	}
	if cur.OS == "" {
		cur.OS = runtime.GOOS
	}
	if cur.Arch == "" {
		cur.Arch = runtime.GOARCH
	}

	cacheTTL := opts.CacheTTL
	if cacheTTL <= 0 {
		cacheTTL = defaultCacheTTL
	}
	restartDelay := opts.RestartDelay
	if restartDelay <= 0 {
		restartDelay = defaultRestartDelay
	}
	updateTimeout := opts.UpdateTimeout
	if updateTimeout <= 0 {
		updateTimeout = defaultUpdateTimeout
	}

	defaultUseProxy := true
	if opts.DefaultUseProxy != nil {
		defaultUseProxy = *opts.DefaultUseProxy
	}

	return &Service{
		opts:          opts,
		current:       cur,
		provider:      provider,
		onRestart:     onRestart,
		cacheTTL:      cacheTTL,
		restartDelay:  restartDelay,
		updateTimeout: updateTimeout,
		now:           time.Now,
		useProxy:      defaultUseProxy,
		status: entity.UpdateStatus{
			Stage:    entity.UpdateStageIdle,
			UseProxy: defaultUseProxy,
		},
	}
}

// VersionInfo 返回当前运行实例的版本信息与在线更新可用状态。
func (s *Service) VersionInfo() entity.VersionInfo {
	info := entity.VersionInfo{
		Version:       s.current.Version,
		Commit:        s.current.Commit,
		BuildTime:     s.current.BuildTime,
		OS:            s.current.OS,
		Arch:          s.current.Arch,
		UpdateEnabled: s.opts.Enabled,
		UseProxy:      s.currentUseProxy(),
	}
	switch {
	case !s.opts.Enabled:
		info.DisableReason = "已在配置中禁用在线更新（update.enabled=false）"
	case version.IsDev(s.current.Version):
		info.DisableReason = "当前为本地开发版本（dev），不支持在线覆盖更新"
	case s.provider == nil:
		info.DisableReason = "更新器未就绪"
	default:
		info.CanUpdate = true
	}
	return info
}

// CheckReleases 检查远端版本，返回过滤后的可升级新版本列表（按 SemVer 降序）。
func (s *Service) CheckReleases(ctx context.Context, refresh bool) (*entity.ReleaseCheckResult, error) {
	if s.provider == nil {
		return nil, fmt.Errorf("%w: 更新器未就绪", entity.ErrUpdateDisabled)
	}

	useProxy := s.resolveUseProxy(ctx)
	reqCtx := domain.WithUpdateProxy(ctx, useProxy)

	releases, source, checkedAt, ok := s.getCachedReleases(refresh, useProxy)
	if !ok {
		var err error
		releases, source, err = s.provider.FetchReleases(reqCtx)
		if err != nil {
			return nil, err
		}
		checkedAt = s.now()
		s.setCachedReleases(releases, source, checkedAt, useProxy)
	}

	return s.buildReleaseResult(releases, source, checkedAt, useProxy), nil
}

// StartUpdate 校验目标版本与权限后启动异步更新状态机；并发更新时返回 ErrUpdateInProgress。
func (s *Service) StartUpdate(ctx context.Context, by, targetTag string) (entity.UpdateStatus, error) {
	vi := s.VersionInfo()
	if !vi.CanUpdate {
		return s.Status(), fmt.Errorf("%w: %s", entity.ErrUpdateDisabled, vi.DisableReason)
	}

	tag := strings.TrimSpace(targetTag)
	sv, err := version.ParseSemver(tag)
	if err != nil {
		return s.Status(), entity.ValidationErrorf("目标版本号格式非法: %s", targetTag)
	}
	if sv.IsPrerelease() && !s.opts.AllowPrerelease {
		return s.Status(), entity.ValidationErrorf("未开启预发布版本更新，无法更新到 %s", tag)
	}
	if !version.IsNewer(tag, s.current.Version) {
		return s.Status(), entity.ValidationErrorf("目标版本 %s 不高于当前版本 %s（仅支持升级到更新版本）", tag, s.current.Version)
	}

	if err := s.provider.CheckWritable(); err != nil {
		return s.Status(), err
	}

	s.mu.Lock()
	if s.running {
		cur := s.status
		s.mu.Unlock()
		return cur, entity.ErrUpdateInProgress
	}
	useProxy := s.resolveUseProxyLocked(ctx)
	now := s.now()
	s.running = true
	s.status = entity.UpdateStatus{
		Stage:     entity.UpdateStageFetching,
		TargetTag: sv.Canonical(),
		UseProxy:  useProxy,
		Message:   "正在获取目标版本信息…",
		StartedAt: now,
		UpdatedAt: now,
	}
	snapshot := s.status
	s.mu.Unlock()

	log := logger.From(ctx)
	log.Info("发起系统在线更新",
		logger.S("by", by),
		logger.S("from_version", s.current.Version),
		logger.S("target_tag", snapshot.TargetTag),
		logger.B("use_proxy", useProxy))

	go s.runUpdate(log, snapshot.TargetTag, useProxy)
	return snapshot, nil
}

func (s *Service) Status() entity.UpdateStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.status
}

// RequestRestart 发起优雅重启，与在线更新任务互斥。
func (s *Service) RequestRestart(ctx context.Context, by string) error {
	if s.onRestart == nil {
		return fmt.Errorf("%w: 当前实例未配置自动重启句柄", entity.ErrUpdateDisabled)
	}

	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return entity.ErrUpdateInProgress
	}
	now := s.now()
	s.running = true
	s.status = entity.UpdateStatus{
		Stage:     entity.UpdateStageRestarting,
		Message:   "服务正在优雅重启…",
		StartedAt: now,
		UpdatedAt: now,
	}
	s.mu.Unlock()

	logger.From(ctx).Info("发起系统优雅重启",
		logger.S("admin_identity", by),
		logger.S("by", by),
		logger.S("version", s.current.Version))

	go func(delay time.Duration, fn func()) {
		time.Sleep(delay)
		fn()
	}(s.restartDelay, s.onRestart)
	return nil
}

func (s *Service) runUpdate(log *zap.Logger, targetTag string, useProxy bool) {
	bgCtx, cancel := context.WithTimeout(domain.WithUpdateProxy(context.Background(), useProxy), s.updateTimeout)
	defer cancel()

	fail := func(msg string, err error) {
		s.mu.Lock()
		s.running = false
		s.status.Stage = entity.UpdateStageFailed
		s.status.Message = msg
		if err != nil {
			s.status.Error = err.Error()
		}
		s.status.UpdatedAt = s.now()
		s.mu.Unlock()

		log.Warn("系统在线更新失败",
			logger.S("target_tag", targetTag),
			logger.B("use_proxy", useProxy),
			logger.S("reason", msg),
			logger.Err(err))
	}

	var (
		rel   entity.ReleaseInfo
		asset entity.ReleaseAsset
		ok    bool
		err   error
	)
	if cached, _, _, hit := s.getCachedReleases(false, useProxy); hit {
		rel, asset, ok = s.findUpgradeTarget(cached, targetTag)
	}
	if !ok {
		releases, source, fetchErr := s.provider.FetchReleases(bgCtx)
		err = fetchErr
		if err == nil {
			s.setCachedReleases(releases, source, s.now(), useProxy)
			rel, asset, ok = s.findUpgradeTarget(releases, targetTag)
		}
		if err != nil || (!ok && source == entity.ReleaseSourceMirror) {
			if singleRel, _, tagErr := s.provider.FetchReleaseByTag(bgCtx, targetTag); tagErr == nil && singleRel != nil {
				rel, asset, ok = s.findUpgradeTarget([]entity.ReleaseInfo{*singleRel}, targetTag)
				err = nil
			} else if err != nil {
				fail("获取版本清单失败", tagErr)
				return
			}
		}
	}
	if err != nil {
		fail("获取版本清单失败", err)
		return
	}
	if !ok {
		fail("未找到匹配当前平台的可用升级包", fmt.Errorf("%w: %s (%s/%s)", entity.ErrNoUpgradeAvailable, targetTag, s.current.OS, s.current.Arch))
		return
	}

	s.setStage(entity.UpdateStageDownloading, 0, asset.Size, 0, "正在下载更新包…")
	archivePath, expectedSHA, err := s.provider.DownloadArchive(bgCtx, rel.Tag, asset, func(downloaded, total int64) {
		s.updateDownloadProgress(downloaded, total)
	})
	if err != nil {
		fail("下载更新包失败", err)
		return
	}

	s.setStage(entity.UpdateStageVerifying, asset.Size, asset.Size, 100, "正在校验并解压更新包…")
	staged, err := s.provider.VerifyAndExtract(archivePath, asset.Name, expectedSHA)
	if err != nil {
		fail("校验或解压更新包失败", err)
		return
	}

	s.setStage(entity.UpdateStagePrechecking, asset.Size, asset.Size, 100, "正在预检新版本与配置兼容性…")
	if err := s.provider.Precheck(bgCtx, staged); err != nil {
		fail("新版本预检未通过，已中止替换", err)
		return
	}

	s.setStage(entity.UpdateStageApplying, asset.Size, asset.Size, 100, "正在替换可执行文件与前端静态资源…")
	if err := s.provider.Apply(staged, s.current.Version, rel.Tag); err != nil {
		fail("替换可执行文件与前端资源失败", err)
		return
	}

	s.setStage(entity.UpdateStageRestarting, asset.Size, asset.Size, 100, "更新完成，正在重启服务…")
	log.Info("系统在线更新替换完成，准备优雅重启",
		logger.S("from_version", s.current.Version),
		logger.S("to_version", rel.Tag))

	time.Sleep(s.restartDelay)
	if s.onRestart != nil {
		s.onRestart()
	}
}

func (s *Service) currentUseProxy() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.useProxy
}

func (s *Service) resolveUseProxy(ctx context.Context) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.resolveUseProxyLocked(ctx)
}

func (s *Service) resolveUseProxyLocked(ctx context.Context) bool {
	if v, ok := domain.UpdateProxyFrom(ctx); ok {
		s.useProxy = v
		return v
	}
	return s.useProxy
}

func (s *Service) getCachedReleases(refresh, useProxy bool) ([]entity.ReleaseInfo, string, time.Time, bool) {
	if refresh {
		return nil, "", time.Time{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.hasCache || s.cachedUseProxy != useProxy || s.now().Sub(s.cacheAt) >= s.cacheTTL {
		return nil, "", time.Time{}, false
	}
	cp := make([]entity.ReleaseInfo, len(s.cachedReleases))
	copy(cp, s.cachedReleases)
	return cp, s.cachedSource, s.cacheAt, true
}

func (s *Service) setCachedReleases(releases []entity.ReleaseInfo, source string, at time.Time, useProxy bool) {
	cp := make([]entity.ReleaseInfo, len(releases))
	copy(cp, releases)

	s.mu.Lock()
	s.cachedReleases = cp
	s.cachedSource = source
	s.cacheAt = at
	s.cachedUseProxy = useProxy
	s.hasCache = true
	s.mu.Unlock()
}

type rankedRelease struct {
	sv      version.Semver
	summary entity.ReleaseSummary
}

func (s *Service) buildReleaseResult(releases []entity.ReleaseInfo, source string, checkedAt time.Time, useProxy bool) *entity.ReleaseCheckResult {
	isDev := version.IsDev(s.current.Version)
	var ranked []rankedRelease

	for _, r := range releases {
		if r.Draft {
			continue
		}
		if r.Prerelease && !s.opts.AllowPrerelease {
			continue
		}
		sv, err := version.ParseSemver(r.Tag)
		if err != nil {
			continue
		}
		if !isDev && !version.IsNewer(r.Tag, s.current.Version) {
			continue
		}
		asset, ok := findMatchingAsset(r.Assets, s.current.OS, s.current.Arch)
		if !ok {
			continue
		}
		name := r.Name
		if strings.TrimSpace(name) == "" {
			name = r.Tag
		}
		ranked = append(ranked, rankedRelease{
			sv: sv,
			summary: entity.ReleaseSummary{
				Tag:         sv.Canonical(),
				Name:        name,
				PublishedAt: r.PublishedAt,
				Prerelease:  r.Prerelease,
				Body:        r.Body,
				AssetName:   asset.Name,
				AssetSize:   asset.Size,
			},
		})
	}

	sort.Slice(ranked, func(i, j int) bool {
		return ranked[i].sv.Compare(ranked[j].sv) > 0
	})

	items := make([]entity.ReleaseSummary, 0, len(ranked))
	for _, r := range ranked {
		items = append(items, r.summary)
	}

	var latest string
	if len(items) > 0 {
		latest = items[0].Tag
	}

	return &entity.ReleaseCheckResult{
		CurrentVersion: s.current.Version,
		LatestVersion:  latest,
		HasUpdate:      !isDev && len(items) > 0,
		UseProxy:       useProxy,
		CheckedAt:      checkedAt,
		Source:         source,
		Items:          items,
	}
}

func (s *Service) findUpgradeTarget(releases []entity.ReleaseInfo, targetTag string) (entity.ReleaseInfo, entity.ReleaseAsset, bool) {
	targetSV, err := version.ParseSemver(targetTag)
	if err != nil {
		return entity.ReleaseInfo{}, entity.ReleaseAsset{}, false
	}
	for _, r := range releases {
		if r.Draft {
			continue
		}
		if r.Prerelease && !s.opts.AllowPrerelease {
			continue
		}
		sv, parseErr := version.ParseSemver(r.Tag)
		if parseErr != nil || sv.Compare(targetSV) != 0 {
			continue
		}
		asset, ok := findMatchingAsset(r.Assets, s.current.OS, s.current.Arch)
		if !ok {
			continue
		}
		return r, asset, true
	}
	return entity.ReleaseInfo{}, entity.ReleaseAsset{}, false
}

func findMatchingAsset(assets []entity.ReleaseAsset, targetOS, targetArch string) (entity.ReleaseAsset, bool) {
	for _, a := range assets {
		if a.OS == targetOS && a.Arch == targetArch {
			return a, true
		}
	}
	return entity.ReleaseAsset{}, false
}

func (s *Service) setStage(stage entity.UpdateStage, downloaded, total int64, pct int, msg string) {
	s.mu.Lock()
	s.status.Stage = stage
	if downloaded >= 0 {
		s.status.DownloadedBytes = downloaded
	}
	if total >= 0 {
		s.status.TotalBytes = total
	}
	if pct >= 0 {
		s.status.ProgressPercent = pct
	}
	s.status.Message = msg
	s.status.UpdatedAt = s.now()
	s.mu.Unlock()
}

func (s *Service) updateDownloadProgress(downloaded, total int64) {
	pct := 0
	if total > 0 {
		pct = int(downloaded * 100 / total)
		if pct > 100 {
			pct = 100
		}
		if pct < 0 {
			pct = 0
		}
	}
	s.mu.Lock()
	if s.status.Stage == entity.UpdateStageDownloading {
		s.status.DownloadedBytes = downloaded
		if total > 0 {
			s.status.TotalBytes = total
		}
		s.status.ProgressPercent = pct
		s.status.UpdatedAt = s.now()
	}
	s.mu.Unlock()
}
