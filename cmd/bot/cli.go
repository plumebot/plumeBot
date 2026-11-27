package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/viper"

	"plumebot/pkg/config"
	"plumebot/pkg/version"
)

// handleCLI 处理 --version / --check-config 等瞬时 CLI 标志。
// 未传任何参数时返回 handled=false，继续执行正常机器人启动流程。
func handleCLI(args []string, stdout, stderr io.Writer) (handled bool, exitCode int) {
	if len(args) == 0 {
		return false, 0
	}

	fs := flag.NewFlagSet("plumebot", flag.ContinueOnError)
	fs.SetOutput(stderr)
	showVersion := fs.Bool("version", false, "显示版本信息并退出")
	checkConfig := fs.String("check-config", "", "只读校验指定配置文件并退出")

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

	hasCheckConfig := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "check-config" {
			hasCheckConfig = true
		}
	})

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

	return false, 0
}

// checkConfigReadOnly 以纯只读方式校验配置文件语法、结构体映射与启动硬约束。
// 绝不创建缺失文件、绝不写回磁盘、不初始化日志/SQLite/插件。
func checkConfigReadOnly(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("%s 是目录而非配置文件", path)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return fmt.Errorf("配置文件 %s 为空", path)
	}

	v := viper.New()
	v.SetConfigType("yaml")
	if err := v.ReadConfig(bytes.NewReader(raw)); err != nil {
		return fmt.Errorf("YAML 语法或顶层结构错误: %w", err)
	}

	var cfg config.Config
	if err := v.Unmarshal(&cfg); err != nil {
		return fmt.Errorf("配置字段类型错误: %w", err)
	}

	// 仅在内存中按与 config.Load 一致的规则检查环境变量覆盖（不落盘）。
	for i := range cfg.LLM.Models {
		m := &cfg.LLM.Models[i]
		if m.Name == "" {
			continue
		}
		if key := os.Getenv(config.ModelAPIKeyEnvVar(m.Name)); key != "" {
			m.APIKey = key
		}
	}
	if selfID := os.Getenv(config.EnvSelfID); selfID != "" {
		cfg.Bot.SelfID = selfID
	}

	chat, ok := cfg.LLM.ChatEntry()
	if !ok {
		return fmt.Errorf("llm.models 为空或 chat_model(%q) 未命中任何模型条目", cfg.LLM.ChatModel)
	}
	if strings.TrimSpace(chat.Model) == "" {
		return fmt.Errorf("对话模型条目 %q 的 model 字段不能为空", chat.Name)
	}

	if cfg.Control.Mode != "" && cfg.Control.Mode != "mention" && cfg.Control.Mode != "auto" {
		return fmt.Errorf("control.mode 非法 %q（仅允许 mention 或 auto）", cfg.Control.Mode)
	}

	switch cfg.Log.Level {
	case "", "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("log.level 非法 %q（仅允许 debug/info/warn/error）", cfg.Log.Level)
	}

	return nil
}
