package server_test

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/deminzhang/light-web/internal/config"
	"github.com/deminzhang/light-web/internal/server"
)

const privacyPass = "验证密码"

// newTestServer 在临时目录里搭一份两资源根的数据,并返回跑起来的测试服务器。
func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	return newServerWith(t, "")
}

// newServerWith 同 newTestServer,额外把 extra 拼进 config.json(用于关掉写操作这类变体)。
func newServerWith(t *testing.T, extra string) *httptest.Server {
	t.Helper()
	ts, _ := newServerRoot(t, extra)
	return ts
}

// newServerRoot 同 newServerWith,但把资源根也交出来:有些测试要直接看磁盘上多了什么。
func newServerRoot(t *testing.T, extra string) (*httptest.Server, string) {
	t.Helper()
	root := t.TempDir()
	cfgPath := filepath.Join(root, "config.json")
	body := `{"host":"127.0.0.1","port":8080,"privacy_pass":"` + privacyPass + `","scan_cache_ttl":0` + extra + `}`
	if err := os.WriteFile(cfgPath, []byte(body), 0o644); err != nil {
		t.Fatalf("写配置失败: %v", err)
	}
	cfg, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatalf("建资源目录失败: %v", err)
	}
	files := map[string]string{
		"Data/home/video/影片.mp4":     strings.Repeat("v", 4096),
		"Data/home/soft/tool.apk":    "apk-bytes",
		"Data/home/novels/书.txt":     "第一章 甲\n正文一\n\n第二章 乙\n正文二\n",
		"Data/home/image/a.jpg":      "jpeg-bytes",
		"Data/home/books/表.csv":      "a,b\n1,2\n",
		"Data/home/books/旧文.doc":     "doc-bytes",
		"Data/home/books/手册.pdf":     "%PDF-1.4\n1 0 obj\n<<>>\nendobj\ntrailer\n%%EOF\n",
		"Data/privacy/video/秘密.mp4":  strings.Repeat("s", 2048),
		"Data/privacy/novels/隐私.txt": "第一章 一\n内容一\n第二章 二\n内容二\n",
		"Data/privacy/image/私图.jpg":  "jpeg-bytes",
		"Data/home/novels/不该看见.txt":  "", // 主站文件不应出现在隐私站
	}
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("建目录失败: %v", err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("写文件失败: %v", err)
		}
	}
	srv, err := server.New(cfg)
	if err != nil {
		t.Fatalf("初始化服务失败: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts, root
}

// get 发一个带 Accept: text/html 的 GET(模拟浏览器导航),返回响应与响应体文本。
func get(t *testing.T, ts *httptest.Server, c *http.Client, path string) (*http.Response, string) {
	t.Helper()
	return fetch(t, ts, c, path, "text/html")
}

// getMedia 发一个媒体请求(不带 text/html),模拟 <video>/<img> 的取流。
func getMedia(t *testing.T, ts *httptest.Server, c *http.Client, path string) (*http.Response, string) {
	t.Helper()
	return fetch(t, ts, c, path, "video/*,image/*,*/*;q=0.8")
}

func fetch(t *testing.T, ts *httptest.Server, c *http.Client, path, accept string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, ts.URL+path, nil)
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	req.Header.Set("Accept", accept)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("请求 %s 失败: %v", path, err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("读取响应失败: %v", err)
	}
	return resp, string(b)
}

// TestModulePages 检查六个模块都能列出各自目录下的文件。
func TestModulePages(t *testing.T) {
	ts := newTestServer(t)
	c := &http.Client{}
	cases := []struct{ path, want string }{
		{"/", "媒体中心"},
		{"/video", "影片.mp4"},
		{"/image", "a.jpg"},
		{"/books", "表.csv"},
		{"/novels", "书.txt"},
		{"/soft", "tool.apk"},
		{"/audio", "这里还没有资源"},
	}
	for _, c1 := range cases {
		resp, body := get(t, ts, c, c1.path)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("GET %s = %d, 期望 200", c1.path, resp.StatusCode)
		}
		if !strings.Contains(body, c1.want) {
			t.Errorf("GET %s 的页面里没有 %q", c1.path, c1.want)
		}
	}
	for _, c1 := range []struct {
		path string
		want int
	}{
		{"/nope", http.StatusNotFound},
		{"/audio/read", http.StatusNotFound},           // 音频没有阅读页
		{"/books/read", http.StatusBadRequest},         // 缺少 f 参数
		{"/media/audio/", http.StatusBadRequest},       // 缺少文件名
		{"/media/audio/none.mp3", http.StatusNotFound}, // 文件不存在
	} {
		resp, _ := get(t, ts, c, c1.path)
		if resp.StatusCode != c1.want {
			t.Errorf("GET %s = %d, 期望 %d", c1.path, resp.StatusCode, c1.want)
		}
	}
}

// TestMediaServing 检查直链、Range 断点、安装包附件头与各模块的内容类型。
func TestMediaServing(t *testing.T) {
	ts := newTestServer(t)
	c := &http.Client{}

	resp, _ := get(t, ts, c, "/media/video/"+url.PathEscape("影片.mp4"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("整文件请求 = %d, 期望 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "video/mp4" {
		t.Errorf("Content-Type = %q", ct)
	}
	if resp.Header.Get("Accept-Ranges") != "bytes" {
		t.Errorf("缺少 Accept-Ranges: %v", resp.Header)
	}

	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/media/video/"+url.PathEscape("影片.mp4"), nil)
	req.Header.Set("Range", "bytes=10-19")
	rr, err := c.Do(req)
	if err != nil {
		t.Fatalf("Range 请求失败: %v", err)
	}
	defer rr.Body.Close()
	part, _ := io.ReadAll(rr.Body)
	if rr.StatusCode != http.StatusPartialContent || len(part) != 10 {
		t.Errorf("Range 请求 = %d, %d 字节, 期望 206 与 10 字节", rr.StatusCode, len(part))
	}
	if cr := rr.Header.Get("Content-Range"); cr != "bytes 10-19/4096" {
		t.Errorf("Content-Range = %q", cr)
	}

	resp, _ = get(t, ts, c, "/media/soft/tool.apk")
	if d := resp.Header.Get("Content-Disposition"); !strings.HasPrefix(d, "attachment") {
		t.Errorf("安装包 Content-Disposition = %q, 期望附件下载", d)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/vnd.android.package-archive" {
		t.Errorf("apk Content-Type = %q", ct)
	}
}

// TestTraversalBlocked 确认任何越界路径都读不到资源根以外的文件。
func TestTraversalBlocked(t *testing.T) {
	ts := newTestServer(t)
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, path := range []string{
		"/media/video/..%2f..%2fconfig.json",
		"/media/video/%2e%2e%2f%2e%2e%2fconfig.json",
		"/media/video/....//config.json",
		"/media/video/C:%5CWindows%5Cwin.ini",
		"/media/video/",
		"/media/video/%00",
	} {
		resp, body := get(t, ts, c, path)
		if resp.StatusCode == http.StatusOK || strings.Contains(body, "privacy_pass") {
			t.Errorf("GET %s = %d, 泄露了资源根以外的内容", path, resp.StatusCode)
		}
	}
}

// TestPrivacyGate 覆盖整站鉴权:未登录只给登录页,登录后放行,退出即失效。
func TestPrivacyGate(t *testing.T) {
	ts := newTestServer(t)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	c := &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	resp, body := get(t, ts, c, "/privacy/")
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("未登录访问 /privacy/ = %d, 期望 302", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); !strings.HasPrefix(loc, "/privacy/login") {
		t.Errorf("未登录跳转 = %q", loc)
	}
	if strings.Contains(body, "秘密.mp4") {
		t.Errorf("未登录的响应里出现了隐私文件: %.200s", body)
	}

	// 页面请求:跳登录页。
	for _, path := range []string{"/privacy/image", "/privacy/novels", "/privacy/books/read?f=" + url.QueryEscape("隐私.txt")} {
		resp, _ := get(t, ts, c, path)
		if resp.StatusCode != http.StatusFound || !strings.HasPrefix(resp.Header.Get("Location"), "/privacy/login") {
			t.Errorf("未登录访问 %s = %d %q, 期望 302 到登录页", path, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	// 媒体请求:直接 403,不做跳转。
	for _, path := range []string{"/privacy/media/video/" + url.PathEscape("秘密.mp4"), "/privacy/media/image/" + url.PathEscape("私图.jpg")} {
		resp, _ := getMedia(t, ts, c, path)
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("未登录取 %s = %d, 期望 403", path, resp.StatusCode)
		}
	}

	// 登录页的样式脚本不进密码门:挡了的话登录页就是一张没有样式的白页
	for _, path := range []string{"/privacy/static/style.css", "/privacy/static/app.js"} {
		resp, body := get(t, ts, c, path)
		if resp.StatusCode != http.StatusOK || len(body) == 0 {
			t.Errorf("未登录取 %s = %d, %d 字节, 期望 200", path, resp.StatusCode, len(body))
		}
	}
	// 静态资源放行不等于整站放行:越界的静态路径照旧读不到东西
	for _, path := range []string{"/privacy/static/%2e%2e/config.json", "/privacy/static/..%2ftemplates%2flogin.html"} {
		resp, body := get(t, ts, c, path)
		if resp.StatusCode == http.StatusOK || strings.Contains(body, "privacy_pass") {
			t.Errorf("未登录取 %s = %d, 泄露了静态目录以外的内容", path, resp.StatusCode)
		}
	}

	// 错误密码
	resp, _ = post(t, ts, c, "/privacy/login", url.Values{"pass": {"wrong"}})
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("错误密码 = %d, 期望 401", resp.StatusCode)
	}
	if len(resp.Cookies()) != 0 {
		t.Errorf("错误密码不应下发 cookie: %v", resp.Cookies())
	}

	// 正确密码
	resp, _ = post(t, ts, c, "/privacy/login", url.Values{"pass": {privacyPass}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("正确密码 = %d, 期望 303", resp.StatusCode)
	}
	ck := findCookie(resp, "privacy")
	if ck == nil || !ck.HttpOnly || ck.Path != "/privacy" || ck.SameSite != http.SameSiteLaxMode {
		t.Fatalf("登录 cookie 属性不对: %+v", ck)
	}

	resp, body = get(t, ts, c, "/privacy/")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("登录后 /privacy/ = %d, 期望 200", resp.StatusCode)
	}
	for _, want := range []string{"隐私专区", "视频", "图片", "小说", "1 个文件"} {
		if !strings.Contains(body, want) {
			t.Errorf("隐私主页缺少 %q", want)
		}
	}
	if strings.Contains(body, "不该看见") {
		t.Errorf("隐私站里出现了主站文件")
	}
	_, body = get(t, ts, c, "/privacy/novels")
	if !strings.Contains(body, "隐私.txt") || strings.Contains(body, "不该看见") {
		t.Errorf("隐私小说列表串了主站数据: %.200s", body)
	}

	resp, _ = getMedia(t, ts, c, "/privacy/media/video/"+url.PathEscape("秘密.mp4"))
	if resp.StatusCode != http.StatusOK {
		t.Errorf("登录后取隐私媒体 = %d, 期望 200", resp.StatusCode)
	}

	// 退出后立即失效
	resp, _ = get(t, ts, c, "/privacy/logout")
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("退出 = %d, 期望 303", resp.StatusCode)
	}
	resp, _ = getMedia(t, ts, c, "/privacy/media/video/"+url.PathEscape("秘密.mp4"))
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("退出后取隐私媒体 = %d, 期望 403", resp.StatusCode)
	}
}

// TestLoginRedirectSafety 确认 next 只能跳回隐私站内部。
func TestLoginRedirectSafety(t *testing.T) {
	ts := newTestServer(t)
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	cases := map[string]string{
		"https://evil.example/x": "/privacy/",
		"//evil.example/x":       "/privacy/",
		"/etc/passwd":            "/privacy/",
		"":                       "/privacy/",
		"/privacy/novels":        "/privacy/novels",
	}
	for next, want := range cases {
		resp, _ := post(t, ts, c, "/privacy/login", url.Values{"pass": {privacyPass}, "next": {next}})
		if got := resp.Header.Get("Location"); got != want {
			t.Errorf("next=%q 跳到 %q, 期望 %q", next, got, want)
		}
	}
}

// TestReader 覆盖分章阅读与不支持格式的提示。
func TestReader(t *testing.T) {
	ts := newTestServer(t)
	c := &http.Client{}
	resp, body := get(t, ts, c, "/novels/read?f="+url.QueryEscape("书.txt"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("阅读页 = %d, 期望 200", resp.StatusCode)
	}
	for _, want := range []string{"共 2 章", "第一章 甲", "正文一", "下一章"} {
		if !strings.Contains(body, want) {
			t.Errorf("阅读页缺少 %q", want)
		}
	}
	_, body = get(t, ts, c, "/books/read?f="+url.QueryEscape("表.csv"))
	if !strings.Contains(body, "<td>a</td>") || !strings.Contains(body, "2 行") {
		t.Errorf("csv 未渲染成表格: %.200s", body)
	}
	_, body = get(t, ts, c, "/books/read?f=nope.epub")
	if !strings.Contains(body, "404") && !strings.Contains(body, "not found") {
		t.Errorf("不存在的文件应 404: %.120s", body)
	}
}

func post(t *testing.T, ts *httptest.Server, c *http.Client, path string, form url.Values) (*http.Response, string) {
	t.Helper()
	resp, err := c.PostForm(ts.URL+path, form)
	if err != nil {
		t.Fatalf("POST %s 失败: %v", path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func findCookie(resp *http.Response, name string) *http.Cookie {
	for _, c := range resp.Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}
