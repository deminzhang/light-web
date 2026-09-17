package server_test

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// noRedirect 是不自动跟随跳转的客户端,用来看清写操作的 303 与 Location。
func noRedirect() *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// uploadPost 用 multipart 表单提交一批文件;dir 是目标文件夹。
func uploadPost(t *testing.T, ts *httptest.Server, c *http.Client, path, dir string, files map[string]string) (*http.Response, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("dir", dir); err != nil {
		t.Fatalf("写 dir 字段失败: %v", err)
	}
	for name, content := range files {
		fw, err := mw.CreateFormFile("file", name)
		if err != nil {
			t.Fatalf("构造文件字段失败: %v", err)
		}
		if _, err := fw.Write([]byte(content)); err != nil {
			t.Fatalf("写文件内容失败: %v", err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("收尾 multipart 失败: %v", err)
	}
	resp, err := c.Post(ts.URL+path, mw.FormDataContentType(), &buf)
	if err != nil {
		t.Fatalf("POST %s 失败: %v", path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

// flash 读出 303 跳转里挂的提示文本。
func flash(t *testing.T, resp *http.Response, key string) string {
	t.Helper()
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatalf("Location %q 解析失败: %v", resp.Header.Get("Location"), err)
	}
	return loc.Query().Get(key)
}

// TestUpload 覆盖上传:进模块根目录、自动建子目录、一次多个文件,以及各种不合格的输入。
func TestUpload(t *testing.T) {
	ts := newTestServer(t)
	c := noRedirect()

	resp, _ := uploadPost(t, ts, c, "/video/upload", "", map[string]string{"新片.mp4": "mp4-bytes"})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("上传 = %d, 期望 303", resp.StatusCode)
	}
	if msg := flash(t, resp, "ok"); !strings.Contains(msg, "新片.mp4") {
		t.Errorf("成功提示 = %q", msg)
	}
	if _, body := get(t, ts, c, "/video"); !strings.Contains(body, "新片.mp4") {
		t.Errorf("上传后列表里没有新文件: %.200s", body)
	}
	resp, body := getMedia(t, ts, c, "/media/video/"+url.PathEscape("新片.mp4"))
	if resp.StatusCode != http.StatusOK || body != "mp4-bytes" {
		t.Errorf("取上传的文件 = %d %q", resp.StatusCode, body)
	}

	// 子目录不存在时自动建,并落到那个文件夹
	resp, _ = uploadPost(t, ts, c, "/video/upload", "合集/第二季", map[string]string{"第二集.mp4": "x", "第三集.mp4": "y"})
	if resp.StatusCode != http.StatusSeeOther || flash(t, resp, "err") != "" {
		t.Fatalf("上传到子目录 = %d %q", resp.StatusCode, flash(t, resp, "err"))
	}
	if _, body := get(t, ts, c, "/video"); !strings.Contains(body, `data-name="合集/第二季/第二集.mp4"`) {
		t.Errorf("子目录里没看到上传的文件: %.300s", body)
	}

	bad := []struct {
		name string
		dir  string
		file map[string]string
		want string
	}{
		{"扩展名不属于本模块", "", map[string]string{"说明.txt": "x"}, "不属于"},
		{"目标目录越界", "../逃逸", map[string]string{"a.mp4": "x"}, "目标文件夹不合法"},
		{"目标目录是隐藏目录", ".cache", map[string]string{"a.mp4": "x"}, "目标文件夹不合法"},
		{"文件名带非法字符", "", map[string]string{"坏:名.mp4": "x"}, "文件名不合法"},
		{"重名文件", "", map[string]string{"影片.mp4": "x"}, "已经存在"},
	}
	for _, c1 := range bad {
		resp, _ := uploadPost(t, ts, c, "/video/upload", c1.dir, c1.file)
		if resp.StatusCode != http.StatusSeeOther {
			t.Errorf("%s: 状态 = %d, 期望 303", c1.name, resp.StatusCode)
			continue
		}
		if msg := flash(t, resp, "err"); !strings.Contains(msg, c1.want) {
			t.Errorf("%s: 提示 = %q, 期望包含 %q", c1.name, msg, c1.want)
		}
	}

	// 没带文件的表单
	resp, _ = post(t, ts, c, "/video/upload", url.Values{"dir": {""}})
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("非 multipart 表单 = %d, 期望 400", resp.StatusCode)
	}

	// 上传的文件必须只出现在上传的那个模块里
	if _, body := get(t, ts, c, "/audio"); strings.Contains(body, "新片.mp4") {
		t.Errorf("上传的文件串到了别的模块")
	}
}

// TestRenameAndMove 覆盖重命名与移动到本模块子文件夹,以及两种操作的拒绝路径。
func TestRenameAndMove(t *testing.T) {
	ts := newTestServer(t)
	c := noRedirect()

	resp, _ := post(t, ts, c, "/novels/rename", url.Values{"rel": {"书.txt"}, "name": {"新书.txt"}})
	if resp.StatusCode != http.StatusSeeOther || flash(t, resp, "err") != "" {
		t.Fatalf("重命名 = %d %q", resp.StatusCode, flash(t, resp, "err"))
	}
	if _, body := get(t, ts, c, "/novels"); !strings.Contains(body, "新书.txt") || strings.Contains(body, ">书.txt<") {
		t.Errorf("重命名后的列表不对: %.300s", body)
	}
	if resp, body := get(t, ts, c, "/novels/read?f="+url.QueryEscape("新书.txt")); resp.StatusCode != http.StatusOK || !strings.Contains(body, "第一章 甲") {
		t.Errorf("重命名后阅读页 = %d: %.200s", resp.StatusCode, body)
	}

	for _, c1 := range []struct {
		name string
		form url.Values
		want string
	}{
		{"撞上已有文件", url.Values{"rel": {"新书.txt"}, "name": {"不该看见.txt"}}, "已经存在"},
		{"扩展名不属于本模块", url.Values{"rel": {"新书.txt"}, "name": {"新书.exe"}}, "不属于"},
		{"名字非法", url.Values{"rel": {"新书.txt"}, "name": {".."}}, "文件名不合法"},
	} {
		resp, _ := post(t, ts, c, "/novels/rename", c1.form)
		if msg := flash(t, resp, "err"); !strings.Contains(msg, c1.want) {
			t.Errorf("%s: 提示 = %q, 期望包含 %q", c1.name, msg, c1.want)
		}
	}
	if resp, _ := post(t, ts, c, "/novels/rename", url.Values{"rel": {"没有这个.txt"}, "name": {"x.txt"}}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("重命名不存在的文件 = %d, 期望 404", resp.StatusCode)
	}

	// 移动到新建的子文件夹,再从子文件夹移回根目录
	resp, _ = post(t, ts, c, "/novels/move", url.Values{"rel": {"新书.txt"}, "dir": {"卷"}})
	if resp.StatusCode != http.StatusSeeOther || flash(t, resp, "err") != "" {
		t.Fatalf("移动 = %d %q", resp.StatusCode, flash(t, resp, "err"))
	}
	if _, body := get(t, ts, c, "/novels"); !strings.Contains(body, `data-name="卷/新书.txt"`) {
		t.Errorf("移动后没在子文件夹里: %.300s", body)
	}
	resp, _ = post(t, ts, c, "/novels/move", url.Values{"rel": {"卷/新书.txt"}, "dir": {""}})
	if resp.StatusCode != http.StatusSeeOther || flash(t, resp, "err") != "" {
		t.Fatalf("移动回根目录 = %d %q", resp.StatusCode, flash(t, resp, "err"))
	}
	if _, body := get(t, ts, c, "/novels"); !strings.Contains(body, `data-name="新书.txt"`) {
		t.Errorf("没移回根目录: %.300s", body)
	}

	for _, c1 := range []struct {
		name string
		form url.Values
		want string
	}{
		{"目标越界", url.Values{"rel": {"新书.txt"}, "dir": {"../../x"}}, "目标文件夹不合法"},
		{"目标目录穿越到上级", url.Values{"rel": {"新书.txt"}, "dir": {"../book"}}, "目标文件夹不合法"},
	} {
		resp, _ := post(t, ts, c, "/novels/move", c1.form)
		if msg := flash(t, resp, "err"); !strings.Contains(msg, c1.want) {
			t.Errorf("%s: 提示 = %q, 期望包含 %q", c1.name, msg, c1.want)
		}
	}
	if resp, _ := post(t, ts, c, "/novels/move", url.Values{"rel": {"没有这个.txt"}, "dir": {"卷"}}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("移动不存在的文件 = %d, 期望 404", resp.StatusCode)
	}

	// 目标文件夹里已经有个同名文件,以及原地不动的空操作
	if resp, _ := uploadPost(t, ts, c, "/video/upload", "子", map[string]string{"同.mp4": "x"}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("准备重名场景失败: %d", resp.StatusCode)
	}
	if resp, _ := uploadPost(t, ts, c, "/video/upload", "", map[string]string{"同.mp4": "y"}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("准备重名场景失败: %d", resp.StatusCode)
	}
	resp, _ = post(t, ts, c, "/video/move", url.Values{"rel": {"同.mp4"}, "dir": {"子"}})
	if msg := flash(t, resp, "err"); !strings.Contains(msg, "已经存在") {
		t.Errorf("移动到重名文件夹: 提示 = %q, 期望包含 %q", msg, "已经存在")
	}
	resp, _ = post(t, ts, c, "/video/move", url.Values{"rel": {"子/同.mp4"}, "dir": {"子"}})
	if msg := flash(t, resp, "ok"); !strings.Contains(msg, "已经在这个文件夹里") {
		t.Errorf("原地移动: 提示 = %q", msg)
	}
}

// TestWriteDisabled 确认 disable_write 时接口 403 且页面上没有表单。
func TestWriteDisabled(t *testing.T) {
	ts := newServerWith(t, `,"disable_write":true`)
	c := noRedirect()

	if resp, _ := uploadPost(t, ts, c, "/video/upload", "", map[string]string{"新片.mp4": "x"}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("关掉写操作后上传 = %d, 期望 403", resp.StatusCode)
	}
	if resp, _ := post(t, ts, c, "/video/rename", url.Values{"rel": {"影片.mp4"}, "name": {"改.mp4"}}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("关掉写操作后重命名 = %d, 期望 403", resp.StatusCode)
	}
	_, body := get(t, ts, c, "/video")
	for _, want := range []string{"upform", "ops", "上传到当前文件夹"} {
		if strings.Contains(body, want) {
			t.Errorf("关掉写操作后页面里还有 %q", want)
		}
	}
}

// TestPrivacyWriteNeedsSession 确认隐私站的上传只有登录后才放行。
func TestPrivacyWriteNeedsSession(t *testing.T) {
	ts := newTestServer(t)
	c := noRedirect()

	if resp, _ := uploadPost(t, ts, c, "/privacy/novels/upload", "", map[string]string{"新篇.txt": "x"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("未登录上传隐私站 = %d, 期望 403", resp.StatusCode)
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	auth := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if resp, _ := post(t, ts, auth, "/privacy/login", url.Values{"pass": {privacyPass}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("登录 = %d, 期望 303", resp.StatusCode)
	}
	resp, _ := uploadPost(t, ts, auth, "/privacy/novels/upload", "", map[string]string{"新篇.txt": "正文\n"})
	if resp.StatusCode != http.StatusSeeOther || flash(t, resp, "err") != "" {
		t.Fatalf("登录后上传 = %d %q", resp.StatusCode, flash(t, resp, "err"))
	}
	if _, body := get(t, ts, auth, "/privacy/novels"); !strings.Contains(body, "新篇.txt") {
		t.Errorf("隐私站列表里没有上传的文件: %.200s", body)
	}
	// 主站看不到隐私站的文件
	if _, body := get(t, ts, c, "/novels"); strings.Contains(body, "新篇.txt") {
		t.Errorf("隐私站的文件串到了主站")
	}
}

// TestPDFInPage 确认 pdf 走站内阅读页内嵌查看,而不是当附件下载。
func TestPDFInPage(t *testing.T) {
	ts := newTestServer(t)
	c := &http.Client{}

	resp, body := get(t, ts, c, "/books/read?f="+url.QueryEscape("手册.pdf"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("pdf 阅读页 = %d, 期望 200", resp.StatusCode)
	}
	for _, want := range []string{`class="pdfview"`, "/media/books/", "返回列表"} {
		if !strings.Contains(body, want) {
			t.Errorf("pdf 阅读页缺少 %q", want)
		}
	}
	if strings.Contains(body, "暂不支持在线阅读") {
		t.Errorf("pdf 仍被当成不支持的格式: %.200s", body)
	}

	resp, _ = getMedia(t, ts, c, "/media/books/"+url.PathEscape("手册.pdf"))
	if ct := resp.Header.Get("Content-Type"); ct != "application/pdf" {
		t.Errorf("pdf Content-Type = %q, 期望 application/pdf", ct)
	}
	if cd := resp.Header.Get("Content-Disposition"); cd != "" {
		t.Errorf("pdf 不该带附件的 Content-Disposition: %q", cd)
	}

	// .doc 有站内阅读页(能不能转成文字取决于本机 Word,这里只确认路由与页面)
	if resp, body := get(t, ts, c, "/books/read?f="+url.QueryEscape("旧文.doc")); resp.StatusCode != http.StatusOK || !strings.Contains(body, "返回列表") {
		t.Errorf(".doc 阅读页 = %d: %.200s", resp.StatusCode, body)
	}
}
