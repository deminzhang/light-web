//go:build !windows

package server

import "os/exec"

// exeSuffix 在非 Windows 上为空。
const exeSuffix = ""

// hideWindow 在非 Windows 上不需要做任何事。
func hideWindow(_ *exec.Cmd) {}
