//go:build !windows

package server

import "os"

// openShared 在类 Unix 系统上就是普通的 os.Open:一边读一边改名 / 删除本来就是允许的。
func openShared(path string) (*os.File, error) { return os.Open(path) }

// fileBusy 在类 Unix 系统上没有"文件被占用"这回事,改名 / 删除不会被别的进程挡住。
func fileBusy(error) bool { return false }

// samePath 比较两个路径是不是同一个文件:类 Unix 的路径区分大小写。
func samePath(a, b string) bool { return a == b }
