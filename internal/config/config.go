// Package config 读取 config.json:监听地址、隐私密码、两份资源根目录
// (Data/home、Data/privacy,各自都可以配多个路径)以及各模块
// (URL 里的 kind、资源根下的子目录、扩展名)。
// 配置文件不存在时按内置默认值生成,改完配置重启服务即可生效。
package config

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Module 是一个内容模块:URL 里的 kind、两个资源根下的同名子目录、显示名与收录的扩展名。
type Module struct {
	Kind     string   `json:"kind"`      // URL 段,如 video
	Dir      string   `json:"dir"`       // 资源根下的子目录,如 video
	Label    string   `json:"label"`     // 显示名,如 视频
	Desc     string   `json:"desc"`      // 主页卡片上的一句话说明
	Exts     []string `json:"exts"`      // 收录的扩展名,带不带点都行
	PageSize int      `json:"page_size"` // 列表页每页几个文件;0 或不写按 kind 取默认

	exts map[string]bool
}

// NewModule 构造一个模块定义并规范化扩展名(带不带点都行),默认配置与测试都用它。
func NewModule(kind, dir, label, desc string, exts []string) Module {
	m := Module{Kind: kind, Dir: dir, Label: label, Desc: desc, Exts: exts, PageSize: defaultPageSize(kind)}
	m.build()
	return m
}

// HasExt 判断文件名后缀(带点,如 .mp4)是否属于该模块。
func (m *Module) HasExt(ext string) bool { return m.exts[strings.ToLower(ext)] }

// PageLen 是列表页每页显示多少个文件。视频的瓦片每格都要抽帧、重新取图,给得最少;
// 其余模块一律 50。配置里的 page_size 优先,想一页看全就写个大数字。
func (m Module) PageLen() int {
	if m.PageSize > 0 {
		return m.PageSize
	}
	return defaultPageSize(m.Kind)
}

// defaultPageSize 是各模块每页文件数的默认值。
func defaultPageSize(kind string) int {
	if kind == "video" {
		return 25
	}
	return 50
}

// Slug 是模块在 URL 里的路径段与媒体路径段,直接复用资源根下的子目录名
// (video / audio / image / books / novels / soft),这样网址与磁盘目录一一对应。
func (m Module) Slug() string { return m.Dir }

// Transcode 是视频按需转码配置:浏览器播不了的格式(rmvb / mkv / avi …)
// 现用 ffmpeg 转成 HLS 再播,产物落磁盘缓存,重看时直接用。
type Transcode struct {
	Enabled bool     `json:"enabled"`  // 关掉后接口只回 disabled,页面退回"下载后本地看"
	FFmpeg  string   `json:"ffmpeg"`   // ffmpeg:绝对路径、PATH 里的名字,或找不到时再试上一级 bin/
	Cache   string   `json:"cache"`    // 产物缓存目录(相对配置文件所在目录),隐私站另用 <cache>-privacy
	HLSTime int      `json:"hls_time"` // 每个分片的时长(秒)
	MaxJobs int      `json:"max_jobs"` // 同时转码的任务数上限
	Args    []string `json:"args"`     // ffmpeg 输出参数(编码器、码率等)
}

// Roots 是一个资源根列表:配置文件里写一个路径(单个根)或一组路径都行。
// 第一个是主根,它的相对路径原样对应磁盘;其余每个根在 URL 里带一段前缀,
// 取它目录的名字(如 D:/Res 下的 video 对应 URL 里的 Res/),多个根因此不会互相盖住同名文件。
type Roots []string

// UnmarshalJSON 同时接受 "Data/home" 与 ["Data/home","D:/Res"] 两种写法。
func (r *Roots) UnmarshalJSON(raw []byte) error {
	var one string
	if err := json.Unmarshal(raw, &one); err == nil {
		if one == "" { // null 与 "" 都当作没写,回落到默认根
			*r = nil
			return nil
		}
		*r = Roots{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err != nil {
		return fmt.Errorf("资源根必须是路径字符串或路径数组")
	}
	*r = many
	return nil
}

// MarshalJSON 单个根写成一个字符串,生成的默认配置与手写的老配置一个样。
func (r Roots) MarshalJSON() ([]byte, error) {
	if len(r) == 1 {
		return json.Marshal(r[0])
	}
	return json.Marshal([]string(r))
}

// RootPath 是一个解析后的资源根:磁盘绝对路径与它在 URL 相对路径里的前缀(主根为空)。
type RootPath struct {
	Dir   string // 绝对路径
	Alias string // 相对路径前缀,如 Res;主根为空,路径原样
}

// Dirs 取一组资源根的绝对路径。
func Dirs(roots []RootPath) []string {
	out := make([]string, 0, len(roots))
	for _, r := range roots {
		out = append(out, r.Dir)
	}
	return out
}

// Describe 把一组资源根拼成一行;附加根带上它的 URL 前缀,日志与页面上都能看清
// 磁盘目录与网址的对应关系。
func Describe(roots []RootPath) string {
	out := make([]string, 0, len(roots))
	for _, r := range roots {
		if r.Alias == "" {
			out = append(out, r.Dir)
			continue
		}
		out = append(out, r.Dir+" ("+r.Alias+"/)")
	}
	return strings.Join(out, "、")
}

// templateName 是模板配置的文件名:config.json 不存在时照它复制一份。
// 模板是入库的那份;config.json 属于本机配置,不进库(见 .gitignore)。
const templateName = "config0.json"

// Config 是 config.json 的映射,外加解析后的绝对路径与时长。
type Config struct {
	Host         string    `json:"host"`
	Port         int       `json:"port"`
	PrivacyPass  string    `json:"privacy_pass"`
	SessionTTL   int       `json:"session_ttl"`    // 隐私登录会话有效期(秒)
	ScanCacheTTL int       `json:"scan_cache_ttl"` // 目录扫描结果缓存(秒)
	HomeRoot     Roots     `json:"home_root"`      // 普通资源根:一个路径或一组路径
	PrivacyRoot  Roots     `json:"privacy_root"`   // 隐私资源根,挂在 /privacy,同样可以多个
	DisableWrite bool      `json:"disable_write"`  // 关掉上传 / 重命名 / 移动 / 删除,默认开放
	Modules      []Module  `json:"modules"`
	Transcode    Transcode `json:"transcode"`

	HomeRoots      []RootPath    `json:"-"` // HomeRoot 解析后的绝对路径与 URL 前缀,第一个是主根
	PrivacyRoots   []RootPath    `json:"-"` // PrivacyRoot 同上
	Session        time.Duration `json:"-"` // SessionTTL 转换而来
	ScanTTL        time.Duration `json:"-"` // ScanCacheTTL 转换而来
	TranscodeCache string        `json:"-"` // Transcode.Cache 的绝对路径
	Generated      bool          `json:"-"` // 本次运行是否新写了配置文件
	TemplatePath   string        `json:"-"` // 新写的配置来自哪个模板(用内置默认值时为空)
	SourcePath     string        `json:"-"` // 配置文件绝对路径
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
		HomeRoot:     Roots{"Data/home"},
		PrivacyRoot:  Roots{"Data/privacy"},
		Modules:      defaultModules(),
		Transcode:    defaultTranscode(),
	}
}

// defaultTranscode 是转码的默认参数:libx264 + aac,HLS 分片 6 秒,同时最多 2 个任务。
func defaultTranscode() Transcode {
	return Transcode{
		Enabled: true,
		FFmpeg:  "ffmpeg",
		Cache:   "tc",
		HLSTime: 6,
		MaxJobs: 2,
		Args: []string{"-c:v", "libx264", "-preset", "veryfast", "-crf", "23", "-pix_fmt", "yuv420p",
			"-c:a", "aac", "-b:a", "128k", "-ac", "2"},
	}
}

// defaultModules 是六个模块的默认定义:两个资源根下都用同一套子目录名。
func defaultModules() []Module {
	out := []Module{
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
	for i := range out { // 每页文件数按 kind 定:配置里写了就以配置为准
		out[i].PageSize = defaultPageSize(out[i].Kind)
	}
	return out
}

// Load 读取配置文件,不存在时先生成一份:同目录下有模板 config0.json 就整份复制过来,
// 没有则把内置默认值落盘。相对路径一律相对配置文件所在目录解析。
func Load(path string) (*Config, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	cfg := Default()
	cfg.SourcePath = abs
	if _, err := os.Stat(abs); os.IsNotExist(err) {
		if err := createFromTemplate(abs, cfg); err != nil {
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

// EnsureDirs 尽量建好各资源根以及各自的模块子目录,首次运行就能直接放文件。
// 某个根建不出来(移动硬盘没插、网络盘断开、路径被文件占住、没有权限)时只记一行
// 日志、跳过这个根:资源可能在一时接不上的盘上,不该因为一个目录不在就整个服务起不来。
// 读取时本来就跳过不存在的目录,盘接上以后不用重启也能看到文件。
func (c *Config) EnsureDirs() {
	for _, roots := range [][]RootPath{c.HomeRoots, c.PrivacyRoots} {
		for _, r := range roots {
			if err := ensureRootDirs(r.Dir, c.Modules); err != nil {
				log.Printf("资源目录 %s 暂时用不了,本次跳过: %v", r.Dir, err)
			}
		}
	}
}

// ensureRootDirs 建好一个资源根与它下面的各模块子目录,返回建不出来的那一层。
func ensureRootDirs(dir string, modules []Module) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, m := range modules {
		if err := os.MkdirAll(filepath.Join(dir, m.Dir), 0o755); err != nil {
			return fmt.Errorf("%s: %w", filepath.Join(dir, m.Dir), err)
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
	home, err := prepareRoots(base, c.HomeRoot, Default().HomeRoot)
	if err != nil {
		return fmt.Errorf("home_root: %w", err)
	}
	privacy, err := prepareRoots(base, c.PrivacyRoot, Default().PrivacyRoot)
	if err != nil {
		return fmt.Errorf("privacy_root: %w", err)
	}
	if err := separateRoots(home, privacy); err != nil {
		return err
	}
	c.HomeRoots, c.PrivacyRoots = home, privacy

	modules, err := mergeModules(c.Modules)
	if err != nil {
		return err
	}
	c.Modules = modules
	return c.prepareTranscode(base)
}

// prepareRoots 把配置里的资源根解析成绝对路径:第一个是主根(URL 里不带前缀),
// 其余的按目录名各取一段前缀(名字重复或不可用时退回 rootN)。
func prepareRoots(base string, raw, def Roots) ([]RootPath, error) {
	if len(raw) == 0 {
		raw = def
	}
	out := make([]RootPath, 0, len(raw))
	used := map[string]bool{}
	for i, p := range raw {
		p = strings.TrimSpace(p)
		if p == "" {
			return nil, fmt.Errorf("第 %d 个资源根是空路径", i+1)
		}
		dir := resolve(base, p)
		for _, prev := range out {
			if sameOrNested(dir, prev.Dir) {
				return nil, fmt.Errorf("资源根重复或互相嵌套: %s 与 %s", prev.Dir, dir)
			}
		}
		rp := RootPath{Dir: dir}
		if i > 0 {
			rp.Alias = aliasFor(dir, used)
		}
		out = append(out, rp)
	}
	return out, nil
}

// aliasFor 给附加资源根取一段 URL 前缀:用目录名,不可用或重名时退回 rootN / 加序号。
func aliasFor(dir string, used map[string]bool) string {
	name := filepath.Base(filepath.Clean(dir))
	if !usableAlias(name) {
		name = "root"
	}
	alias := name
	for n := 2; used[alias]; n++ {
		alias = fmt.Sprintf("%s-%d", name, n)
	}
	used[alias] = true
	return alias
}

// usableAlias 判断目录名能不能当 URL 前缀:单个路径段、不是隐藏名、不含 Windows 非法字符。
// 允许中文等非 ASCII 字符(URL 里会逐段转义)。
func usableAlias(name string) bool {
	if name == "" || name == "." || name == ".." || name[0] == '.' || name[0] == '$' {
		return false
	}
	return !strings.ContainsAny(name, `/\:*?"<>|`) && !strings.ContainsRune(name, 0)
}

// sameOrNested 判断两个目录是否相同或一个在另一个里面:资源根重叠会让同一批文件出现两次,
// 也会让隐私根从主站漏出去。
func sameOrNested(a, b string) bool {
	rel, err := filepath.Rel(a, b)
	if err != nil { // 不同盘符时 Rel 会报错,那自然不重叠
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// separateRoots 确认隐私根与普通根互不重叠。
func separateRoots(home, privacy []RootPath) error {
	for _, h := range home {
		for _, p := range privacy {
			if sameOrNested(h.Dir, p.Dir) || sameOrNested(p.Dir, h.Dir) {
				return fmt.Errorf("home_root 与 privacy_root 不能相同或互相包含: %s 与 %s", h.Dir, p.Dir)
			}
		}
	}
	return nil
}

// allRoots 是两份资源根合在一起(普通在前),校验与日志里用。
func (c *Config) allRoots() []RootPath {
	out := make([]RootPath, 0, len(c.HomeRoots)+len(c.PrivacyRoots))
	out = append(out, c.HomeRoots...)
	return append(out, c.PrivacyRoots...)
}

// prepareTranscode 补齐转码段里的空值,并把缓存目录解析成绝对路径。
// 空字段按默认值补上(配置文件里写了 transcode 但漏了某项时也有合理行为)。
func (c *Config) prepareTranscode(base string) error {
	def := defaultTranscode()
	t := &c.Transcode
	if t.FFmpeg == "" {
		t.FFmpeg = def.FFmpeg
	}
	if t.Cache == "" {
		t.Cache = def.Cache
	}
	if t.HLSTime <= 0 {
		t.HLSTime = def.HLSTime
	}
	if t.MaxJobs <= 0 {
		t.MaxJobs = def.MaxJobs
	}
	if len(t.Args) == 0 {
		t.Args = def.Args
	}
	c.TranscodeCache = resolve(base, t.Cache)
	for _, r := range c.allRoots() {
		if c.TranscodeCache == r.Dir {
			return fmt.Errorf("transcode.cache 不能与资源根相同: %s", c.TranscodeCache)
		}
	}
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
		if m.PageSize < 0 {
			return nil, fmt.Errorf("模块 %s 的 page_size 不能为负数: %d", m.Kind, m.PageSize)
		}
		if m.PageSize == 0 && base != nil { // 没写就跟默认模块一样,视频 25、其余 50
			m.PageSize = base.PageSize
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
	"api":    true,
	"tc":     true,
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

// createFromTemplate 生成缺失的配置文件:优先整份复制同目录下的模板(内容格式原样保留,
// 手写注释式的排版都在),模板不在时退回把内置默认值落盘。
func createFromTemplate(path string, cfg *Config) error {
	tpl := filepath.Join(filepath.Dir(path), templateName)
	if _, err := os.Stat(tpl); err != nil {
		return writeDefault(path, cfg)
	}
	raw, err := os.ReadFile(tpl)
	if err != nil {
		return fmt.Errorf("读取模板失败 %s: %w", tpl, err)
	}
	// 先验一遍:模板坏了就别把它复制成配置,免得下次启动读到的是一份烂配置。
	var probe Config
	if err := json.Unmarshal(raw, &probe); err != nil {
		return fmt.Errorf("模板 %s 不是合法 JSON: %w", tpl, err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		return fmt.Errorf("按模板生成配置失败 %s: %w", path, err)
	}
	cfg.TemplatePath = tpl
	return nil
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
