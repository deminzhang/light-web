//go:build windows

package server

import (
	"os/exec"
	"syscall"
)

// exeSuffix 是可执行文件的后缀。
const exeSuffix = ".exe"

// hideWindow 让 ffmpeg 在无控制台的状态下启动,免得服务跑在后台时弹黑窗。
func hideWindow(cmd *exec.Cmd) {
	const createNoWindow = 0x08000000
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
}
