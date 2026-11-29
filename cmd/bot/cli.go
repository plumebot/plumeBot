package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/viper"

	"plumebot/internal/domain/entity"
	"plumebot/internal/infra/qqbot"
	"plumebot/internal/infra/sqlite"
	"plumebot/pkg/config"
	"plumebot/pkg/version"
)

// handleCLI 处理 --version / --check-config / --bind-platform / --lookup-qqbot-id 等瞬时 CLI 标志。
// 未传任何参数时返回 handled=false，继续执行正常机器人启动流程。
func handleCLI(args []string, stdout, stderr io.Writer) (handled bool, exitCode int) {
	return handleCLIWithPaths(args, stdout, stderr, "config.yaml", "data")
}

func handleCLIWithPaths(args []string, stdout, stderr io.Writer, defaultConfigPath, dataDir string) (handled bool, exitCode int) {
	if len(args) == 0 {
		return false, 0
	}

	fs := flag.NewFlagSet("plumebot", flag.ContinueOnError)
	fs.SetOutput(stderr)
	showVersion := fs.Bool("version", false, "显示版本信息并退出")
	checkConfig := fs.String("check-config", "", "只读校验指定配置文件并退出")
	bindPlatform := fs.String("bind-platform", "", "切换当前 Agent 绑定的 IM 平台（onebot | qqbot）并退出")
	lookupQQBotID := fs.String("lookup-qqbot-id", "", "只读反查 QQBot 800 号段短号或原始 openid 的映射记录并退出")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return true, 0
		}
		return true, 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "未知参数: %s\n", strings.Join(fs.Args(), " "))
		return true, 2
	}

	var hasCheckConfig, hasBindPlatform, hasLookupQQBotID bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "check-config":
			hasCheckConfig = true
		case "bind-platform":
			hasBindPlatform = true
		case "lookup-qqbot-id":
			hasLookupQQBotID = true
		}
	})

	activeFlags := 0
	if *showVersion {
		activeFlags++
	}
	if hasCheckConfig {
		activeFlags++
	}
	if hasBindPlatform {
		activeFlags++
	}
	if hasLookupQQBotID {
		activeFlags++
	}
	if activeFlags > 1 {
		fmt.Fprintln(stderr, "参数冲突: --version、--check-config、--bind-platform、--lookup-qqbot-id 不能同时使用")
		return true, 2
	}

	if *showVersion {
		fmt.Fprintln(stdout, version.Current().String())
		return true, 0
	}

	if hasCheckConfig {
		path := strings.TrimSpace(*checkConfig)
		if path == "" {
			fmt.Fprintln(stderr, "配置校验失败: --check-config 路径不能为空")
			return true, 2
		}
		if err := checkConfigReadOnly(path); err != nil {
			fmt.Fprintf(stderr, "配置校验失败: %v\n", err)
			return true, 1
		}
		fmt.Fprintf(stdout, "配置校验通过: %s\n", path)
		return true, 0
	}

	if hasBindPlatform {
		target := strings.TrimSpace(*bindPlatform)
		if target == "" {
			fmt.Fprintln(stderr, "绑定平台失败: --bind-platform 平台名不能为空")
			return true, 2
		}
		if err := runBindPlatformCLI(defaultConfigPath, dataDir, target, stdout); err != nil {
			fmt.Fprintf(stderr, "绑定平台失败: %v\n", err)
			return true, 1
		}
		return true, 0
	}

	if hasLookupQQBotID {
		query := strings.TrimSpace(*lookupQQBotID)
		if query == "" {
			fmt.Fprintln(stderr, "反查 QQBot ID 失败: --lookup-qqbot-id 参数不能为空")
			return true, 2
		}
		if err := runLookupQQBotIDCLI(dataDir, query, stdout); err != nil {
			fmt.Fprintf(stderr, "反查 QQBot ID 失败: %v\n", err)
			return true, 1
		}
		return true, 0
	}

	return false, 0
}

// checkConfigReadOnly 以纯只读方式委托 config.CheckFile 校验指定配置文件。
func checkConfigReadOnly(path string) error {
	return config.CheckFile(path)
}

// runBindPlatformCLI 优先从主库读取当前活跃 Agent（agents WHERE is_active = 1）；
// 若尚无 DB 记录（全新库或未迁库），回退读取配置文件中的 agent.name（文件不存在或为空时兜底 DefaultAgentName），
// 执行平台绑定切换并输出提示。
func runBindPlatformCLI(configPath, dataDir, targetPlatform string, stdout io.Writer) error {
	target := strings.TrimSpace(targetPlatform)
	if !isSupportedPlatform(target) {
		return fmt.Errorf("不支持的平台 %q（仅允许 %s）", targetPlatform, strings.Join(supportedPlatforms, " 或 "))
	}

	cfgAgentName, cfgBotPlatform, err := readBindConfigContext(configPath)
	if err != nil {
		return err
	}

	store, err := sqlite.Open(dataDir)
	if err != nil {
		return fmt.Errorf("打开数据库失败: %w", err)
	}
	defer store.Close()

	ctx := context.Background()
	agentName := cfgAgentName
	if active, err := store.GetActiveAgent(ctx); err == nil {
		if trimmed := strings.TrimSpace(active.Name); trimmed != "" {
			agentName = trimmed
		}
	} else if !errors.Is(err, entity.ErrNotFound) {
		return fmt.Errorf("查询当前活跃 Agent 失败: %w", err)
	}

	res, err := switchAgentPlatform(ctx, store, agentName, target)
	if err != nil {
		return err
	}

	if res.Changed {
		fmt.Fprintf(stdout, "Agent %q 绑定平台已更新: %s -> %s（已清理未执行定时计划 %d 条，请重启机器人使更改生效）\n",
			res.Agent, res.PrevPlatform, res.Platform, res.ClearedSchedules)
	} else {
		fmt.Fprintf(stdout, "Agent %q 绑定平台保持为 %s（未发生跨平台切换，清理未执行定时计划 0 条；如需生效请重启机器人）\n",
			res.Agent, res.Platform)
	}
	if target != entity.PlatformQQBot && strings.TrimSpace(cfgBotPlatform) == entity.PlatformQQBot {
		fmt.Fprintln(stdout, "提示: 检测到配置文件中仍显式设置了 bot.platform=qqbot；若后续移除 QQBot 凭证，请同步将其置空或改为 onebot，以免启动或自更新预检失败。")
	}
	if defReg, err := newDefaultConnectorRegistry(); err == nil && !slices.Contains(defReg.Platforms(), target) {
		fmt.Fprintf(stdout, "注意: 当前版本尚未注册 %q 连接器实现（已注册: %s），在连接器接入前直接启动会报错；可随时执行 --bind-platform %s 切回。\n",
			target, strings.Join(defReg.Platforms(), ", "), entity.PlatformOneBot)
	}
	return nil
}

// readBindConfigContext 只读提取 configPath 中的 agent.name 与 bot.platform；
// 文件不存在或 agent.name 为空时均兜底 config.DefaultAgentName，绝不在 CLI 运维命令中创建默认配置文件。
func readBindConfigContext(configPath string) (agentName string, botPlatform string, err error) {
	info, err := os.Stat(configPath)
	if errors.Is(err, os.ErrNotExist) {
		return config.DefaultAgentName, "", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("读取配置文件状态失败: %w", err)
	}
	if info.IsDir() {
		return "", "", fmt.Errorf("%s 是目录而非配置文件", configPath)
	}

	v := viper.New()
	v.SetConfigFile(configPath)
	if err := v.ReadInConfig(); err != nil {
		return "", "", fmt.Errorf("解析配置文件 %s 失败: %w", configPath, err)
	}
	var partial struct {
		Bot   config.BotConfig   `mapstructure:"bot"`
		Agent config.AgentConfig `mapstructure:"agent"`
	}
	if err := v.Unmarshal(&partial); err != nil {
		return "", "", fmt.Errorf("解析配置文件 %s 的 agent/bot 段失败: %w", configPath, err)
	}
	name := strings.TrimSpace(partial.Agent.Name)
	if name == "" {
		name = config.DefaultAgentName
	}
	return name, strings.TrimSpace(partial.Bot.Platform), nil
}

// runLookupQQBotIDCLI 以纯只读方式打开 dataDir/qqbot_idmap.db 并双向查询 800 号段短号或原始 openid。
// 当映射库尚不存在时输出提示并正常退出（exit 0），绝不创建目录或数据库文件。
func runLookupQQBotIDCLI(dataDir, query string, stdout io.Writer) error {
	query = strings.TrimSpace(query)
	idmap, err := qqbot.OpenIDMapReadOnly(dataDir)
	if errors.Is(err, entity.ErrNotFound) {
		fmt.Fprintf(stdout, "未找到映射记录: %s（qqbot_idmap.db 尚未生成）\n", query)
		return nil
	}
	if err != nil {
		return err
	}
	defer idmap.Close()

	if kind, openid, ok := idmap.LookupOpenID(query); ok {
		fmt.Fprintf(stdout, "short_id=%s kind=%s openid=%s\n", query, kind, openid)
		return nil
	}

	records, err := idmap.LookupByOpenID(query)
	if err != nil {
		return err
	}
	if len(records) == 0 {
		fmt.Fprintf(stdout, "未找到映射记录: %s\n", query)
		return nil
	}
	for _, rec := range records {
		fmt.Fprintf(stdout, "short_id=%s kind=%s openid=%s\n", rec.ShortID, rec.Kind, rec.OpenID)
	}
	return nil
}
