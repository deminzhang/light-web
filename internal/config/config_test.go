package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// write 在临时目录里放一份 config.json,返回它的路径。
func write(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("写配置失败: %v", err)
	}
	return path
}

// TestLoadGeneratesDefault 配置文件缺失时应当落盘一份可用的默认配置。
func TestLoadGeneratesDefault(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() 出错: %v", err)
	}
	if !cfg.Generated {
		t.Errorf("Generated = false, 期望写出默认配置")
	}
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("默认配置没有落盘: %v", err)
	}
	for _, want := range []string{"home_root", "privacy_root", "privacy_pass", "video", "soft"} {
		if !strings.Contains(string(onDisk), want) {
			t.Errorf("默认配置里缺少 %q", want)
		}
	}
	if len(cfg.Modules) != 6 {
		t.Fatalf("默认模块数 = %d, 期望 6", len(cfg.Modules))
	}
	// 相对路径要相对配置文件所在目录解析。
	if want := filepath.Join(dir, "Data", "home"); cfg.HomeDir != want {
		t.Errorf("HomeDir = %q, 期望 %q", cfg.HomeDir, want)
	}
	if want := filepath.Join(dir, "Data", "privacy"); cfg.PrivacyDir != want {
		t.Errorf("PrivacyDir = %q, 期望 %q", cfg.PrivacyDir, want)
	}
}

// TestLoadPartialModule 只写了 kind/dir 的模块,其余字段按默认值补齐。
func TestLoadPartialModule(t *testing.T) {
	path := write(t, `{"modules":[{"kind":"novel","dir":"novels"},{"kind":"app","dir":"soft"}]}`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() 出错: %v", err)
	}
	novel, ok := cfg.Module("novel")
	if !ok {
		t.Fatalf("没有 novel 模块: %#v", cfg.Modules)
	}
	if novel.Label != "小说" || novel.Desc == "" {
		t.Errorf("novel 未补齐标签与说明: %+v", novel)
	}
	if !novel.HasExt(".txt") || novel.HasExt(".mp4") {
		t.Errorf("novel 扩展名不对: %v", novel.Exts)
	}
	if app, _ := cfg.Module("app"); app.Label != "应用" || !app.HasExt(".apk") {
		t.Errorf("app 未按默认值补齐: %+v", app)
	}
}

// TestLoadKeepsExplicitModule 显式写全的模块原样生效。
func TestLoadKeepsExplicitModule(t *testing.T) {
	path := write(t, `{"modules":[{"kind":"comic","dir":"comics","label":"漫画","desc":"自定","exts":[".CBZ","cbr"]}]}`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() 出错: %v", err)
	}
	m, ok := cfg.Module("comic")
	if !ok {
		t.Fatalf("自定义模块丢失: %#v", cfg.Modules)
	}
	if m.Slug() != "comics" {
		t.Errorf("Slug() = %q, 期望 comics", m.Slug())
	}
	if len(m.Exts) != 2 || m.Exts[0] != "cbz" || m.Exts[1] != "cbr" {
		t.Errorf("扩展名未规范化: %v", m.Exts)
	}
	if !m.HasExt(".CBZ") {
		t.Errorf("HasExt 应该忽略大小写")
	}
}

// TestLoadRejectsBadConfig 非法配置必须在启动前就报错,而不是跑起来才出问题。
func TestLoadRejectsBadConfig(t *testing.T) {
	cases := map[string]string{
		"字段缺失":        `{"privacy_pass":"","port":8080}`,
		"端口越界":        `{"port":70000}`,
		"kind 重复":     `{"modules":[{"kind":"video","dir":"a"},{"kind":"video","dir":"b"}]}`,
		"目录重复":        `{"modules":[{"kind":"video","dir":"a"},{"kind":"audio","dir":"a"}]}`,
		"目录多层":        `{"modules":[{"kind":"video","dir":"a/b"}]}`,
		"目录上级":        `{"modules":[{"kind":"video","dir":".."}]}`,
		"目录含空格":       `{"modules":[{"kind":"video","dir":"a b"}]}`,
		"占用保留路径":      `{"modules":[{"kind":"video","dir":"media"}]}`,
		"未知 kind 缺目录": `{"modules":[{"kind":"comic"}]}`,
		"根目录相同":       `{"home_root":"Data","privacy_root":"Data"}`,
		"不是 JSON":     `{`,
	}
	for name, body := range cases {
		if _, err := Load(write(t, body)); err == nil {
			t.Errorf("%s: Load() 没有报错", name)
		}
	}
}

// TestEnsureDirs 启动时应当把两个资源根和各自的模块目录都建好。
func TestEnsureDirs(t *testing.T) {
	dir := t.TempDir()
	cfg, err := Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("Load() 出错: %v", err)
	}
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs() 出错: %v", err)
	}
	for _, root := range []string{cfg.HomeDir, cfg.PrivacyDir} {
		for _, m := range cfg.Modules {
			p := filepath.Join(root, m.Dir)
			st, err := os.Stat(p)
			if err != nil || !st.IsDir() {
				t.Errorf("模块目录不存在: %s", p)
			}
		}
	}
}
