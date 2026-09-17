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
	if cfg.TemplatePath != "" {
		t.Errorf("临时目录里没有模板,不该有 TemplatePath: %q", cfg.TemplatePath)
	}
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("默认配置没有落盘: %v", err)
	}
	for _, want := range []string{"home_root", "privacy_root", "privacy_pass", "video", "soft", "transcode", "libx264"} {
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

// TestLoadCopiesTemplate config.json 不存在时应当照同目录的模板复制一份(内容原样)。
func TestLoadCopiesTemplate(t *testing.T) {
	dir := t.TempDir()
	tpl := filepath.Join(dir, templateName)
	// 模板里带点个性化设置与排版,确认是整份复制而不是重新序列化
	body := "{\n  \"port\": 9001,\n  \"privacy_pass\": \"模板密码\",\n  \"disable_write\": true\n}\n"
	if err := os.WriteFile(tpl, []byte(body), 0o644); err != nil {
		t.Fatalf("写模板失败: %v", err)
	}
	path := filepath.Join(dir, "config.json")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() 出错: %v", err)
	}
	if !cfg.Generated || cfg.TemplatePath != tpl {
		t.Errorf("Generated/TemplatePath = %v/%q, 期望 true/%q", cfg.Generated, cfg.TemplatePath, tpl)
	}
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("配置没有落盘: %v", err)
	}
	if string(onDisk) != body {
		t.Errorf("落盘的配置 = %q, 期望与模板逐字节相同", onDisk)
	}
	if cfg.Port != 9001 || cfg.PrivacyPass != "模板密码" || !cfg.DisableWrite {
		t.Errorf("模板里的设置没生效: port=%d pass=%q write=%v", cfg.Port, cfg.PrivacyPass, cfg.DisableWrite)
	}
	// 再 Load 一次:已经有 config.json 了,不该再动它
	again, err := Load(path)
	if err != nil {
		t.Fatalf("Load() 第二次出错: %v", err)
	}
	if again.Generated || again.TemplatePath != "" {
		t.Errorf("第二次 Load 又生成了一遍: Generated=%v TemplatePath=%q", again.Generated, again.TemplatePath)
	}
}

// TestLoadRejectsBrokenTemplate 模板坏了要当场报错,不能把它复制成配置。
func TestLoadRejectsBrokenTemplate(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, templateName), []byte("{ 坏模板"), 0o644); err != nil {
		t.Fatalf("写模板失败: %v", err)
	}
	path := filepath.Join(dir, "config.json")
	if _, err := Load(path); err == nil {
		t.Fatal("坏模板: Load() 没有报错")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("坏模板不该被复制成 config.json")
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

// TestLoadTranscodeDefaults 转码段:写了的部分原样生效,漏掉的按默认补齐。
func TestLoadTranscodeDefaults(t *testing.T) {
	cfg, err := Load(write(t, `{"port":8080,"privacy_pass":"x","transcode":{"max_jobs":4,"hls_time":3,"cache":"cache-tc"}}`))
	if err != nil {
		t.Fatalf("Load() 出错: %v", err)
	}
	if !cfg.Transcode.Enabled {
		t.Error("没写 enabled 时应当默认开启")
	}
	if cfg.Transcode.MaxJobs != 4 || cfg.Transcode.HLSTime != 3 {
		t.Errorf("MaxJobs/HLSTime = %d/%d, 期望 4/3", cfg.Transcode.MaxJobs, cfg.Transcode.HLSTime)
	}
	if cfg.Transcode.FFmpeg != "ffmpeg" {
		t.Errorf("FFmpeg = %q, 期望 ffmpeg", cfg.Transcode.FFmpeg)
	}
	if len(cfg.Transcode.Args) == 0 {
		t.Error("没写 args 时应当有默认编码参数")
	}
	// 缓存目录相对配置文件所在目录解析
	if want := filepath.Join(filepath.Dir(cfg.SourcePath), "cache-tc"); cfg.TranscodeCache != want {
		t.Errorf("TranscodeCache = %q, 期望 %q", cfg.TranscodeCache, want)
	}

	// 只写了 enabled 时,其余字段也要能补上默认值
	cfg, err = Load(write(t, `{"port":8080,"privacy_pass":"x","transcode":{"enabled":false}}`))
	if err != nil {
		t.Fatalf("Load() 出错: %v", err)
	}
	if cfg.Transcode.Enabled {
		t.Error("显式关掉转码没生效")
	}
	if cfg.Transcode.HLSTime != 6 || cfg.Transcode.Cache != "tc" {
		t.Errorf("关掉转码后其余字段没补默认值: %+v", cfg.Transcode)
	}

	// 缓存目录不能直接踩在资源根上,否则产物会混进列表
	if _, err := Load(write(t, `{"port":8080,"privacy_pass":"x","transcode":{"cache":"Data/home"}}`)); err == nil {
		t.Error("缓存目录与资源根相同时应当报错")
	}
}
