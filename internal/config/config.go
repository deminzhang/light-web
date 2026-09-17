// Package config 读取 config.json:监听地址、隐私密码、两个资源根目录
// (Data/home、Data/privacy)以及各模块(URL 里的 kind、资源根下的子目录、扩展名)。
// 配置文件不存在时按内置默认值生成,改完配置重启服务即可生效。
package config

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Module 是一个内容模块:URL 里的 kind、两个资源根下的同名子目录、显示名与收录的扩展名。
type Module struct {
	Kind  string   `json:"kind"`  // URL 段,如 video
	Dir   string   `json:"dir"`   // 资源根下的子目录,如 video
	Label string   `json:"label"` // 显示名,如 视频
	Desc  string   `json:"desc"`  // 主页卡片上的一句话说明
	Exts  []string `json:"exts"`  // 收录的扩展名,带不带点都行

	exts map[string]bool
}

// NewModule 构造一个模块定义并规范化扩展名(带不带点都行),默认配置与测试都用它。
func NewModule(kind, dir, label, desc string, exts []string) Module {
	m := Module{Kind: kind, Dir: dir, Label: label, Desc: desc, Exts: exts}
	m.build()
	return m
}

// HasExt 判断文件名后缀(带点,如 .mp4)是否属于该模块。
func (m *Module) HasExt(ext string) bool { return m.exts[strings.ToLower(ext)] }

// Slug 是模块在 URL 里的路径段与媒体路径段,直接复用资源根下的子目录名
// (video / audio / image / books / novels / soft),这样网址与磁盘目录一一对应。
func (m Module) Slug() string { return m.Dir }

// Config 是 config.json 的映射,外加解析后的绝对路径与时长。
type Config struct {
	Host         string   `json:"host"`
	Port         int      `json:"port"`
	PrivacyPass  string   `json:"privacy_pass"`
	SessionTTL   int      `json:"session_ttl"`    // 隐私登录会话有效期(秒)
	ScanCacheTTL int      `json:"scan_cache_ttl"` // 目录扫描结果缓存(秒)
	HomeRoot     string   `json:"home_root"`      // 普通资源根
	PrivacyRoot  string   `json:"privacy_root"`   // 隐私资源根,挂在 /privacy
	DisableWrite bool     `json:"disable_write"`  // 关掉上传 / 重命名 / 移动,默认开放
	Modules      []Module `json:"modules"`

	HomeDir    string        `json:"-"` // HomeRoot 的绝对路径
	PrivacyDir string        `json:"-"` // PrivacyRoot 的绝对路径
	Session    time.Duration `json:"-"` // SessionTTL 转换而来
	ScanTTL    time.Duration `json:"-"` // ScanCacheTTL 转换而来
	Generated  bool          `json:"-"` // 本次运行是否新写了默认配置文件
	SourcePath string        `json:"-"` // 配置文件绝对路径
}

// Addr 返回监听地址,如 0.0.0.0:8080。
func (c *Config) Addr() string { return net.JoinHostPort(c.Host, strconv.Itoa(c.Port)) }

// Module 按 URL 里的 kind 查模块。
func (c *Config) Module(kind string) (Module, bool) {
	for _, m := range c.Modules {
		if m.Kind == kind {
			return m, true
		}
	}
	return Module{}, false
}

// Default 返回内置默认配置(路径部分与配置文件位置无关)。
func Default() *Config {
	return &Config{
		Host:         "0.0.0.0",
		Port:         8080,
		PrivacyPass:  "1414",
		SessionTTL:   12 * 3600,
		ScanCacheTTL: 30,
		HomeRoot:     "Data/home",
		PrivacyRoot:  "Data/privacy",
		Modules:      defaultModules(),
	}
}

// defaultModules 是六个模块的默认定义:两个资源根下都用同一套子目录名。
func defaultModules() []Module {
	return []Module{
		{
			Kind: "video", Dir: "video", Label: "视频",
			Desc: "mp4 / mkv / rmvb 等,支持拖动进度、倍速、画中画",
			Exts: []string{"mp4", "webm", "ogv", "ogg", "mov", "m4v", "mkv", "avi", "flv",
				"wmv", "ts", "mpeg", "mpg", "3gp", "rmvb", "f4v", "kux", "qmv"},
		},
		{
			Kind: "audio", Dir: "audio", Label: "音频",
			Desc: "mp3 / flac / m4a 等在线播放",
			Exts: []string{"mp3", "wav", "ogg", "oga", "m4a", "aac", "flac", "opus", "wma", "ape"},
		},
		{
			Kind: "image", Dir: "image", Label: "图片",
			Desc: "图库浏览,点击放大,方向键翻页",
			Exts: []string{"jpg", "jpeg", "png", "webp", "gif", "bmp", "avif"},
		},
		{
			Kind: "book", Dir: "books", Label: "图书",
			Desc: "pdf 直接阅览,epub / txt / docx / csv 转文本阅读",
			Exts: []string{"pdf", "epub", "mobi", "azw3", "chm", "doc", "docx", "txt", "md", "csv"},
		},
		{
			Kind: "novel", Dir: "novels", Label: "小说",
			Desc: "txt / md 自动分章阅读,字号可调",
			Exts: []string{"txt", "md"},
		},
		{
			Kind: "app", Dir: "soft", Label: "应用",
			Desc: "apk / exe / zip 等安装包下载",
			Exts: []string{"apk", "apks", "xapk", "ipa", "exe", "msi", "zip", "7z", "rar",
				"dmg", "deb", "rpm", "iso"},
		},
	}
}

// Load 读取配置文件,不存在时先写入默认配置。相对路径一律相对配置文件所在目录解析。
func Load(path string) (*Config, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	cfg := Default()
	cfg.SourcePath = abs
	if _, err := os.Stat(abs); os.IsNotExist(err) {
		if err := writeDefault(abs, cfg); err != nil {
			return nil, err
		}
		cfg.Generated = true
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		return nil, fmt.Errorf("读取配置失败 %s: %w", abs, err)
	}
	// 必须先清空 Modules 再解析:encoding/json 会复用已有切片的元素,
	// 否则配置里写的模块会继承默认模块(video/audio…)的 label/desc/exts。
	cfg.Modules = nil
	if err := json.Unmarshal(raw, cfg); err != nil {
		return nil, fmt.Errorf("配置不是合法 JSON %s: %w", abs, err)
	}
	if err := cfg.prepare(); err != nil {
		return nil, fmt.Errorf("%s: %w", abs, err)
	}
	return cfg, nil
}

// EnsureDirs 建好两个资源根以及各自的模块子目录,首次运行就能直接放文件。
func (c *Config) EnsureDirs() error {
	for _, root := range []string{c.HomeDir, c.PrivacyDir} {
		if err := os.MkdirAll(root, 0o755); err != nil {
			return fmt.Errorf("创建资源目录失败 %s: %w", root, err)
		}
		for _, m := range c.Modules {
			if err := os.MkdirAll(filepath.Join(root, m.Dir), 0o755); err != nil {
				return fmt.Errorf("创建模块目录失败 %s: %w", filepath.Join(root, m.Dir), err)
			}
		}
	}
	return nil
}

// prepare 补齐默认值、校验字段并解析路径。
func (c *Config) prepare() error {
	if c.Host == "" {
		c.Host = Default().Host
	}
	if c.Port <= 0 || c.Port > 65535 {
		return fmt.Errorf("port 无效: %d", c.Port)
	}
	if c.PrivacyPass == "" {
		return fmt.Errorf("privacy_pass 不能为空")
	}
	if c.SessionTTL <= 0 {
		c.SessionTTL = Default().SessionTTL
	}
	if c.ScanCacheTTL < 0 {
		c.ScanCacheTTL = Default().ScanCacheTTL
	}
	c.Session = time.Duration(c.SessionTTL) * time.Second
	c.ScanTTL = time.Duration(c.ScanCacheTTL) * time.Second

	base := filepath.Dir(c.SourcePath)
	if c.HomeRoot == "" {
		c.HomeRoot = Default().HomeRoot
	}
	if c.PrivacyRoot == "" {
		c.PrivacyRoot = Default().PrivacyRoot
	}
	c.HomeDir = resolve(base, c.HomeRoot)
	c.PrivacyDir = resolve(base, c.PrivacyRoot)
	if c.HomeDir == c.PrivacyDir {
		return fmt.Errorf("home_root 与 privacy_root 不能相同: %s", c.HomeDir)
	}

	modules, err := mergeModules(c.Modules)
	if err != nil {
		return err
	}
	c.Modules = modules
	return nil
}

// mergeModules 把配置里的模块与默认定义合并:缺 label/desc/exts 的按 kind 补全,
// 未配置任何模块时直接用默认六模块。
func mergeModules(raw []Module) ([]Module, error) {
	defaults := defaultModules()
	if len(raw) == 0 {
		for i := range defaults {
			defaults[i].build()
		}
		return defaults, nil
	}
	out := make([]Module, 0, len(raw))
	seenKind := map[string]bool{}
	seenDir := map[string]bool{}
	for i, m := range raw {
		m.Kind = strings.TrimSpace(m.Kind)
		m.Dir = strings.TrimSpace(m.Dir)
		m.Label = strings.TrimSpace(m.Label)
		m.Desc = strings.TrimSpace(m.Desc)
		if m.Kind == "" {
			return nil, fmt.Errorf("第 %d 个模块缺少 kind", i+1)
		}
		if reserved[m.Kind] {
			return nil, fmt.Errorf("模块 kind=%q 与保留路径冲突", m.Kind)
		}
		if seenKind[m.Kind] {
			return nil, fmt.Errorf("模块 kind 重复: %s", m.Kind)
		}
		seenKind[m.Kind] = true
		base := findDefault(defaults, m.Kind)
		if m.Dir == "" {
			if base == nil {
				return nil, fmt.Errorf("模块 %s 缺少 dir", m.Kind)
			}
			m.Dir = base.Dir
		}
		if !validSegment(m.Dir) {
			return nil, fmt.Errorf("模块 %s 的 dir 必须是不含分隔符的 URL 段(字母数字与 . - _): %q", m.Kind, m.Dir)
		}
		if reserved[m.Dir] {
			return nil, fmt.Errorf("模块目录 %q 与保留路径冲突", m.Dir)
		}
		if seenDir[m.Dir] {
			return nil, fmt.Errorf("模块目录重复: %s", m.Dir)
		}
		seenDir[m.Dir] = true
		if m.Label == "" {
			if base != nil {
				m.Label = base.Label
			} else {
				m.Label = m.Kind
			}
		}
		if m.Desc == "" && base != nil {
			m.Desc = base.Desc
		}
		if len(m.Exts) == 0 {
			if base == nil {
				return nil, fmt.Errorf("模块 %s 缺少 exts", m.Kind)
			}
			m.Exts = append([]string(nil), base.Exts...)
		}
		m.build()
		if len(m.exts) == 0 {
			return nil, fmt.Errorf("模块 %s 的 exts 为空", m.Kind)
		}
		out = append(out, m)
	}
	return out, nil
}

// build 规范化扩展名并生成查询集合。
func (m *Module) build() {
	set := make(map[string]bool, len(m.Exts))
	clean := make([]string, 0, len(m.Exts))
	for _, e := range m.Exts {
		e = strings.ToLower(strings.TrimSpace(e))
		e = strings.TrimPrefix(e, ".")
		if e == "" {
			continue
		}
		if !set["."+e] {
			clean = append(clean, e)
		}
		set["."+e] = true
	}
	m.Exts = clean
	m.exts = set
}

func findDefault(defaults []Module, kind string) *Module {
	for i := range defaults {
		if defaults[i].Kind == kind {
			return &defaults[i]
		}
	}
	return nil
}

// reserved 是不能被模块 kind 或目录占用的路径段(与路由、静态资源冲突)。
var reserved = map[string]bool{
	"static": true,
	"media":  true,
	"login":  true,
	"logout": true,
}

// validSegment 检查字符串能直接当 URL 路径段用,且是单层目录名。
func validSegment(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			continue
		}
		if r == '.' || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

func resolve(base, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(base, p)
}

func writeDefault(path string, cfg *Config) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	body, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	if err := os.WriteFile(path, body, 0o644); err != nil {
		return fmt.Errorf("写入默认配置失败 %s: %w", path, err)
	}
	return nil
}
