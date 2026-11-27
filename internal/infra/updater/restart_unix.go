//go:build !windows

package updater

import "syscall"

// ExecRestart 在 Unix/Linux 下释放完进程资源后直接原地替换当前进程映像（PID 不变）。
func ExecRestart(exePath string, args, env []string) error {
	return syscall.Exec(exePath, args, env)
}
