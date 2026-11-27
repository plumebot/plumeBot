package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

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

// checkConfigReadOnly 以纯只读方式委托 config.CheckFile 校验指定配置文件。
func checkConfigReadOnly(path string) error {
	return config.CheckFile(path)
}
