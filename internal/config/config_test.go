package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// write 在临时目录里放一份 config.json,返回它的路径。
func write(t *testing.T, body string) string {
	t.Helper()
	return writeIn(t, t.TempDir(), body)
}

// writeIn 把 config.json 放进指定目录:资源根写相对路径时要相对配置所在目录解析。
func writeIn(t *testing.T, dir, body string) string {
	t.Helper()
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
	// 相对路径要相对配置文件所在目录解析;单个路径写的根就是主根,URL 里不带前缀。
	if want := filepath.Join(dir, "Data", "home"); len(cfg.HomeRoots) != 1 || cfg.HomeRoots[0].Dir != want || cfg.HomeRoots[0].Alias != "" {
		t.Errorf("HomeRoots = %+v, 期望单个主根 %q", cfg.HomeRoots, want)
	}
	if want := filepath.Join(dir, "Data", "privacy"); len(cfg.PrivacyRoots) != 1 || cfg.PrivacyRoots[0].Dir != want {
		t.Errorf("PrivacyRoots = %+v, 期望单个根 %q", cfg.PrivacyRoots, want)
	}
	// 只有一个根时,生成的配置仍旧写成一个字符串,跟手写的老配置一样
	if !strings.Contains(string(onDisk), `"home_root": "Data/home"`) {
		t.Errorf("默认配置里 home_root 应当写成一个字符串: %.200s", onDisk)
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

// TestModulePageSize 每页文件数:视频默认 25、其余 50,配置里写了以配置为准,负数在启动前就报错。
func TestModulePageSize(t *testing.T) {
	cfg, err := Load(write(t, `{}`))
	if err != nil {
		t.Fatalf("Load() 出错: %v", err)
	}
	for kind, want := range map[string]int{"video": 25, "audio": 50, "image": 50, "book": 50, "novel": 50, "app": 50} {
		m, ok := cfg.Module(kind)
		if !ok {
			t.Fatalf("缺少模块 %s: %#v", kind, cfg.Modules)
		}
		if m.PageLen() != want {
			t.Errorf("%s 每页 = %d, 期望 %d", kind, m.PageLen(), want)
		}
	}
	// 首次运行落盘的默认配置里也要写着每页大小,免得手改配置时看不出这个字段
	defPath := filepath.Join(t.TempDir(), "config.json")
	if _, err := Load(defPath); err != nil {
		t.Fatalf("生成默认配置失败: %v", err)
	}
	onDisk, err := os.ReadFile(defPath)
	if err != nil {
		t.Fatalf("读默认配置失败: %v", err)
	}
	if !strings.Contains(string(onDisk), `"page_size": 25`) {
		t.Errorf("默认配置里缺 page_size: %.300s", onDisk)
	}

	// 写了就以配置为准;只写 kind 的模块按 kind 取默认
	cfg, err = Load(write(t, `{"modules":[{"kind":"image","page_size":7},{"kind":"video"}]}`))
	if err != nil {
		t.Fatalf("Load() 出错: %v", err)
	}
	for kind, want := range map[string]int{"image": 7, "video": 25} {
		if m, ok := cfg.Module(kind); !ok || m.PageLen() != want {
			t.Errorf("%s 每页 = %d, 期望 %d", kind, m.PageLen(), want)
		}
	}

	if _, err := Load(write(t, `{"modules":[{"kind":"image","page_size":-1}]}`)); err == nil {
		t.Errorf("page_size 为负数应当报错")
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
		"根互相嵌套":       `{"home_root":"Data","privacy_root":"Data/privacy"}`,
		"同一站点根重复":     `{"home_root":["Data/home","Data/home"]}`,
		"资源根是空路径":     `{"home_root":["Data/home","  "]}`,
		"资源根类型不对":     `{"home_root":123}`,
		"不是 JSON":     `{`,
	}
	for name, body := range cases {
		if _, err := Load(write(t, body)); err == nil {
			t.Errorf("%s: Load() 没有报错", name)
		}
	}
}

// TestEnsureDirs 启动时应当把各资源根和各自的模块目录都建好。
func TestEnsureDirs(t *testing.T) {
	dir := t.TempDir()
	cfg, err := Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("Load() 出错: %v", err)
	}
	cfg.EnsureDirs()
	for _, root := range append(cfg.HomeRoots, cfg.PrivacyRoots...) {
		for _, m := range cfg.Modules {
			p := filepath.Join(root.Dir, m.Dir)
			st, err := os.Stat(p)
			if err != nil || !st.IsDir() {
				t.Errorf("模块目录不存在: %s", p)
			}
		}
	}
}

// TestEnsureDirsSkipsUnusableRoot 建不出来的资源根只跳过、不挡启动:主根也一样。
// 跳过的根仍留在配置里,盘接上以后读取自然就有文件,不用重启。
func TestEnsureDirsSkipsUnusableRoot(t *testing.T) {
	dir := t.TempDir()
	// 用一个普通文件占住路径:拿它当资源根时 MkdirAll 必然失败,与平台无关,
	// 相当于移动硬盘没插上、盘符不存在。
	blocked := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocked, []byte("x"), 0o644); err != nil {
		t.Fatalf("建占位文件失败: %v", err)
	}
	cfg, err := Load(writeIn(t, dir, configJSON(t, blocked, "Data/Res")))
	if err != nil {
		t.Fatalf("Load() 出错: %v", err)
	}
	cfg.EnsureDirs() // 不该 panic,也不该报错退出

	// 建不出来的主根还在配置里:目录恢复后它仍是主根,网址不会跟着变
	if len(cfg.HomeRoots) != 2 || cfg.HomeRoots[0].Dir != blocked {
		t.Fatalf("HomeRoots = %+v, 期望主根仍是 %s", cfg.HomeRoots, blocked)
	}
	// 能用的两个根照常建好模块子目录
	for _, root := range []string{filepath.Join(dir, "Data", "Res"), cfg.PrivacyRoots[0].Dir} {
		for _, m := range cfg.Modules {
			p := filepath.Join(root, m.Dir)
			if st, err := os.Stat(p); err != nil || !st.IsDir() {
				t.Errorf("可用的资源根没建好: %s", p)
			}
		}
	}
}

// configJSON 拼一份配置:home_root 用数组写法,用来验多个资源根。
func configJSON(t *testing.T, home ...string) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{"port": 8080, "privacy_pass": "x", "home_root": home})
	if err != nil {
		t.Fatalf("拼配置失败: %v", err)
	}
	return string(body)
}

// TestLoadMultipleRoots 多个资源根:第一个是主根(不带 URL 前缀),
// 之后的按目录名各取一段前缀,前面的根不会被后面的盖住。
func TestLoadMultipleRoots(t *testing.T) {
	dir := t.TempDir()
	extra := filepath.Join(dir, "Res")
	if err := os.MkdirAll(extra, 0o755); err != nil {
		t.Fatalf("建附加根失败: %v", err)
	}
	cfg, err := Load(writeIn(t, dir, configJSON(t, "Data/home", extra)))
	if err != nil {
		t.Fatalf("Load() 出错: %v", err)
	}
	want := []RootPath{
		{Dir: filepath.Join(dir, "Data", "home")},
		{Dir: extra, Alias: "Res"},
	}
	if len(cfg.HomeRoots) != len(want) {
		t.Fatalf("HomeRoots = %+v, 期望 %d 个根", cfg.HomeRoots, len(want))
	}
	for i := range want {
		if cfg.HomeRoots[i] != want[i] {
			t.Errorf("HomeRoots[%d] = %+v, 期望 %+v", i, cfg.HomeRoots[i], want[i])
		}
	}
	// 隐私根没写时按默认值补一个
	if len(cfg.PrivacyRoots) != 1 || cfg.PrivacyRoots[0].Alias != "" {
		t.Errorf("PrivacyRoots = %+v, 期望一个不带前缀的默认根", cfg.PrivacyRoots)
	}

	// 启动时附加根的模块子目录也要建好
	cfg.EnsureDirs()
	if st, err := os.Stat(filepath.Join(extra, "video")); err != nil || !st.IsDir() {
		t.Errorf("附加根的模块目录没建好: %v", err)
	}
}

// TestRootAliasCollision 同名目录各取一个不重名的前缀,不可用的目录名退回 root。
func TestRootAliasCollision(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a", "Res"), filepath.Join(dir, "b", "Res")
	hidden := filepath.Join(dir, ".hidden")
	for _, p := range []string{a, b, hidden} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatalf("建目录失败: %v", err)
		}
	}
	cfg, err := Load(writeIn(t, dir, configJSON(t, "Data/home", a, b, hidden)))
	if err != nil {
		t.Fatalf("Load() 出错: %v", err)
	}
	got := make([]string, 0, len(cfg.HomeRoots))
	for _, r := range cfg.HomeRoots {
		got = append(got, r.Alias)
	}
	want := []string{"", "Res", "Res-2", "root"}
	if len(got) != len(want) {
		t.Fatalf("前缀 = %v, 期望 %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("前缀[%d] = %q, 期望 %q(全部:%v)", i, got[i], want[i], got)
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
