package library

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/deminzhang/light-web/internal/config"
)

func writeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("建目录失败: %v", err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatalf("写文件失败: %v", err)
	}
}

// TestScanLayout 覆盖嵌套目录、大小写后缀、跳过规则与自然序排序。
func TestScanLayout(t *testing.T) {
	root := t.TempDir()
	for _, rel := range []string{
		"a.mp4", "b.MP4", "第2集.mp4", "第10集.mp4",
		"sub/c.mp4", "sub/deep/d.mp4",
		".hidden.mp4", "note.txt", "temp.mp4.part", "~$lock.mp4",
		"$RECYCLE/e.mp4", "sub/.skip.mp4", "Thumbs.db",
	} {
		writeFile(t, filepath.Join(root, filepath.FromSlash(rel)))
	}
	mod := config.NewModule("video", "video", "视频", "", []string{"mp4"})

	got := Scan(root, mod, time.Minute)
	want := []struct{ rel, dir string }{
		{"a.mp4", ""},
		{"b.MP4", ""},
		{"第2集.mp4", ""}, // 汉字码位比 ASCII 大,排在英文之后
		{"第10集.mp4", ""},
		{"sub/c.mp4", "sub"},
		{"sub/deep/d.mp4", "sub/deep"},
	}
	if len(got) != len(want) {
		t.Fatalf("扫到 %d 个文件, 期望 %d: %#v", len(got), len(want), got)
	}
	for i, w := range want {
		if got[i].Rel != w.rel {
			t.Errorf("第 %d 个 Rel = %q, 期望 %q", i, got[i].Rel, w.rel)
		}
		if got[i].Dir != w.dir {
			t.Errorf("%s 的 Dir = %q, 期望 %q(Windows 下也要按层级拆开)", got[i].Rel, got[i].Dir, w.dir)
		}
		if want := filepath.Base(w.rel); got[i].Name != want {
			t.Errorf("%s 的 Name = %q, 期望 %q", got[i].Rel, got[i].Name, want)
		}
	}

	folders := Folders(got)
	if len(folders) != 2 || folders[0] != "sub" || folders[1] != "sub/deep" {
		t.Errorf("Folders() = %#v, 期望 [sub sub/deep]", folders)
	}
}

// TestScanCache 验证 TTL 内的结果被复用,TTL 过后重新扫描。
func TestScanCache(t *testing.T) {
	mod := config.NewModule("video", "video", "视频", "", []string{"mp4"})

	// TTL 内:新文件要等缓存过期才出现。
	hot := t.TempDir()
	writeFile(t, filepath.Join(hot, "a.mp4"))
	if got := Scan(hot, mod, time.Minute); len(got) != 1 {
		t.Fatalf("首次扫描 = %d 个, 期望 1", len(got))
	}
	writeFile(t, filepath.Join(hot, "b.mp4"))
	if got := Scan(hot, mod, time.Minute); len(got) != 1 {
		t.Fatalf("缓存内扫描 = %d 个, 期望仍是 1", len(got))
	}

	// TTL 已过:重新扫描能看到新文件。
	cold := t.TempDir()
	writeFile(t, filepath.Join(cold, "a.mp4"))
	if got := Scan(cold, mod, 0); len(got) != 1 {
		t.Fatalf("首次扫描 = %d 个, 期望 1", len(got))
	}
	writeFile(t, filepath.Join(cold, "b.mp4"))
	if got := Scan(cold, mod, 0); len(got) != 2 {
		t.Fatalf("缓存过期后扫描 = %d 个, 期望 2", len(got))
	}
}

func TestResolve(t *testing.T) {
	base := filepath.Join(t.TempDir(), "video")
	cases := []struct {
		rel  string
		ok   bool
		note string
	}{
		{"a.mp4", true, "普通文件"},
		{"sub/c.mp4", true, "子目录"},
		{`sub\c.mp4`, true, "反斜杠也当分隔符"},
		{"sub/./c.mp4", true, "多余的当前目录段"},
		{"../a.mp4", false, "越界"},
		{"sub/../a.mp4", false, "带 .. 的段一律拒绝"},
		{"sub/../../a.mp4", false, "越界"},
		{"", false, "空路径"},
		{".", false, "当前目录"},
		{"C:\\Windows\\win.ini", false, "盘符"},
		{"sub/c:ads.mp4", false, "冒号"},
	}
	for _, c := range cases {
		full, ok := Resolve(base, c.rel)
		if ok != c.ok {
			t.Errorf("Resolve(%q) = (%q, %v), 期望 ok=%v(%s)", c.rel, full, ok, c.ok, c.note)
			continue
		}
		if ok && !filepath.IsAbs(full) {
			t.Errorf("Resolve(%q) 返回了相对路径 %q", c.rel, full)
		}
	}
}

func TestNaturalLess(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"第2章", "第10章", true},
		{"第10章", "第2章", false},
		{"a2", "a10", true},
		{"A2", "a10", true},
		{"b", "a", false},
		{"第2章", "第2章", false},
		{"a02", "a2", false}, // 数值相同按相等处理
		{"1月", "10月", true},
	}
	for _, c := range cases {
		if got := NaturalLess(c.a, c.b); got != c.want {
			t.Errorf("NaturalLess(%q, %q) = %v, 期望 %v", c.a, c.b, got, c.want)
		}
	}
}
