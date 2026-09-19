package server_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/deminzhang/light-web/internal/config"
	"github.com/deminzhang/light-web/internal/server"
)

// tcPayload 是 /api/transcode 的响应(能力说明与任务状态共用一套字段)。
type tcPayload struct {
	Enabled  bool     `json:"enabled"`
	Exts     []string `json:"exts"`
	FFmpeg   bool     `json:"ffmpeg"`
	MaxJobs  int      `json:"max_jobs"`
	Key      string   `json:"key"`
	State    string   `json:"state"`
	Segments int      `json:"segments"`
	URL      string   `json:"url"`
	Percent  *float64 `json:"percent"`
	Error    string   `json:"error"`
	Log      []string `json:"log"`
}

// tcServer 起一个测试服务器;extra 拼进 config.json,files 是额外写进临时资源根的文件
// (相对路径,如 Data/home/video/x.rmvb),before 在 server.New 之前跑,用来预置缓存目录。
func tcServer(t *testing.T, extra string, files map[string]string, before func(root string)) (*httptest.Server, string) {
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
	all := map[string]string{
		"Data/home/video/影片.mp4":    strings.Repeat("v", 4096),
		"Data/privacy/video/秘密.mp4": strings.Repeat("s", 2048),
	}
	for rel, content := range files {
		all[rel] = content
	}
	for rel, content := range all {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("建目录失败: %v", err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("写文件失败: %v", err)
		}
	}
	if before != nil {
		before(root)
	}
	srv, err := server.New(cfg)
	if err != nil {
		t.Fatalf("初始化服务失败: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(srv.Close) // 先停服务,再收掉可能还在跑的 ffmpeg
	t.Cleanup(ts.Close)
	return ts, root
}

// tcGet 请求转码接口并解析 JSON(非 JSON 响应留空结构)。
func tcGet(t *testing.T, ts *httptest.Server, c *http.Client, target string) (*http.Response, tcPayload) {
	t.Helper()
	resp, body := fetch(t, ts, c, target, "application/json")
	var d tcPayload
	if strings.HasPrefix(strings.TrimSpace(body), "{") {
		if err := json.Unmarshal([]byte(body), &d); err != nil {
			t.Fatalf("解析 %s 的 JSON 失败: %v (%.200s)", target, err, body)
		}
	}
	return resp, d
}

// tcAPI 拼一个视频文件的转码接口地址。
func tcAPI(rel string) string {
	return "/api/transcode?kind=video&rel=" + url.QueryEscape(rel)
}

// TestTranscodeCapability 能力说明要如实给出开关、扩展名表与并发上限。
func TestTranscodeCapability(t *testing.T) {
	ts, _ := tcServer(t, "", nil, nil)
	resp, d := tcGet(t, ts, &http.Client{}, "/api/transcode")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("能力说明 = %d, 期望 200", resp.StatusCode)
	}
	if !d.Enabled {
		t.Error("默认应当开启转码")
	}
	if d.MaxJobs != 2 {
		t.Errorf("max_jobs = %d, 期望 2", d.MaxJobs)
	}
	if got := resp.Header.Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
		t.Errorf("Content-Type = %q", got)
	}
	exts := map[string]bool{}
	for _, e := range d.Exts {
		exts[e] = true
	}
	// 浏览器播不了的都要转,能原生播的不能进这张表
	for _, want := range []string{"rmvb", "mkv", "avi", "flv"} {
		if !exts[want] {
			t.Errorf("扩展名表里缺少 %s: %v", want, d.Exts)
		}
	}
	for _, bad := range []string{"mp4", "webm", "mov"} {
		if exts[bad] {
			t.Errorf("%s 浏览器能直接播,不该进扩展名表: %v", bad, d.Exts)
		}
	}
}

// TestTranscodeDisabled 关掉转码后,接口只回报 disabled,不该起任何任务。
func TestTranscodeDisabled(t *testing.T) {
	ts, _ := tcServer(t, `,"transcode":{"enabled":false}`, map[string]string{"Data/home/video/旧片.rmvb": "rmvb-bytes"}, nil)
	c := &http.Client{}
	if _, d := tcGet(t, ts, c, "/api/transcode"); d.Enabled {
		t.Error("关掉后能力说明仍说 enabled")
	}
	resp, d := tcGet(t, ts, c, tcAPI("旧片.rmvb"))
	if resp.StatusCode != http.StatusOK || d.State != "disabled" {
		t.Errorf("转码 = %d %q, 期望 200 disabled", resp.StatusCode, d.State)
	}
	if !strings.Contains(d.Error, "转码") {
		t.Errorf("disabled 的说明 = %q, 期望是给用户看的中文", d.Error)
	}
}

// TestTranscodeNoFFmpeg ffmpeg 找不到时要给出明确提示,而不是静默失败。本机装了 ffmpeg 时跳过。
func TestTranscodeNoFFmpeg(t *testing.T) {
	ts, _ := tcServer(t, "", map[string]string{"Data/home/video/旧片.rmvb": "rmvb-bytes"}, nil)
	c := &http.Client{}
	if _, cap := tcGet(t, ts, c, "/api/transcode"); cap.FFmpeg {
		t.Skip("这台机器的 ffmpeg 找得到,跳过找不到时的提示")
	}
	resp, d := tcGet(t, ts, c, tcAPI("旧片.rmvb"))
	if resp.StatusCode != http.StatusOK || d.State != "error" {
		t.Fatalf("没有 ffmpeg 时 = %d %q, 期望 200 error", resp.StatusCode, d.State)
	}
	if !strings.Contains(d.Error, "ffmpeg") {
		t.Errorf("提示 = %q, 期望指明是 ffmpeg 的问题", d.Error)
	}
}

// TestTranscodeBadRequests 路径越界、文件不存在、格式不需要转码、模块不存在都要挡掉。
func TestTranscodeBadRequests(t *testing.T) {
	ts, _ := tcServer(t, "", map[string]string{"Data/home/video/旧片.rmvb": "rmvb-bytes"}, nil)
	c := &http.Client{}
	cases := []struct {
		path string
		want int
	}{
		{tcAPI("影片.mp4"), http.StatusBadRequest},                     // 原生格式不用转
		{tcAPI("没有这个.rmvb"), http.StatusNotFound},                    // 文件不存在
		{tcAPI("../秘密.mp4"), http.StatusBadRequest},                  // 越出模块目录
		{"/api/transcode?kind=nope&rel=x.rmvb", http.StatusNotFound}, // 模块不存在
		{"/api/transcode?kind=video", http.StatusOK},                 // 只给 kind = 能力说明
	}
	for _, tc := range cases {
		resp, _ := tcGet(t, ts, c, tc.path)
		if resp.StatusCode != tc.want {
			t.Errorf("%s = %d, 期望 %d", tc.path, resp.StatusCode, tc.want)
		}
	}
}

// TestTranscodePrivacyNeedsAuth 隐私站的产物(播放列表与分片)必须先登录。
func TestTranscodePrivacyNeedsAuth(t *testing.T) {
	const key = "0123456789abcdef"
	const playlist = "#EXTM3U\n#EXT-X-VERSION:3\n#EXTINF:1.0,\nseg00000.ts\n#EXT-X-ENDLIST\n"
	ts, _ := tcServer(t, "", map[string]string{"Data/privacy/video/私片.rmvb": "rmvb-bytes"}, func(root string) {
		// 主站与隐私站各放一份转好的产物:隐私那份必须挡住未登录的请求
		for _, dir := range []string{filepath.Join(root, "tc"), filepath.Join(root, "tc-privacy")} {
			if err := os.MkdirAll(filepath.Join(dir, key), 0o755); err != nil {
				t.Fatalf("建产物目录失败: %v", err)
			}
			if err := os.WriteFile(filepath.Join(dir, key, "index.m3u8"), []byte(playlist), 0o644); err != nil {
				t.Fatalf("写播放列表失败: %v", err)
			}
			if err := os.WriteFile(filepath.Join(dir, key, "seg00000.ts"), []byte("ts-bytes"), 0o644); err != nil {
				t.Fatalf("写分片失败: %v", err)
			}
		}
	})

	anon := &http.Client{}
	for _, p := range []string{"/privacy/tc/" + key + "/index.m3u8", "/privacy/tc/" + key + "/seg00000.ts"} {
		if resp, _ := getMedia(t, ts, anon, p); resp.StatusCode != http.StatusForbidden {
			t.Errorf("未登录取 %s = %d, 期望 403", p, resp.StatusCode)
		}
	}
	if resp, _ := tcGet(t, ts, anon, "/privacy/api/transcode?kind=video&rel="+url.QueryEscape("私片.rmvb")); resp.StatusCode != http.StatusForbidden {
		t.Errorf("未登录调隐私站转码接口 = %d, 期望 403", resp.StatusCode)
	}
	// 主站的产物本来就不该被隐私站拿到,但主站自己要能取
	if resp, body := getMedia(t, ts, anon, "/tc/"+key+"/index.m3u8"); resp.StatusCode != http.StatusOK || !strings.Contains(body, "#EXTM3U") {
		t.Errorf("主站取产物 = %d %.120s", resp.StatusCode, body)
	}
	// 产物名只认播放列表与分片,其余一概 404
	for _, bad := range []string{"/tc/" + key + "/secret.txt", "/tc/" + key + "/index.m3u8.bak", "/tc/不合法/index.m3u8"} {
		if resp, _ := getMedia(t, ts, anon, bad); resp.StatusCode != http.StatusNotFound {
			t.Errorf("取 %s = %d, 期望 404", bad, resp.StatusCode)
		}
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookie jar: %v", err)
	}
	auth := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if resp, _ := post(t, ts, auth, "/privacy/login", url.Values{"pass": {privacyPass}}); resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("登录 = %d, 期望 303", resp.StatusCode)
	}
	resp, body := getMedia(t, ts, auth, "/privacy/tc/"+key+"/index.m3u8")
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "#EXT-X-ENDLIST") {
		t.Errorf("登录后取播放列表 = %d %.120s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/vnd.apple.mpegurl" {
		t.Errorf("播放列表 Content-Type = %q", ct)
	}
	if resp, _ := getMedia(t, ts, auth, "/privacy/tc/"+key+"/seg00000.ts"); resp.StatusCode != http.StatusOK {
		t.Errorf("登录后取分片 = %d, 期望 200", resp.StatusCode)
	} else if ct := resp.Header.Get("Content-Type"); ct != "video/mp2t" {
		t.Errorf("分片 Content-Type = %q", ct)
	}
}

// TestTranscodeSweep 启动时清掉上次留下的半成品,转好的产物留着直接复用。
func TestTranscodeSweep(t *testing.T) {
	const done, half = "1111111111111111", "2222222222222222"
	ts, _ := tcServer(t, "", nil, func(root string) {
		write := func(key, playlist string) {
			dir := filepath.Join(root, "tc", key)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatalf("建产物目录失败: %v", err)
			}
			if err := os.WriteFile(filepath.Join(dir, "seg00000.ts"), []byte("ts-bytes"), 0o644); err != nil {
				t.Fatalf("写分片失败: %v", err)
			}
			if playlist != "" {
				if err := os.WriteFile(filepath.Join(dir, "index.m3u8"), []byte(playlist), 0o644); err != nil {
					t.Fatalf("写播放列表失败: %v", err)
				}
			}
		}
		write(done, "#EXTM3U\n#EXTINF:1.0,\nseg00000.ts\n#EXT-X-ENDLIST\n")
		write(half, "#EXTM3U\n#EXTINF:1.0,\nseg00000.ts\n") // 没有 ENDLIST = 半成品
	})

	c := &http.Client{}
	if resp, _ := getMedia(t, ts, c, "/tc/"+done+"/index.m3u8"); resp.StatusCode != http.StatusOK {
		t.Errorf("转好的产物重启后 = %d, 期望 200(应当直接复用)", resp.StatusCode)
	}
	if resp, _ := getMedia(t, ts, c, "/tc/"+half+"/index.m3u8"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("半成品重启后 = %d, 期望 404(启动时应当清掉)", resp.StatusCode)
	}
}

// TestTranscodeEndToEnd 用真 RMVB 走一遍:现转、边转边播、产物可复用。本机没有 ffmpeg 时跳过。
func TestTranscodeEndToEnd(t *testing.T) {
	ffmpeg := ffmpegPath(t)
	clip := makeRMVB(t, ffmpeg, 40)

	// 慢编码 + 每秒一个关键帧:短时间内就能观察到"分片在长、state 还是 running"
	extra := fmt.Sprintf(`,"transcode":{"ffmpeg":%q,"hls_time":2,"max_jobs":1,"args":[`+
		`"-c:v","libx264","-preset","veryslow","-crf","23","-pix_fmt","yuv420p",`+
		`"-g","25","-keyint_min","25","-sc_threshold","0",`+
		`"-c:a","aac","-b:a","128k","-ac","2"]}`, filepath.ToSlash(ffmpeg))
	ts, _ := tcServer(t, extra, map[string]string{"Data/home/video/短片.rmvb": clip}, nil)

	c := &http.Client{}
	api := tcAPI("短片.rmvb")

	// 第一次请求就该返回 running(任务在后台跑),不能阻塞到转完
	resp, first := tcGet(t, ts, c, api)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("转码接口 = %d %s", resp.StatusCode, first.Error)
	}
	if first.State != "running" && first.State != "ready" {
		t.Fatalf("首次请求状态 = %q (%s), 期望 running", first.State, first.Error)
	}
	if first.URL == "" {
		t.Fatal("首次请求没有给出播放列表地址")
	}

	var last tcPayload
	playURL := first.URL
	covered, sawRunning, sawPercent := false, false, false
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		resp, d := tcGet(t, ts, c, api)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("轮询 = %d", resp.StatusCode)
		}
		last, playURL = d, d.URL
		if d.State == "error" || d.State == "busy" {
			t.Fatalf("转码失败: state=%q error=%q", d.State, d.Error)
		}
		if d.State == "running" {
			sawRunning = true
			if d.Percent != nil {
				sawPercent = true
			}
			// 还在转的时候就要能取到没有 ENDLIST 的播放列表,以及里面的分片
			if d.Segments > 0 {
				if presp, body := getMedia(t, ts, c, d.URL); presp.StatusCode == http.StatusOK &&
					strings.Contains(body, "#EXTINF") && !strings.Contains(body, "#EXT-X-ENDLIST") {
					if seg := firstSegment(body); seg != "" {
						if sresp, sbody := getMedia(t, ts, c, path.Dir(d.URL)+"/"+seg); sresp.StatusCode == http.StatusOK && sbody != "" {
							covered = true
						}
					}
				}
			}
		}
		if d.State == "ready" {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}
	if last.State != "ready" {
		t.Fatalf("等转码完成超时,最后状态 = %q (%s)", last.State, last.Error)
	}
	if last.Segments == 0 {
		t.Error("转完了却一个分片都没有")
	}
	if !covered {
		t.Error("没能在转码过程中取到播放列表与分片(边转边播的前提)")
	}
	if sawRunning && !sawPercent {
		t.Error("转码过程中没有报出百分比")
	}

	// 成品:播放列表收尾,分片能整段取回,类型与缓存头都要对
	resp, body := getMedia(t, ts, c, playURL)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "#EXT-X-ENDLIST") {
		t.Fatalf("取成品播放列表 = %d %.200s", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "application/vnd.apple.mpegurl" {
		t.Errorf("播放列表 Content-Type = %q", ct)
	}
	// 播放列表在转码期间一直在长,不能给浏览器缓存旧的那一份
	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("播放列表 Cache-Control = %q, 期望 no-store", got)
	}
	seg := firstSegment(body)
	sresp, sbody := getMedia(t, ts, c, path.Dir(playURL)+"/"+seg)
	if sresp.StatusCode != http.StatusOK || len(sbody) == 0 {
		t.Fatalf("取分片 = %d, %d 字节", sresp.StatusCode, len(sbody))
	}
	if ct := sresp.Header.Get("Content-Type"); ct != "video/mp2t" {
		t.Errorf("分片 Content-Type = %q", ct)
	}

	// 再问一次:直接复用磁盘上的产物,不该重转
	resp, again := tcGet(t, ts, c, api)
	if resp.StatusCode != http.StatusOK || again.State != "ready" || again.URL != playURL {
		t.Errorf("复看 = %d %q %q, 期望 200 ready %q", resp.StatusCode, again.State, again.URL, playURL)
	}
	if len(again.Log) != 0 {
		t.Errorf("复看还带着转码日志: %v", again.Log)
	}
}

// TestRenameWhileTranscoding 确认正在转码的文件也改得了名:写操作先叫停 ffmpeg 再动手。
// Windows 上 ffmpeg 攥着源文件,不叫停就改不了名(从前页面表现就是"点重命名没反应"),
// 何况路径一变,按路径算出来的产物缓存也作废了。
func TestRenameWhileTranscoding(t *testing.T) {
	ffmpeg := ffmpegPath(t)
	clip := makeRMVB(t, ffmpeg, 40)
	extra := fmt.Sprintf(`,"transcode":{"ffmpeg":%q,"hls_time":2,"max_jobs":1,"args":[`+
		`"-c:v","libx264","-preset","slow","-crf","23","-pix_fmt","yuv420p",`+
		`"-c:a","aac","-b:a","128k","-ac","2"]}`, filepath.ToSlash(ffmpeg))
	ts, root := tcServer(t, extra, map[string]string{"Data/home/video/短片.rmvb": clip}, nil)
	c := noRedirect()

	resp, first := tcGet(t, ts, &http.Client{}, tcAPI("短片.rmvb"))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("起转码 = %d %s", resp.StatusCode, first.Error)
	}
	if first.State == "busy" || first.State == "error" {
		t.Fatalf("起转码 = %q (%s)", first.State, first.Error)
	}
	running := first.State == "running"

	renameResp, _ := post(t, ts, c, "/video/rename", url.Values{"rel": {"短片.rmvb"}, "name": {"改名了.rmvb"}})
	if msg := flash(t, renameResp, "err"); msg != "" {
		t.Fatalf("转码中重命名 = %q, 期望成功", msg)
	}
	if _, body := get(t, ts, c, "/video"); !strings.Contains(body, "改名了.rmvb") {
		t.Errorf("列表里没有改名后的文件: %.200s", body)
	}
	if !running {
		t.Logf("这次转码已经收尾(%s),跳过半成品清理的检查", first.State)
		return
	}
	// 被叫停的任务不留半成品:进程退出后 finish 的失败分支会把产物目录清掉
	for i := 0; i < 60; i++ {
		if _, err := os.Stat(filepath.Join(root, "tc", first.Key)); os.IsNotExist(err) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Error("被叫停的转码留下了半成品产物")
}

// firstSegment 从播放列表里挑出第一个分片名。
func firstSegment(playlist string) string {
	for _, line := range strings.Split(playlist, "\n") {
		if line = strings.TrimSpace(line); strings.HasSuffix(line, ".ts") {
			return line
		}
	}
	return ""
}

// ffmpegPath 找一个可用的 ffmpeg:PATH → 仓库上一级的 bin/(与运行时的查找规则一致)。
func ffmpegPath(t *testing.T) string {
	t.Helper()
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		return p
	}
	// go test 的工作目录是包目录 internal/server:往上三级是仓库根,再上一级才是 bin/
	for _, name := range []string{"ffmpeg.exe", "ffmpeg"} {
		if p, err := filepath.Abs(filepath.Join("..", "..", "..", "bin", name)); err == nil {
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				return p
			}
		}
	}
	t.Skip("本机没有 ffmpeg,跳过端到端转码测试")
	return ""
}

// makeRMVB 用 ffmpeg 造一段真 RMVB(RealVideo + RealAudio)并返回它的字节:
// 这正是浏览器播不了、必须靠服务端转码的那类文件。
func makeRMVB(t *testing.T, ffmpeg string, seconds int) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "probe.rmvb")
	cmd := exec.Command(ffmpeg, "-hide_banner", "-v", "error", "-y",
		"-f", "lavfi", "-i", fmt.Sprintf("testsrc=size=640x480:rate=25:duration=%d", seconds),
		"-f", "lavfi", "-i", fmt.Sprintf("sine=frequency=440:duration=%d", seconds),
		"-c:v", "rv20", "-pix_fmt", "yuv420p",
		"-c:a", "real_144", "-ar", "8000", "-ac", "1",
		"-f", "rm", out)
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("这台机器的 ffmpeg 造不出 RV20 测试文件: %v (%.200s)", err, data)
	}
	body, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("读测试文件失败: %v", err)
	}
	return string(body)
}
