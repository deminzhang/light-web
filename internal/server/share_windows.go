//go:build windows

package server

import (
	"errors"
	"os"
	"strings"
	"syscall"
)

// openShared 打开一个要长期读的文件(媒体流),句柄带上 FILE_SHARE_DELETE:
// 流还没放完、句柄还开着的时候,别的进程(包括本进程的改名 / 删除)也能动这个文件。
// Go 的 os.Open 只肯共享读与写,于是"一边播一边改名 / 删除"在 Windows 上必定失败,
// 页面上的按钮看起来就像点了没反应——媒体流走这条打开路径就是为了这个。
func openShared(path string) (*os.File, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

// errnoSharingViolation / errnoLockViolation 是两个 Windows 错误码:文件被别的进程占着
// (SHARING_VIOLATION)/ 被锁住(LOCK_VIOLATION)。标准库 syscall 里只有 ACCESS_DENIED 这类常见码,
// 这两个得自己写,值取自 Win32 的官方错误码表。
const (
	errnoSharingViolation syscall.Errno = 32
	errnoLockViolation    syscall.Errno = 33
)

// fileBusy 判断错误是不是"文件正被别的进程占用":Windows 上改名 / 删除撞上这种错值得等一下再试
// (占住文件的通常是刚被叫停、还在收尾的 ffmpeg,或正在断开连接的播放流)。
func fileBusy(err error) bool {
	return errors.Is(err, errnoSharingViolation) ||
		errors.Is(err, errnoLockViolation) ||
		errors.Is(err, syscall.ERROR_ACCESS_DENIED)
}

// samePath 比较两个路径是不是同一个文件:Windows 的路径不区分大小写。
func samePath(a, b string) bool { return strings.EqualFold(a, b) }
