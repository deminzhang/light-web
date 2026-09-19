package server_test

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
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

// TestMkdir 覆盖上传位置的新建子文件夹:能一次建多级、建完就是上传目标、名字不合法一律拒绝。
func TestMkdir(t *testing.T) {
	ts, root := newServerRoot(t, "")
	c := noRedirect()
	videoDir := filepath.Join(root, "Data", "home", "video")

	// 新建一个子文件夹:回到列表页时它就是上传目标
	resp, _ := post(t, ts, c, "/video/mkdir", url.Values{"dir": {"合集"}})
	if resp.StatusCode != http.StatusSeeOther || flash(t, resp, "err") != "" {
		t.Fatalf("新建文件夹 = %d %q", resp.StatusCode, flash(t, resp, "err"))
	}
	if msg := flash(t, resp, "ok"); !strings.Contains(msg, "合集") {
		t.Errorf("成功提示 = %q", msg)
	}
	if dir := flash(t, resp, "dir"); dir != "合集" {
		t.Errorf("新建后回跳的文件夹 = %q, 期望 合集", dir)
	}
	if info, err := os.Stat(filepath.Join(videoDir, "合集")); err != nil || !info.IsDir() {
		t.Fatalf("磁盘上没有建出文件夹: %v", err)
	}

	// 列表页把新建的文件夹当作上传目标,接着就能传进去
	_, body := get(t, ts, c, "/video?dir="+url.QueryEscape("合集"))
	if !strings.Contains(body, `<option value="合集" selected>合集</option>`) {
		t.Errorf("新建的文件夹没成为上传目标: %.400s", body)
	}
	if resp, _ := uploadPost(t, ts, c, "/video/upload", "合集", map[string]string{"片.mp4": "x"}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("传到新建的文件夹 = %d", resp.StatusCode)
	}
	if _, body := get(t, ts, c, "/video"); !strings.Contains(body, `data-name="合集/片.mp4"`) {
		t.Errorf("文件没落到新建的文件夹里: %.300s", body)
	}

	// 多级文件夹一次建好
	if resp, _ := post(t, ts, c, "/video/mkdir", url.Values{"dir": {"剧集/第一季"}}); flash(t, resp, "err") != "" {
		t.Fatalf("建多级文件夹 = %q", flash(t, resp, "err"))
	}
	if info, err := os.Stat(filepath.Join(videoDir, "剧集", "第一季")); err != nil || !info.IsDir() {
		t.Errorf("多级文件夹没建出来: %v", err)
	}

	// 已经存在的当成功提示:重复点一下不该报红
	resp, _ = post(t, ts, c, "/video/mkdir", url.Values{"dir": {"合集"}})
	if flash(t, resp, "err") != "" || !strings.Contains(flash(t, resp, "ok"), "已经存在") {
		t.Errorf("重复新建的提示 = ok %q / err %q", flash(t, resp, "ok"), flash(t, resp, "err"))
	}

	// 不合法的名字:空、越界、隐藏目录、盘符、撞上已有文件 —— 一个都不该动磁盘
	for _, c1 := range []struct{ name, dir, want string }{
		{"空名字", "", "先填个名字"},
		{"只有空格", "   ", "先填个名字"},
		{"越界", "../逃逸", "不合法"},
		{"穿到上级", "剧集/../../逃逸", "不合法"},
		{"隐藏目录", ".cache", "不合法"},
		{"隐藏段", "合集/.git", "不合法"},
		{"盘符", `C:\temp`, "不合法"},
		{"撞上已有文件", "影片.mp4", "同名文件"},
	} {
		resp, _ := post(t, ts, c, "/video/mkdir", url.Values{"dir": {c1.dir}})
		if resp.StatusCode != http.StatusSeeOther {
			t.Errorf("%s: 状态 = %d, 期望 303", c1.name, resp.StatusCode)
			continue
		}
		if msg := flash(t, resp, "err"); !strings.Contains(msg, c1.want) {
			t.Errorf("%s(%q) 的提示 = %q, 期望包含 %q", c1.name, c1.dir, msg, c1.want)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "逃逸")); !os.IsNotExist(err) {
		t.Error("越界的文件夹居然建出来了")
	}
	if _, err := os.Stat(filepath.Join(root, "Data", "home", "audio", "合集")); !os.IsNotExist(err) {
		t.Error("新建的文件夹跑到了别的模块")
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

// TestDelete 覆盖删除文件:删掉后列表与媒体直链都没了,以及目录 / 越界 / 重复删除的拒绝路径。
func TestDelete(t *testing.T) {
	ts := newTestServer(t)
	c := noRedirect()

	// 页面上确实挂了删除表单,且删除前问一句
	if _, body := get(t, ts, c, "/novels"); !strings.Contains(body, `action="/novels/delete"`) ||
		!strings.Contains(body, "onsubmit=") {
		t.Errorf("列表页里没有删除表单: %.300s", body)
	}

	// 子目录里的文件也删得掉,删完回到所在文件夹
	if resp, _ := uploadPost(t, ts, c, "/video/upload", "卷", map[string]string{"临时.mp4": "x"}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("准备子目录文件失败: %d", resp.StatusCode)
	}
	resp, _ := post(t, ts, c, "/video/delete", url.Values{"rel": {"卷/临时.mp4"}})
	if resp.StatusCode != http.StatusSeeOther || flash(t, resp, "err") != "" {
		t.Fatalf("删除 = %d %q", resp.StatusCode, flash(t, resp, "err"))
	}
	if msg := flash(t, resp, "ok"); !strings.Contains(msg, "已删除") {
		t.Errorf("删除提示 = %q", msg)
	}
	if dir := flash(t, resp, "dir"); dir != "卷" {
		t.Errorf("删除后的回跳文件夹 = %q, 期望 卷", dir)
	}
	if _, body := get(t, ts, c, "/video"); strings.Contains(body, "临时.mp4") {
		t.Errorf("删除后列表里还有这个文件: %.300s", body)
	}
	if resp, _ := getMedia(t, ts, c, "/media/video/"+url.PathEscape("卷/临时.mp4")); resp.StatusCode != http.StatusNotFound {
		t.Errorf("删除后取直链 = %d, 期望 404", resp.StatusCode)
	}
	// 只删文件不删目录:空掉的"卷"还在上传目标的候选里
	if _, body := get(t, ts, c, "/video"); !strings.Contains(body, `<option value="卷">卷</option>`) {
		t.Errorf("删除文件连带弄没了目录: %.400s", body)
	}

	for _, c1 := range []struct {
		name string
		rel  string
		want int
	}{
		{"目标是目录", "卷", http.StatusNotFound},
		{"越界", "../../config.json", http.StatusBadRequest},
		{"空路径", "", http.StatusBadRequest},
		{"已经被删掉了", "卷/临时.mp4", http.StatusNotFound},
	} {
		resp, _ := post(t, ts, c, "/video/delete", url.Values{"rel": {c1.rel}})
		if resp.StatusCode != c1.want {
			t.Errorf("%s: 删除 %q = %d, 期望 %d", c1.name, c1.rel, resp.StatusCode, c1.want)
		}
	}
}

// TestWriteWhileStreaming 确认正在被媒体流读着的文件也能改名 / 删除。
// Go 的 os.Open 在 Windows 上不共享删除,从前"一边播一边改名 / 删除"必定失败,
// 页面上就表现为点了没反应;媒体流改用 openShared 打开后不该再被自己的流挡住。
// (流故意不读完:服务端的读句柄就一直是开着的,正是用户"先看后改名"的情形。)
func TestWriteWhileStreaming(t *testing.T) {
	ts, root := tcServer(t, "", map[string]string{"Data/home/video/在播.mp4": strings.Repeat("v", 64<<20)}, nil)
	c := noRedirect()
	dir := filepath.Join(root, "Data", "home", "video")

	live, err := http.Get(ts.URL + "/media/video/" + url.PathEscape("在播.mp4"))
	if err != nil {
		t.Fatalf("起流失败: %v", err)
	}
	defer live.Body.Close()
	if live.StatusCode != http.StatusOK {
		t.Fatalf("起流 = %d", live.StatusCode)
	}

	resp, _ := post(t, ts, c, "/video/rename", url.Values{"rel": {"在播.mp4"}, "name": {"改名了.mp4"}})
	if msg := flash(t, resp, "err"); msg != "" {
		t.Fatalf("流还开着就改名: %q, 期望成功", msg)
	}
	if _, err := os.Stat(filepath.Join(dir, "改名了.mp4")); err != nil {
		t.Errorf("改名后磁盘上没有新名字: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "在播.mp4")); !os.IsNotExist(err) {
		t.Errorf("改名后旧名字还在: %v", err)
	}

	resp, _ = post(t, ts, c, "/video/delete", url.Values{"rel": {"改名了.mp4"}})
	if msg := flash(t, resp, "err"); msg != "" {
		t.Fatalf("流还开着就删除: %q, 期望成功", msg)
	}
	if _, err := os.Stat(filepath.Join(dir, "改名了.mp4")); !os.IsNotExist(err) {
		t.Errorf("删除后文件还在: %v", err)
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
	if resp, _ := post(t, ts, c, "/video/delete", url.Values{"rel": {"影片.mp4"}}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("关掉写操作后删除 = %d, 期望 403", resp.StatusCode)
	}
	if resp, _ := post(t, ts, c, "/video/mkdir", url.Values{"dir": {"新目录"}}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("关掉写操作后新建文件夹 = %d, 期望 403", resp.StatusCode)
	}
	_, body := get(t, ts, c, "/video")
	for _, want := range []string{"upform", "ops", "上传到当前文件夹", "新建文件夹"} {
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
	if resp, _ := post(t, ts, c, "/privacy/novels/delete", url.Values{"rel": {"隐私.txt"}}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("未登录删隐私站的文件 = %d, 期望 403", resp.StatusCode)
	}
	if resp, _ := post(t, ts, c, "/privacy/novels/mkdir", url.Values{"dir": {"卷"}}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("未登录在隐私站新建文件夹 = %d, 期望 403", resp.StatusCode)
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
	// 未登录那次删没删掉东西:文件还在;登录后删掉就真没了
	if _, body := get(t, ts, auth, "/privacy/novels"); !strings.Contains(body, "隐私.txt") {
		t.Errorf("未登录的删除请求动了文件: %.200s", body)
	}
	// 登录后新建文件夹落的是隐私资源根,而且马上能当上传目标
	if resp, _ := post(t, ts, auth, "/privacy/novels/mkdir", url.Values{"dir": {"卷"}}); flash(t, resp, "err") != "" {
		t.Fatalf("登录后在隐私站新建文件夹 = %q", flash(t, resp, "err"))
	}
	if _, body := get(t, ts, auth, "/privacy/novels?dir="+url.QueryEscape("卷")); !strings.Contains(body, `<option value="卷" selected>卷</option>`) {
		t.Errorf("隐私站新建的文件夹没成为上传目标: %.300s", body)
	}
	if _, body := get(t, ts, c, "/novels?dir="+url.QueryEscape("卷")); strings.Contains(body, `<option value="卷"`) {
		t.Errorf("隐私站新建的文件夹跑到了主站")
	}
	resp, _ = post(t, ts, auth, "/privacy/novels/delete", url.Values{"rel": {"隐私.txt"}})
	if resp.StatusCode != http.StatusSeeOther || flash(t, resp, "err") != "" {
		t.Fatalf("登录后删除 = %d %q", resp.StatusCode, flash(t, resp, "err"))
	}
	if _, body := get(t, ts, auth, "/privacy/novels"); strings.Contains(body, "隐私.txt") {
		t.Errorf("隐私站删除后列表里还有这个文件: %.200s", body)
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
