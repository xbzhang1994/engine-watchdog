//go:build !windows

package shell

import (
	"os/exec"
	"syscall"
)

// procAttr 让命令运行在独立会话中(同时也是独立进程组,组长 pid 即 shell 的 pid)。
func procAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }

// killGroup 向整个进程组发送 SIGKILL。
func killGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	_ = cmd.Process.Kill()
}
