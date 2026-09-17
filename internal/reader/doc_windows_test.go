//go:build windows

package reader

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDocTextMissing 确认文件不存在时 DocText 报错而不是 panic。
func TestDocTextMissing(t *testing.T) {
	text, err := DocText(filepath.Join(t.TempDir(), "missing.doc"))
	if err == nil {
		t.Errorf("DocText(不存在) = %q, 期望报错", text)
	}
}

// TestDocTextEmpty 用空白的 .doc 走一遍真实转换;本机没有 Word 时跳过。
func TestDocTextEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.doc")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	text, err := DocText(path)
	if errors.Is(err, ErrNoWord) {
		t.Skip("本机没有可用的 Word,跳过")
	}
	if err != nil {
		// 空文件不是合法的 .doc,Word 拒绝打开也算合理结果,只要错误是给人看的。
		if strings.TrimSpace(err.Error()) == "" {
			t.Error("DocText(空 .doc) 返回了空错误")
		}
		return
	}
	if strings.TrimSpace(text) != "" {
		t.Errorf("DocText(空 .doc) = %q, 期望空白文本", text)
	}
}
