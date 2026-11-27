//go:build windows

package updater

import (
	"os"
	"os/exec"
	"syscall"
)

const createNewConsole = 0x00000010

// ExecRestart 在 Windows 下以 CREATE_NEW_CONSOLE 拉起新版进程（兼容双击与命令行启动），随后旧进程退出。
func ExecRestart(exePath string, args, env []string) error {
	var cmdArgs []string
	if len(args) > 1 {
		cmdArgs = args[1:]
	}
	cmd := exec.Command(exePath, cmdArgs...)
	if wd, err := os.Getwd(); err == nil {
		cmd.Dir = wd
	}
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: createNewConsole,
	}
	return cmd.Start()
}
