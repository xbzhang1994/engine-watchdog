//go:build windows

package shell

import (
	"os/exec"
	"syscall"
)

// 看门狗只在 Linux 上运行。这里仅为让项目能在 Windows 开发机上编译和跑不依赖 shell 的单元测试。

func procAttr() *syscall.SysProcAttr { return nil }

func killGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
