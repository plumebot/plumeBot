// Package updater 提供自更新元数据拉取、校验解压、预检与文件替换能力。
package updater

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"plumebot/internal/domain/entity"
	"plumebot/pkg/config"
	"plumebot/pkg/logger"
)

const (
	defaultAPIBaseURL        = "https://api.github.com"
	defaultWebBaseURL        = "https://github.com"
	defaultMaxBinaryBytes    = 200 << 20 // 200 MiB
	defaultMaxWebTotalBytes  = 50 << 20  // 50 MiB
	defaultMaxWebFiles       = 1000
	apiRequestTimeout        = 15 * time.Second
	defaultStreamIdleTimeout = 30 * time.Second
	precheckCmdTimeout       = 5 * time.Second
	webRenameRetries         = 5
	webRenameRetryInterval   = 100 * time.Millisecond
)

// Config 配置自更新器的仓库、网络与解压限制参数。
type Config struct {
	Repo               string
	ProxyURL           string
	BuiltinProxyPrefix string
	Mirrors            []string
	AllowPrerelease    bool
	ConfigPath         string
	DataDir            string
	WebDir             string
	APIBaseURL         string
	WebBaseURL         string
	ExecutablePath     string
	MaxBinaryBytes     int64
	MaxWebTotalBytes   int64
	MaxWebFiles        int
	StreamIdleTimeout  time.Duration
}

// Updater 执行自更新检查、下载、校验、预检与原子替换。
type Updater struct {
	cfg                    Config
	repo                   string
	apiBaseURL             string
	webBaseURL             string
	builtinProxy           string
	mirrors                []string
	allowPrerelease        bool
	exePath                string
	webDir                 string
	maxBinaryBytes         int64
	maxWebTotalBytes       int64
	maxWebFiles            int
	streamIdleTimeout      time.Duration
	apiClient              *http.Client
	dlClient               *http.Client
	noRedirectClient       *http.Client
	directAPIClient        *http.Client
	directDLClient         *http.Client
	directNoRedirectClient *http.Client
}

// New 构造 Updater 并校验代理与目标路径配置。
func New(cfg Config) (*Updater, error) {
	repo := strings.TrimSpace(cfg.Repo)
	if repo == "" {
		repo = config.DefaultUpdateRepo
	}

	apiBase := strings.TrimRight(strings.TrimSpace(cfg.APIBaseURL), "/")
	if apiBase == "" {
		apiBase = defaultAPIBaseURL
	}
	webBase := strings.TrimRight(strings.TrimSpace(cfg.WebBaseURL), "/")
	if webBase == "" {
		webBase = defaultWebBaseURL
	}

	maxBytes := cfg.MaxBinaryBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxBinaryBytes
	}
	maxWebBytes := cfg.MaxWebTotalBytes
	if maxWebBytes <= 0 {
		maxWebBytes = defaultMaxWebTotalBytes
	}
	maxWebFiles := cfg.MaxWebFiles
	if maxWebFiles <= 0 {
		maxWebFiles = defaultMaxWebFiles
	}
	streamIdleTimeout := cfg.StreamIdleTimeout
	if streamIdleTimeout <= 0 {
		streamIdleTimeout = defaultStreamIdleTimeout
	}

	builtinProxy := strings.TrimSpace(cfg.BuiltinProxyPrefix)
	if builtinProxy == "" {
		builtinProxy = config.DefaultUpdateProxyPrefix
	}
	if !strings.HasSuffix(builtinProxy, "/") {
		builtinProxy += "/"
	}

	var mirrors []string
	for _, m := range cfg.Mirrors {
		trimmed := strings.TrimSpace(m)
		if trimmed == "" {
			continue
		}
		if !strings.HasSuffix(trimmed, "/") {
			trimmed += "/"
		}
		mirrors = append(mirrors, trimmed)
	}

	exePath := strings.TrimSpace(cfg.ExecutablePath)
	if exePath == "" {
		resolved, err := resolveCurrentExecutable()
		if err != nil {
			return nil, fmt.Errorf("解析当前可执行文件路径失败: %w", err)
		}
		exePath = resolved
	} else {
		abs, err := filepath.Abs(exePath)
		if err == nil {
			exePath = abs
		}
	}

	webDir := strings.TrimSpace(cfg.WebDir)
	if webDir == "" {
		webDir = filepath.Join(filepath.Dir(exePath), config.DefaultAdminWebDir)
	} else if abs, err := filepath.Abs(webDir); err == nil {
		webDir = abs
	}
	if err := validateTargetWebDir(webDir, exePath, cfg.DataDir, cfg.ConfigPath); err != nil {
		return nil, err
	}

	newTransport := func() *http.Transport {
		return &http.Transport{
			DialContext: (&net.Dialer{
				Timeout:   10 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 15 * time.Second,
			IdleConnTimeout:       60 * time.Second,
		}
	}

	directTransport := newTransport()
	transport := newTransport()
	if proxyRaw := strings.TrimSpace(cfg.ProxyURL); proxyRaw != "" {
		proxyURL, err := url.Parse(proxyRaw)
		if err != nil || proxyURL.Host == "" {
			return nil, fmt.Errorf("解析更新代理地址失败: %s", RedactURL(proxyRaw))
		}
		scheme := strings.ToLower(proxyURL.Scheme)
		switch scheme {
		case "http", "https", "socks5", "socks5h":
			transport.Proxy = http.ProxyURL(proxyURL)
		default:
			return nil, fmt.Errorf("不支持的更新代理协议 %q", proxyURL.Scheme)
		}
	} else {
		transport.Proxy = http.ProxyFromEnvironment
	}

	return &Updater{
		cfg:               cfg,
		repo:              repo,
		apiBaseURL:        apiBase,
		webBaseURL:        webBase,
		builtinProxy:      builtinProxy,
		mirrors:           mirrors,
		allowPrerelease:   cfg.AllowPrerelease,
		exePath:           exePath,
		webDir:            webDir,
		maxBinaryBytes:    maxBytes,
		maxWebTotalBytes:  maxWebBytes,
		maxWebFiles:       maxWebFiles,
		streamIdleTimeout: streamIdleTimeout,
		apiClient: &http.Client{
			Transport: transport,
			Timeout:   apiRequestTimeout,
		},
		dlClient: &http.Client{
			Transport: transport,
		},
		noRedirectClient: &http.Client{
			Transport: transport,
			Timeout:   apiRequestTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		directAPIClient: &http.Client{
			Transport: directTransport,
			Timeout:   apiRequestTimeout,
		},
		directDLClient: &http.Client{
			Transport: directTransport,
		},
		directNoRedirectClient: &http.Client{
			Transport: directTransport,
			Timeout:   apiRequestTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

// CheckWritable 检查程序目录与前端父目录是否可写。
func (u *Updater) CheckWritable() error {
	exeDir := filepath.Dir(u.exePath)
	if err := probeDirWritable(exeDir, "程序目录"); err != nil {
		return err
	}
	webParent := filepath.Dir(u.webDir)
	if webParent != exeDir {
		if err := os.MkdirAll(webParent, 0o755); err != nil {
			return fmt.Errorf("创建前端父目录 %s 失败（无法执行自更新）: %w", webParent, err)
		}
		if err := probeDirWritable(webParent, "前端父目录"); err != nil {
			return err
		}
	}
	return nil
}

func probeDirWritable(dir, label string) error {
	f, err := os.CreateTemp(dir, ".plumebot-perm-*")
	if err != nil {
		return fmt.Errorf("%s %s 不可写（无法执行自更新）: %w", label, dir, err)
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return nil
}

// Precheck 校验暂存前端入口并干跑新二进制预检。
func (u *Updater) Precheck(ctx context.Context, staged entity.StagedUpdate) error {
	cleanup := func() {
		cleanupStagedUpdate(staged)
	}

	if err := validateStagedWebDir(staged.WebDirPath); err != nil {
		cleanup()
		return err
	}

	verCtx, cancelVer := context.WithTimeout(ctx, precheckCmdTimeout)
	defer cancelVer()
	verCmd := exec.CommandContext(verCtx, staged.BinaryPath, "--version")
	if out, err := verCmd.CombinedOutput(); err != nil {
		cleanup()
		return fmt.Errorf("新版本 --version 预检失败: %w (%s)", err, strings.TrimSpace(string(out)))
	}

	if cfgPath := strings.TrimSpace(u.cfg.ConfigPath); cfgPath != "" {
		if _, err := os.Stat(cfgPath); err == nil {
			cfgCtx, cancelCfg := context.WithTimeout(ctx, precheckCmdTimeout)
			defer cancelCfg()
			cfgCmd := exec.CommandContext(cfgCtx, staged.BinaryPath, "--check-config", cfgPath)
			if out, err := cfgCmd.CombinedOutput(); err != nil {
				cleanup()
				return fmt.Errorf("新版本 --check-config 预检失败: %w (%s)", err, strings.TrimSpace(string(out)))
			}
		}
	}

	return nil
}

// Apply 替换前端目录与可执行文件，失败时联动回滚，并写入更新待补全标记。
func (u *Updater) Apply(staged entity.StagedUpdate, fromVersion, toVersion string) error {
	if err := applyUpdateFiles(u.exePath, u.webDir, staged, runtime.GOOS == "windows", os.Rename); err != nil {
		cleanupStagedUpdate(staged)
		return err
	}
	if dataDir := strings.TrimSpace(u.cfg.DataDir); dataDir != "" {
		if err := config.WriteUpdatePending(dataDir, fromVersion, toVersion); err != nil {
			return fmt.Errorf("文件已替换，但写入更新标记失败: %w", err)
		}
	}
	return nil
}

func (u *Updater) ExecutablePath() string {
	return u.exePath
}

// CleanupOldExecutable 清理默认目录下更新遗留的旧二进制与前端暂存目录。
func CleanupOldExecutable() {
	exePath, err := resolveCurrentExecutable()
	if err != nil {
		return
	}
	exeDir := filepath.Dir(exePath)
	oldPath := exePath + ".old"
	if _, err := os.Stat(oldPath); err == nil {
		var removed bool
		for i := 0; i < 5; i++ {
			if err := os.Remove(oldPath); err == nil || errors.Is(err, os.ErrNotExist) {
				removed = true
				break
			}
			time.Sleep(150 * time.Millisecond)
		}
		if !removed {
			logger.Debug("清理更新遗留旧文件未完成（将在下次启动重试）", logger.S("path", oldPath))
		}
	}
	_ = os.Remove(exePath + ".new")

	oldWeb := filepath.Join(exeDir, config.DefaultAdminWebDir+".old")
	if _, err := os.Stat(oldWeb); err == nil {
		if err := os.RemoveAll(oldWeb); err != nil {
			logger.Debug("清理更新遗留旧前端目录未完成", logger.S("path", oldWeb), logger.Err(err))
		}
	}
	_ = os.RemoveAll(filepath.Join(exeDir, "."+config.DefaultAdminWebDir+".new"))
}

// CleanupWebResiduals 清理自定义前端目录的更新残留文件。
func CleanupWebResiduals(configuredWebDir string) {
	trimmed := strings.TrimSpace(configuredWebDir)
	if trimmed == "" {
		return
	}
	cleaned := filepath.Clean(trimmed)
	if cleaned == "." || cleaned == ".." {
		return
	}
	absWeb, err := filepath.Abs(cleaned)
	if err != nil || filepath.Dir(absWeb) == absWeb {
		return
	}
	if info, err := os.Stat(absWeb); err != nil || !info.IsDir() {
		return
	}
	oldWeb := absWeb + ".old"
	if _, err := os.Stat(oldWeb); err == nil {
		if err := os.RemoveAll(oldWeb); err != nil {
			logger.Debug("清理更新遗留旧前端目录未完成", logger.S("path", oldWeb), logger.Err(err))
		}
	}
	_ = os.RemoveAll(filepath.Join(filepath.Dir(absWeb), "."+filepath.Base(absWeb)+".new"))
}

func validateTargetWebDir(webDir, exePath, dataDir, configPath string) error {
	absWeb := filepath.Clean(webDir)
	if filepath.Dir(absWeb) == absWeb {
		return fmt.Errorf("目标前端目录不能为根目录 %q", webDir)
	}
	if strings.TrimSpace(exePath) != "" {
		if absExe, err := filepath.Abs(exePath); err == nil && isSameOrParentPath(absWeb, absExe) {
			return fmt.Errorf("目标前端目录 %q 不能包含当前可执行文件", webDir)
		}
	}
	if trimmed := strings.TrimSpace(dataDir); trimmed != "" {
		if absData, err := filepath.Abs(trimmed); err == nil && pathsOverlap(absWeb, absData) {
			return fmt.Errorf("目标前端目录 %q 不能与数据目录重叠", webDir)
		}
	}
	if trimmed := strings.TrimSpace(configPath); trimmed != "" {
		if absCfg, err := filepath.Abs(trimmed); err == nil && isSameOrParentPath(absWeb, absCfg) {
			return fmt.Errorf("目标前端目录 %q 不能包含配置文件", webDir)
		}
	}
	return nil
}

func isSameOrParentPath(parent, target string) bool {
	p := filepath.Clean(parent)
	t := filepath.Clean(target)
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
		t = strings.ToLower(t)
	}
	rel, err := filepath.Rel(p, t)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func pathsOverlap(a, b string) bool {
	return isSameOrParentPath(a, b) || isSameOrParentPath(b, a)
}

// RedactURL 对含凭证信息的 URL 做脱敏。
func RedactURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "<invalid-url>"
	}
	return u.Redacted()
}

func (u *Updater) stagedWebDirPath() string {
	return filepath.Join(filepath.Dir(u.webDir), "."+filepath.Base(u.webDir)+".new")
}

func cleanupStagedUpdate(staged entity.StagedUpdate) {
	if staged.BinaryPath != "" {
		_ = os.Remove(staged.BinaryPath)
	}
	if staged.WebDirPath != "" {
		_ = os.RemoveAll(staged.WebDirPath)
	}
}

func validateStagedWebDir(webDirPath string) error {
	if strings.TrimSpace(webDirPath) == "" {
		return fmt.Errorf("暂存前端目录为空")
	}
	indexPath := filepath.Join(webDirPath, "index.html")
	info, err := os.Stat(indexPath)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return fmt.Errorf("更新包前端入口 web/index.html 缺失或为空")
	}
	return nil
}

func resolveCurrentExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
		return resolved, nil
	}
	return exe, nil
}

func applyUpdateFiles(exePath, webDir string, staged entity.StagedUpdate, twoStepOld bool, renameFn func(oldpath, newpath string) error) error {
	oldWebDir, hadOldWeb, err := applyWebDirReplace(webDir, staged.WebDirPath, twoStepOld, renameFn)
	if err != nil {
		return err
	}
	if err := applyBinaryReplace(exePath, staged.BinaryPath, twoStepOld, renameFn); err != nil {
		if rbErr := rollbackWebDir(webDir, oldWebDir, hadOldWeb, renameFn); rbErr != nil {
			return fmt.Errorf("%w；且联动回滚前端目录失败: %v", err, rbErr)
		}
		return err
	}
	_ = os.RemoveAll(oldWebDir)
	return nil
}

func applyWebDirReplace(webDir, stagedWebDir string, retryOnBusy bool, renameFn func(oldpath, newpath string) error) (string, bool, error) {
	oldWebDir := webDir + ".old"
	_ = os.RemoveAll(oldWebDir)

	var hadOldWeb bool
	if _, err := os.Stat(webDir); err == nil {
		if err := renameWithRetry(webDir, oldWebDir, retryOnBusy, renameFn); err != nil {
			return "", false, fmt.Errorf("备份原前端目录为 .old 失败: %w", err)
		}
		hadOldWeb = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", false, fmt.Errorf("检查原前端目录状态失败: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(webDir), 0o755); err != nil {
		if hadOldWeb {
			_ = renameFn(oldWebDir, webDir)
		}
		return "", false, fmt.Errorf("创建前端父目录失败: %w", err)
	}

	if err := renameWithRetry(stagedWebDir, webDir, retryOnBusy, renameFn); err != nil {
		if hadOldWeb {
			if rbErr := renameFn(oldWebDir, webDir); rbErr != nil {
				return "", false, fmt.Errorf("写入新前端目录失败 (%v) 且回滚 .old 失败 (%v)", err, rbErr)
			}
		}
		return "", false, fmt.Errorf("写入新前端目录失败: %w", err)
	}
	return oldWebDir, hadOldWeb, nil
}

func rollbackWebDir(webDir, oldWebDir string, hadOldWeb bool, renameFn func(oldpath, newpath string) error) error {
	_ = os.RemoveAll(webDir)
	if !hadOldWeb {
		return nil
	}
	return renameFn(oldWebDir, webDir)
}

func renameWithRetry(src, dst string, retryOnBusy bool, renameFn func(oldpath, newpath string) error) error {
	attempts := 1
	if retryOnBusy {
		attempts = webRenameRetries
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		err := renameFn(src, dst)
		if err == nil {
			return nil
		}
		lastErr = err
		if i+1 < attempts {
			time.Sleep(webRenameRetryInterval)
		}
	}
	return lastErr
}

func applyBinaryReplace(exePath, stagedPath string, twoStepOld bool, renameFn func(oldpath, newpath string) error) error {
	if !twoStepOld {
		_ = os.Chmod(stagedPath, 0o755)
		if err := renameFn(stagedPath, exePath); err != nil {
			return fmt.Errorf("替换可执行文件失败: %w", err)
		}
		return nil
	}

	oldPath := exePath + ".old"
	_ = os.Remove(oldPath)
	if err := renameFn(exePath, oldPath); err != nil {
		return fmt.Errorf("重命名当前可执行文件为 .old 失败: %w", err)
	}
	if err := renameFn(stagedPath, exePath); err != nil {
		if rbErr := renameFn(oldPath, exePath); rbErr != nil {
			return fmt.Errorf("写入新可执行文件失败 (%v) 且回滚 .old 失败 (%v)", err, rbErr)
		}
		return fmt.Errorf("写入新可执行文件失败（已回滚旧文件）: %w", err)
	}
	return nil
}

func sanitizeNetErr(err error) error {
	if err == nil {
		return nil
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		safe := *ue
		safe.URL = RedactURL(ue.URL)
		return &safe
	}
	return err
}
