package update

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"plumebot/internal/domain"
	"plumebot/internal/domain/entity"
	"plumebot/pkg/version"
)

type fakeProvider struct {
	fetchFn      func(ctx context.Context) ([]entity.ReleaseInfo, string, error)
	fetchByTagFn func(ctx context.Context, tag string) (*entity.ReleaseInfo, string, error)
	writableFn   func() error
	downloadFn   func(ctx context.Context, tag string, asset entity.ReleaseAsset, onProgress domain.DownloadProgressFunc) (string, string, error)
	verifyFn     func(archivePath, archiveName, expectedSHA256 string) (entity.StagedUpdate, error)
	precheckFn   func(ctx context.Context, staged entity.StagedUpdate) error
	applyFn      func(staged entity.StagedUpdate, fromVersion, toVersion string) error
}

func (f *fakeProvider) FetchReleases(ctx context.Context) ([]entity.ReleaseInfo, string, error) {
	return f.fetchFn(ctx)
}

func (f *fakeProvider) FetchReleaseByTag(ctx context.Context, tag string) (*entity.ReleaseInfo, string, error) {
	if f.fetchByTagFn != nil {
		return f.fetchByTagFn(ctx, tag)
	}
	return nil, "", entity.ErrUpstreamUnavailable
}

func (f *fakeProvider) CheckWritable() error {
	if f.writableFn != nil {
		return f.writableFn()
	}
	return nil
}

func (f *fakeProvider) DownloadArchive(ctx context.Context, tag string, asset entity.ReleaseAsset, onProgress domain.DownloadProgressFunc) (string, string, error) {
	return f.downloadFn(ctx, tag, asset, onProgress)
}

func (f *fakeProvider) VerifyAndExtract(archivePath, archiveName, expectedSHA256 string) (entity.StagedUpdate, error) {
	return f.verifyFn(archivePath, archiveName, expectedSHA256)
}

func (f *fakeProvider) Precheck(ctx context.Context, staged entity.StagedUpdate) error {
	if f.precheckFn != nil {
		return f.precheckFn(ctx, staged)
	}
	return nil
}

func (f *fakeProvider) Apply(staged entity.StagedUpdate, fromVersion, toVersion string) error {
	if f.applyFn != nil {
		return f.applyFn(staged, fromVersion, toVersion)
	}
	return nil
}

func TestVersionInfo(t *testing.T) {
	svcEnabled := NewService(Options{
		Enabled:     true,
		CurrentInfo: version.BuildInfo{Version: "v0.1.0", OS: "linux", Arch: "amd64"},
	}, &fakeProvider{}, nil)
	if vi := svcEnabled.VersionInfo(); !vi.CanUpdate {
		t.Fatalf("正式版本且启用更新时 CanUpdate 应为 true: %+v", vi)
	}

	svcDisabled := NewService(Options{
		Enabled:     false,
		CurrentInfo: version.BuildInfo{Version: "v0.1.0", OS: "linux", Arch: "amd64"},
	}, &fakeProvider{}, nil)
	if vi := svcDisabled.VersionInfo(); vi.CanUpdate || vi.UpdateEnabled {
		t.Fatalf("禁用更新时 CanUpdate 应为 false: %+v", vi)
	}

	svcDev := NewService(Options{
		Enabled:     true,
		CurrentInfo: version.BuildInfo{Version: "dev", OS: "windows", Arch: "amd64"},
	}, &fakeProvider{}, nil)
	if vi := svcDev.VersionInfo(); vi.CanUpdate {
		t.Fatalf("dev 版本禁止覆盖更新: %+v", vi)
	}
}

func TestCheckReleasesFilterSortAndCache(t *testing.T) {
	var calls int32
	prov := &fakeProvider{
		fetchFn: func(ctx context.Context) ([]entity.ReleaseInfo, string, error) {
			atomic.AddInt32(&calls, 1)
			return []entity.ReleaseInfo{
				{Tag: "v0.1.0", Assets: []entity.ReleaseAsset{{Name: "a", OS: "linux", Arch: "amd64", Size: 10}}},
				{Tag: "v0.2.0", Assets: []entity.ReleaseAsset{{Name: "b", OS: "linux", Arch: "amd64", Size: 20}}},
				{Tag: "v0.4.0-rc.1", Prerelease: true, Assets: []entity.ReleaseAsset{{Name: "rc", OS: "linux", Arch: "amd64", Size: 40}}},
				{Tag: "v0.3.0", Draft: true, Assets: []entity.ReleaseAsset{{Name: "draft", OS: "linux", Arch: "amd64", Size: 30}}},
				{Tag: "v0.5.0", Assets: []entity.ReleaseAsset{{Name: "win", OS: "windows", Arch: "amd64", Size: 50}}},
				{Tag: "v0.3.1", Assets: []entity.ReleaseAsset{{Name: "c", OS: "linux", Arch: "amd64", Size: 31}}},
			}, entity.ReleaseSourceGitHubAPI, nil
		},
	}

	svc := NewService(Options{
		Enabled:         true,
		AllowPrerelease: false,
		CurrentInfo:     version.BuildInfo{Version: "v0.1.5", OS: "linux", Arch: "amd64"},
		CacheTTL:        5 * time.Minute,
	}, prov, nil)

	res, err := svc.CheckReleases(context.Background(), false)
	if err != nil {
		t.Fatalf("CheckReleases 失败: %v", err)
	}
	if !res.HasUpdate || res.LatestVersion != "v0.3.1" || len(res.Items) != 2 {
		t.Fatalf("过滤排序结果不符: %+v", res)
	}
	if res.Items[0].Tag != "v0.3.1" || res.Items[1].Tag != "v0.2.0" {
		t.Fatalf("未按 SemVer 降序排列: %+v", res.Items)
	}

	// 命中缓存，不重复请求 provider
	if _, err := svc.CheckReleases(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("缓存期内应只拉取 1 次，实际 %d", got)
	}

	// refresh=true 穿透缓存
	if _, err := svc.CheckReleases(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if got := atomic.LoadInt32(&calls); got != 2 {
		t.Fatalf("refresh=true 应拉取第 2 次，实际 %d", got)
	}

	// dev 版本可看列表但 HasUpdate=false
	svcDev := NewService(Options{
		Enabled:     true,
		CurrentInfo: version.BuildInfo{Version: "dev", OS: "linux", Arch: "amd64"},
	}, prov, nil)
	devRes, err := svcDev.CheckReleases(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if devRes.HasUpdate || len(devRes.Items) == 0 {
		t.Fatalf("dev 版本应可查看列表且 HasUpdate=false: %+v", devRes)
	}
}

func TestStartUpdateLifecycleAndRestart(t *testing.T) {
	restarted := make(chan struct{}, 1)
	var appliedFrom, appliedTo string

	prov := &fakeProvider{
		fetchFn: func(ctx context.Context) ([]entity.ReleaseInfo, string, error) {
			return []entity.ReleaseInfo{
				{
					Tag: "v0.2.0",
					Assets: []entity.ReleaseAsset{
						{Name: "plumebot_v0.2.0_windows_amd64.zip", OS: "windows", Arch: "amd64", Size: 100},
					},
				},
			}, entity.ReleaseSourceGitHubAPI, nil
		},
		downloadFn: func(ctx context.Context, tag string, asset entity.ReleaseAsset, onProgress domain.DownloadProgressFunc) (string, string, error) {
			onProgress(50, 100)
			onProgress(100, 100)
			return "/tmp/pkg.zip", "deadbeef", nil
		},
		verifyFn: func(archivePath, archiveName, expectedSHA256 string) (entity.StagedUpdate, error) {
			return entity.StagedUpdate{BinaryPath: "/tmp/bot.new", WebDirPath: "/tmp/.web.new"}, nil
		},
		applyFn: func(staged entity.StagedUpdate, fromVersion, toVersion string) error {
			appliedFrom, appliedTo = fromVersion, toVersion
			return nil
		},
	}

	svc := NewService(Options{
		Enabled:      true,
		CurrentInfo:  version.BuildInfo{Version: "v0.1.0", OS: "windows", Arch: "amd64"},
		RestartDelay: 5 * time.Millisecond,
	}, prov, func() {
		restarted <- struct{}{}
	})

	st, err := svc.StartUpdate(context.Background(), "admin", "v0.2.0")
	if err != nil {
		t.Fatalf("StartUpdate 失败: %v", err)
	}
	if st.Stage != entity.UpdateStageFetching {
		t.Fatalf("初始阶段应为 fetching，实际 %s", st.Stage)
	}

	select {
	case <-restarted:
	case <-time.After(2 * time.Second):
		t.Fatalf("超时未触发重启回调，当前状态: %+v", svc.Status())
	}

	final := svc.Status()
	if final.Stage != entity.UpdateStageRestarting || final.ProgressPercent != 100 {
		t.Fatalf("终态不符: %+v", final)
	}
	if appliedFrom != "v0.1.0" || appliedTo != "v0.2.0" {
		t.Fatalf("Apply 版本参数不符: %s -> %s", appliedFrom, appliedTo)
	}

	// restarting 状态期间不允许并发再次发起更新
	if _, err := svc.StartUpdate(context.Background(), "admin", "v0.3.0"); !errors.Is(err, entity.ErrUpdateInProgress) {
		t.Fatalf("重启阶段重复触发应返回 ErrUpdateInProgress，实际 %v", err)
	}
}

func TestStartUpdateRejectionsAndFailureRecovery(t *testing.T) {
	t.Run("禁用或dev返回ErrUpdateDisabled", func(t *testing.T) {
		svc := NewService(Options{
			Enabled:     true,
			CurrentInfo: version.BuildInfo{Version: "dev", OS: "linux", Arch: "amd64"},
		}, &fakeProvider{}, nil)
		if _, err := svc.StartUpdate(context.Background(), "admin", "v0.2.0"); !errors.Is(err, entity.ErrUpdateDisabled) {
			t.Fatalf("期望 ErrUpdateDisabled，实际 %v", err)
		}
	})

	t.Run("非法与非升级版本返回ValidationError", func(t *testing.T) {
		svc := NewService(Options{
			Enabled:     true,
			CurrentInfo: version.BuildInfo{Version: "v0.2.0", OS: "linux", Arch: "amd64"},
		}, &fakeProvider{}, nil)
		for _, tag := range []string{"bad", "v0.2.0", "v0.1.0", "v0.3.0-rc.1"} {
			_, err := svc.StartUpdate(context.Background(), "admin", tag)
			var ve *entity.ValidationError
			if !errors.As(err, &ve) {
				t.Errorf("tag=%q 期望 ValidationError，实际 %v", tag, err)
			}
		}
	})

	t.Run("失败转failed后可再次发起更新", func(t *testing.T) {
		var attempts int32
		done := make(chan struct{}, 1)
		prov := &fakeProvider{
			fetchFn: func(ctx context.Context) ([]entity.ReleaseInfo, string, error) {
				if atomic.AddInt32(&attempts, 1) == 1 {
					return nil, "", errors.New("network error")
				}
				return []entity.ReleaseInfo{{
					Tag:    "v0.3.0",
					Assets: []entity.ReleaseAsset{{Name: "a.tar.gz", OS: "linux", Arch: "amd64", Size: 10}},
				}}, entity.ReleaseSourceGitHubAPI, nil
			},
			downloadFn: func(ctx context.Context, tag string, asset entity.ReleaseAsset, onProgress domain.DownloadProgressFunc) (string, string, error) {
				return "/tmp/a.tar.gz", "abc", nil
			},
			verifyFn: func(archivePath, archiveName, expectedSHA256 string) (entity.StagedUpdate, error) {
				return entity.StagedUpdate{BinaryPath: "/tmp/a.new", WebDirPath: "/tmp/.web.new"}, nil
			},
		}

		svc := NewService(Options{
			Enabled:      true,
			CurrentInfo:  version.BuildInfo{Version: "v0.2.0", OS: "linux", Arch: "amd64"},
			RestartDelay: 5 * time.Millisecond,
		}, prov, func() {
			done <- struct{}{}
		})

		if _, err := svc.StartUpdate(context.Background(), "admin", "v0.3.0"); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(2 * time.Second)
		for svc.Status().Stage != entity.UpdateStageFailed && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		if svc.Status().Stage != entity.UpdateStageFailed {
			t.Fatalf("首次失败后应处于 failed 状态，实际 %+v", svc.Status())
		}

		if _, err := svc.StartUpdate(context.Background(), "admin", "v0.3.0"); err != nil {
			t.Fatalf("failed 恢复后应允许重新发起更新: %v", err)
		}
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("二次发起更新超时未完成")
		}
	})
}

func TestStartUpdateMirrorFallbackByTag(t *testing.T) {
	t.Run("镜像仅返回latest时按targetTag兜底升级次新版", func(t *testing.T) {
		restarted := make(chan struct{}, 1)
		var appliedTo string
		prov := &fakeProvider{
			fetchFn: func(ctx context.Context) ([]entity.ReleaseInfo, string, error) {
				return []entity.ReleaseInfo{{
					Tag:    "v0.3.0",
					Assets: []entity.ReleaseAsset{{Name: "plumebot_v0.3.0_windows_amd64.zip", OS: "windows", Arch: "amd64", Size: 100}},
				}}, entity.ReleaseSourceMirror, nil
			},
			fetchByTagFn: func(ctx context.Context, tag string) (*entity.ReleaseInfo, string, error) {
				return &entity.ReleaseInfo{
					Tag:    tag,
					Assets: []entity.ReleaseAsset{{Name: "plumebot_v0.2.0_windows_amd64.zip", OS: "windows", Arch: "amd64", Size: 100}},
				}, entity.ReleaseSourceMirror, nil
			},
			downloadFn: func(ctx context.Context, tag string, asset entity.ReleaseAsset, onProgress domain.DownloadProgressFunc) (string, string, error) {
				return "/tmp/v0.2.0.zip", "abc", nil
			},
			verifyFn: func(archivePath, archiveName, expectedSHA256 string) (entity.StagedUpdate, error) {
				return entity.StagedUpdate{BinaryPath: "/tmp/bot.new", WebDirPath: "/tmp/.web.new"}, nil
			},
			applyFn: func(staged entity.StagedUpdate, fromVersion, toVersion string) error {
				appliedTo = toVersion
				return nil
			},
		}

		svc := NewService(Options{
			Enabled:      true,
			CurrentInfo:  version.BuildInfo{Version: "v0.1.0", OS: "windows", Arch: "amd64"},
			RestartDelay: 5 * time.Millisecond,
		}, prov, func() { restarted <- struct{}{} })

		if _, err := svc.StartUpdate(context.Background(), "admin", "v0.2.0"); err != nil {
			t.Fatalf("StartUpdate 失败: %v", err)
		}
		select {
		case <-restarted:
		case <-time.After(2 * time.Second):
			t.Fatalf("超时未触发重启，当前状态: %+v", svc.Status())
		}
		if appliedTo != "v0.2.0" {
			t.Fatalf("appliedTo = %q, want v0.2.0", appliedTo)
		}
	})

	t.Run("FetchReleases失败时按targetTag兜底升级预发布版", func(t *testing.T) {
		restarted := make(chan struct{}, 1)
		var appliedTo string
		prov := &fakeProvider{
			fetchFn: func(ctx context.Context) ([]entity.ReleaseInfo, string, error) {
				return nil, "", entity.ErrUpstreamUnavailable
			},
			fetchByTagFn: func(ctx context.Context, tag string) (*entity.ReleaseInfo, string, error) {
				return &entity.ReleaseInfo{
					Tag:        tag,
					Prerelease: true,
					Assets:     []entity.ReleaseAsset{{Name: "plumebot_v0.4.0-rc.1_linux_amd64.tar.gz", OS: "linux", Arch: "amd64", Size: 100}},
				}, entity.ReleaseSourceMirror, nil
			},
			downloadFn: func(ctx context.Context, tag string, asset entity.ReleaseAsset, onProgress domain.DownloadProgressFunc) (string, string, error) {
				return "/tmp/rc.tar.gz", "abc", nil
			},
			verifyFn: func(archivePath, archiveName, expectedSHA256 string) (entity.StagedUpdate, error) {
				return entity.StagedUpdate{BinaryPath: "/tmp/bot.new", WebDirPath: "/tmp/.web.new"}, nil
			},
			applyFn: func(staged entity.StagedUpdate, fromVersion, toVersion string) error {
				appliedTo = toVersion
				return nil
			},
		}

		svc := NewService(Options{
			Enabled:         true,
			AllowPrerelease: true,
			CurrentInfo:     version.BuildInfo{Version: "v0.3.0", OS: "linux", Arch: "amd64"},
			RestartDelay:    5 * time.Millisecond,
		}, prov, func() { restarted <- struct{}{} })

		if _, err := svc.StartUpdate(context.Background(), "admin", "v0.4.0-rc.1"); err != nil {
			t.Fatalf("StartUpdate 失败: %v", err)
		}
		select {
		case <-restarted:
		case <-time.After(2 * time.Second):
			t.Fatalf("超时未触发重启，当前状态: %+v", svc.Status())
		}
		if appliedTo != "v0.4.0-rc.1" {
			t.Fatalf("appliedTo = %q, want v0.4.0-rc.1", appliedTo)
		}
	})
}

func TestRequestRestartAndUpdateMutex(t *testing.T) {
	t.Run("dev版本且禁用更新时仍支持一键优雅重启并阻止并发", func(t *testing.T) {
		restarted := make(chan struct{}, 2)
		svc := NewService(Options{
			Enabled:      false,
			CurrentInfo:  version.BuildInfo{Version: "dev", OS: "linux", Arch: "amd64"},
			RestartDelay: 5 * time.Millisecond,
		}, nil, func() {
			restarted <- struct{}{}
		})

		if err := svc.RequestRestart(context.Background(), "admin"); err != nil {
			t.Fatalf("RequestRestart 应允许 dev/禁用更新环境触发重启, 实际: %v", err)
		}
		if st := svc.Status(); st.Stage != entity.UpdateStageRestarting {
			t.Fatalf("触发重启后状态应为 restarting, 实际: %+v", st)
		}

		// 重启进行中禁止重复触发重启或并发发起在线更新。
		if err := svc.RequestRestart(context.Background(), "admin"); !errors.Is(err, entity.ErrUpdateInProgress) {
			t.Fatalf("重启进行中重复触发应返回 ErrUpdateInProgress, 实际: %v", err)
		}

		select {
		case <-restarted:
		case <-time.After(2 * time.Second):
			t.Fatal("超时未调用 onRestart 回调")
		}
	})

	t.Run("未配置onRestart句柄时返回ErrUpdateDisabled", func(t *testing.T) {
		svc := NewService(Options{
			Enabled:     true,
			CurrentInfo: version.BuildInfo{Version: "v0.1.0", OS: "linux", Arch: "amd64"},
		}, nil, nil)
		if err := svc.RequestRestart(context.Background(), "admin"); !errors.Is(err, entity.ErrUpdateDisabled) {
			t.Fatalf("未配置回调应返回 ErrUpdateDisabled, 实际: %v", err)
		}
	})

	t.Run("在线更新进行中拒绝RequestRestart并阻止重启期间StartUpdate", func(t *testing.T) {
		releaseFetch := make(chan struct{})
		prov := &fakeProvider{
			fetchFn: func(ctx context.Context) ([]entity.ReleaseInfo, string, error) {
				<-releaseFetch
				return nil, "", errors.New("aborted")
			},
		}
		svc := NewService(Options{
			Enabled:      true,
			CurrentInfo:  version.BuildInfo{Version: "v0.1.0", OS: "linux", Arch: "amd64"},
			RestartDelay: 5 * time.Millisecond,
		}, prov, func() {})

		if _, err := svc.StartUpdate(context.Background(), "admin", "v0.2.0"); err != nil {
			t.Fatalf("StartUpdate 失败: %v", err)
		}
		if err := svc.RequestRestart(context.Background(), "admin"); !errors.Is(err, entity.ErrUpdateInProgress) {
			t.Fatalf("更新进行中触发重启应返回 ErrUpdateInProgress, 实际: %v", err)
		}
		close(releaseFetch)

		deadline := time.Now().Add(2 * time.Second)
		for svc.Status().Stage != entity.UpdateStageFailed && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}

		// 更新失败后恢复空闲，此时允许触发重启；进入重启中后禁止 StartUpdate。
		if err := svc.RequestRestart(context.Background(), "admin"); err != nil {
			t.Fatalf("更新失败恢复后应允许触发重启, 实际: %v", err)
		}
		if _, err := svc.StartUpdate(context.Background(), "admin", "v0.2.0"); !errors.Is(err, entity.ErrUpdateInProgress) {
			t.Fatalf("重启进行中触发 StartUpdate 应返回 ErrUpdateInProgress, 实际: %v", err)
		}
	})
}

func TestUseProxyDefaultCacheIsolationAndReuse(t *testing.T) {
	var (
		fetchCalls      int32
		lastFetchProxy  bool
		lastFetchHasFlg bool
		dlProxyCh       = make(chan bool, 1)
		restarted       = make(chan struct{}, 1)
	)

	prov := &fakeProvider{
		fetchFn: func(ctx context.Context) ([]entity.ReleaseInfo, string, error) {
			atomic.AddInt32(&fetchCalls, 1)
			lastFetchProxy, lastFetchHasFlg = domain.UpdateProxyFrom(ctx)
			src := entity.ReleaseSourceGitHubAPI
			if lastFetchProxy {
				src = entity.ReleaseSourceMirror
			}
			return []entity.ReleaseInfo{
				{
					Tag: "v0.2.0",
					Assets: []entity.ReleaseAsset{
						{Name: "plumebot_v0.2.0_linux_amd64.tar.gz", OS: "linux", Arch: "amd64", Size: 100},
					},
				},
			}, src, nil
		},
		downloadFn: func(ctx context.Context, tag string, asset entity.ReleaseAsset, onProgress domain.DownloadProgressFunc) (string, string, error) {
			v, ok := domain.UpdateProxyFrom(ctx)
			if !ok {
				t.Errorf("DownloadArchive 上下文未携带 useProxy")
			}
			dlProxyCh <- v
			return "/tmp/pkg.tar.gz", "deadbeef", nil
		},
		verifyFn: func(archivePath, archiveName, expectedSHA256 string) (entity.StagedUpdate, error) {
			return entity.StagedUpdate{BinaryPath: "/tmp/bot.new", WebDirPath: "/tmp/.web.new"}, nil
		},
	}

	svc := NewService(Options{
		Enabled:      true,
		CurrentInfo:  version.BuildInfo{Version: "v0.1.1", OS: "linux", Arch: "amd64"},
		CacheTTL:     5 * time.Minute,
		RestartDelay: 5 * time.Millisecond,
	}, prov, func() { restarted <- struct{}{} })

	// 1. 默认开启代理。
	if vi := svc.VersionInfo(); !vi.UseProxy {
		t.Fatalf("默认 VersionInfo().UseProxy 应为 true, 实际 %+v", vi)
	}

	// 2. 不传 useProxy 时默认按 true 请求并缓存。
	res1, err := svc.CheckReleases(context.Background(), false)
	if err != nil {
		t.Fatalf("CheckReleases(default) 失败: %v", err)
	}
	if !res1.UseProxy || !lastFetchHasFlg || !lastFetchProxy {
		t.Fatalf("默认检查应透传 useProxy=true: res=%+v flag=(%v,%v)", res1, lastFetchProxy, lastFetchHasFlg)
	}
	if got := atomic.LoadInt32(&fetchCalls); got != 1 {
		t.Fatalf("期望 fetchCalls=1, 实际 %d", got)
	}

	// 3. 切换为 useProxy=false 时应自动穿透缓存并同步当前状态。
	res2, err := svc.CheckReleases(domain.WithUpdateProxy(context.Background(), false), false)
	if err != nil {
		t.Fatalf("CheckReleases(useProxy=false) 失败: %v", err)
	}
	if res2.UseProxy || lastFetchProxy {
		t.Fatalf("切为直连后应透传 useProxy=false: res=%+v lastFetchProxy=%v", res2, lastFetchProxy)
	}
	if got := atomic.LoadInt32(&fetchCalls); got != 2 {
		t.Fatalf("切换代理状态后应穿透旧通道缓存，期望 fetchCalls=2，实际 %d", got)
	}
	if vi := svc.VersionInfo(); vi.UseProxy {
		t.Fatalf("切换为 false 后 VersionInfo().UseProxy 应同步为 false")
	}

	// 4. 立刻以同通道（useProxy=false）发起 StartUpdate，应直接复用有效缓存不再重复 FetchReleases。
	st, err := svc.StartUpdate(domain.WithUpdateProxy(context.Background(), false), "mife", "v0.2.0")
	if err != nil {
		t.Fatalf("StartUpdate 失败: %v", err)
	}
	if st.UseProxy {
		t.Fatalf("StartUpdate 返回状态 UseProxy 应为 false: %+v", st)
	}
	select {
	case dlProxy := <-dlProxyCh:
		if dlProxy {
			t.Fatalf("DownloadArchive 收到的 useProxy 应为 false")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("超时未收到 DownloadArchive 调用")
	}
	select {
	case <-restarted:
	case <-time.After(2 * time.Second):
		t.Fatalf("超时未触发重启，当前状态: %+v", svc.Status())
	}
	if got := atomic.LoadInt32(&fetchCalls); got != 2 {
		t.Fatalf("StartUpdate 复用同通道有效缓存后不应重复 FetchReleases，期望 2，实际 %d", got)
	}
}
