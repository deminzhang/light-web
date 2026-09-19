//go:build windows

package server_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestWriteReportsBusyFile 确认文件被别的程序攥着时,改名 / 删除给的是"被占用"的人话提示。
// Windows 上这种失败很常见(播放器、杀软、同步盘都在读),只甩一串英文系统错误,
// 用户看到的就是"点了没反应";提示里必须说清原因与下一步。
func TestWriteReportsBusyFile(t *testing.T) {
	ts, root := tcServer(t, "", nil, nil)
	c := noRedirect()

	src := filepath.Join(root, "Data", "home", "video", "影片.mp4")
	hold, err := os.Open(src) // Go 的 os.Open 不共享删除:正好模拟"另一个程序占着文件"
	if err != nil {
		t.Fatalf("占住文件失败: %v", err)
	}
	defer hold.Close()

	for _, tc := range []struct {
		name string
		path string
		form map[string][]string
	}{
		{"重命名", "/video/rename", map[string][]string{"rel": {"影片.mp4"}, "name": {"改.mp4"}}},
		{"删除", "/video/delete", map[string][]string{"rel": {"影片.mp4"}}},
	} {
		resp, _ := post(t, ts, c, tc.path, tc.form)
		if msg := flash(t, resp, "err"); !strings.Contains(msg, "文件正被别的程序占用") {
			t.Errorf("%s: 提示 = %q, 期望包含占用说明", tc.name, msg)
		}
	}
	if _, err := os.Stat(src); err != nil {
		t.Errorf("两次都该失败,原文件必须还在: %v", err)
	}

	// 占用方一让开,同一个文件马上就能改名
	if err := hold.Close(); err != nil {
		t.Fatalf("释放占用失败: %v", err)
	}
	resp, _ := post(t, ts, c, "/video/rename", map[string][]string{"rel": {"影片.mp4"}, "name": {"改.mp4"}})
	if msg := flash(t, resp, "err"); msg != "" {
		t.Errorf("占用解除后重命名 = %q, 期望成功", msg)
	}
}
