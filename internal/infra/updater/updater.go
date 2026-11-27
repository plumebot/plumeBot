// Package updater 实现自更新基础设施：GitHub Release/镜像元数据获取、流式下载、
// SHA256 校验、安全解压、子进程预检以及跨平台二进制替换与重启。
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

	"plumebot/internal/domain"
	"plumebot/pkg/config"
	"plumebot/pkg/logger"
)

const (
	defaultAPIBaseURL     = "https://api.github.com"
	defaultWebBaseURL     = "https://github.com"
	defaultMaxBinaryBytes = 200 << 20 // 200 MiB 单二进制解压上限
	apiRequestTimeout     = 15 * time.Second
	precheckCmdTimeout    = 5 * time.Second
)

var _ domain.UpdateProvider = (*Updater)(nil)

// Config 描述 Updater 的运行参数。
type Config struct {
	Repo           string
	ProxyURL       string
	Mirrors        []string
	ConfigPath     string
	DataDir        string
	APIBaseURL     string // 测试可覆盖，默认 https://api.github.com
	WebBaseURL     string // 测试可覆盖，默认 https://github.com
	ExecutablePath string // 测试可覆盖，默认解析当前 os.Executable()
	MaxBinaryBytes int64  // 解压字节上限，≤0 默认 200 MiB
}

// Updater 实现 domain.UpdateProvider。
type Updater struct {
	cfg              Config
	repo             string
	apiBaseURL       string
	webBaseURL       string
	mirrors          []string
	exePath          string
	maxBinaryBytes   int64
	apiClient        *http.Client
	dlClient         *http.Client
	noRedirectClient *http.Client
}

// New 构造 Updater，校验代理配置并解析当前可执行文件真实路径。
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

	transport := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
		IdleConnTimeout:       60 * time.Second,
	}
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
	}

	return &Updater{
		cfg:            cfg,
		repo:           repo,
		apiBaseURL:     apiBase,
		webBaseURL:     webBase,
		mirrors:        mirrors,
		exePath:        exePath,
		maxBinaryBytes: maxBytes,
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
	}, nil
}

// CheckWritable 探测当前可执行文件所在目录是否可写，无权限时提前失败。
func (u *Updater) CheckWritable() error {
	dir := filepath.Dir(u.exePath)
	f, err := os.CreateTemp(dir, ".plumebot-perm-*")
	if err != nil {
		return fmt.Errorf("程序目录 %s 不可写（无法执行自更新）: %w", dir, err)
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return nil
}

// Precheck 在替换原可执行文件前对新二进制执行子进程干跑预检。
func (u *Updater) Precheck(ctx context.Context, stagedBinPath string) error {
	cleanup := func() {
		_ = os.Remove(stagedBinPath)
	}

	verCtx, cancelVer := context.WithTimeout(ctx, precheckCmdTimeout)
	defer cancelVer()
	verCmd := exec.CommandContext(verCtx, stagedBinPath, "--version")
	if out, err := verCmd.CombinedOutput(); err != nil {
		cleanup()
		return fmt.Errorf("新版本 --version 预检失败: %w (%s)", err, strings.TrimSpace(string(out)))
	}

	if cfgPath := strings.TrimSpace(u.cfg.ConfigPath); cfgPath != "" {
		if _, err := os.Stat(cfgPath); err == nil {
			cfgCtx, cancelCfg := context.WithTimeout(ctx, precheckCmdTimeout)
			defer cancelCfg()
			cfgCmd := exec.CommandContext(cfgCtx, stagedBinPath, "--check-config", cfgPath)
			if out, err := cfgCmd.CombinedOutput(); err != nil {
				cleanup()
				return fmt.Errorf("新版本 --check-config 预检失败: %w (%s)", err, strings.TrimSpace(string(out)))
			}
		}
	}

	return nil
}

// Apply 替换当前可执行文件，并在数据目录写入待补全配置标记。
func (u *Updater) Apply(stagedBinPath, fromVersion, toVersion string) error {
	if err := applyBinaryReplace(u.exePath, stagedBinPath, runtime.GOOS == "windows", os.Rename); err != nil {
		_ = os.Remove(stagedBinPath)
		return err
	}
	if dataDir := strings.TrimSpace(u.cfg.DataDir); dataDir != "" {
		if err := config.WriteUpdatePending(dataDir, fromVersion, toVersion); err != nil {
			return fmt.Errorf("可执行文件已替换，但写入更新标记失败: %w", err)
		}
	}
	return nil
}

// ExecutablePath 返回解析后的目标可执行文件路径。
func (u *Updater) ExecutablePath() string {
	return u.exePath
}

// CleanupOldExecutable 在启动早期清理 Windows 更新遗留的 *.old 文件（非阻塞容错）。
func CleanupOldExecutable() {
	exePath, err := resolveCurrentExecutable()
	if err != nil {
		return
	}
	oldPath := exePath + ".old"
	if _, err := os.Stat(oldPath); errors.Is(err, os.ErrNotExist) {
		return
	}
	for i := 0; i < 5; i++ {
		if err := os.Remove(oldPath); err == nil || errors.Is(err, os.ErrNotExist) {
			return
		}
		time.Sleep(150 * time.Millisecond)
	}
	logger.Debug("清理更新遗留旧文件未完成（将在下次启动重试）", logger.S("path", oldPath))
}

// RedactURL 对含凭证的 URL（如带用户名密码的代理地址）做脱敏，防止密钥入日志或报错。
func RedactURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "<invalid-url>"
	}
	return u.Redacted()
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
