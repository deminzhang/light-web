// 按需转码:浏览器原生播不了的视频(rmvb / mkv / avi / flv …)交给本机 ffmpeg 现转 HLS,
// 转出第一个分片就能开播,后面边转边放。产物落在磁盘缓存里:转完的能直接复看,
// 上次留下的半成品在启动时清掉。对外状态与前端状态机一一对应:
// idle | running | ready | error | busy | disabled。
package server

import (
	"bufio"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/deminzhang/light-web/internal/config"
)

// 转码任务的对外状态。
const (
	tcDisabled = "disabled" // 配置里关掉了转码
	tcIdle     = "idle"     // 还没有产物,也没在转
	tcRunning  = "running"  // ffmpeg 正在转
	tcReady    = "ready"    // 播放列表已收尾,可以直接复看
	tcError    = "error"    // 转码失败,同一个进程内不再自动重试
	tcBusy     = "busy"     // 同时转码的任务数已达上限
)

// tcEndList 出现就说明播放列表不会再长了(ffmpeg 已收尾)。
const tcEndList = "#EXT-X-ENDLIST"

// browserVideoExts 是浏览器能原生播放的视频扩展名,其余视频格式都要转码才能看。
var browserVideoExts = map[string]bool{
	".mp4": true, ".webm": true, ".ogv": true, ".ogg": true, ".m4v": true, ".mov": true,
}

var (
	// tcDurationRe 从 ffmpeg 的输入横幅里读总时长,用来算百分比。
	tcDurationRe = regexp.MustCompile(`Duration:\s*(\d+):(\d\d):(\d\d(?:\.\d+)?)`)
	// tcOutTimeRe 从 -progress 的输出里读已转码的微秒数。
	tcOutTimeRe = regexp.MustCompile(`^out_time_us=(\d+)$`)
	// tcBadLineRe 挑出值得给用户看的错误行。
	tcBadLineRe = regexp.MustCompile(`(?i)error|invalid|failed|no such`)
	// tcKeyRe 限定产物目录名:16 位十六进制,挡掉路径穿越。
	tcKeyRe = regexp.MustCompile(`^[0-9a-f]{16}$`)
	// tcFileRe 限定产物文件名:只有播放列表与分片,别的一律不认。
	tcFileRe = regexp.MustCompile(`^(index\.m3u8|seg[0-9]{5}\.ts)$`)
)

// tcCapability 是 /api/transcode 不带参数时的能力说明:哪些扩展名要转、机器上有没有 ffmpeg。
type tcCapability struct {
	Enabled bool     `json:"enabled"`
	Exts    []string `json:"exts"`
	FFmpeg  bool     `json:"ffmpeg"`
	MaxJobs int      `json:"max_jobs"`
}

// tcStatus 是一次转码查询(必要时顺带起任务)的结果。
type tcStatus struct {
	Key      string   `json:"key"`
	State    string   `json:"state"`
	Segments int      `json:"segments"`
	URL      string   `json:"url"`
	Percent  *float64 `json:"percent"`
	Error    string   `json:"error"`
	Log      []string `json:"log,omitempty"`
}

// transcoder 管着一份进程内的转码任务表;产物按站点分目录落在磁盘上。
type transcoder struct {
	cfg    *config.Config
	exts   []string // 需要转码的扩展名(不带点,升序),给前端判断用
	extSet map[string]bool

	mu   sync.Mutex
	jobs map[string]*tcJob

	// 预览帧(见 poster.go)与 kux 分片(见 kux.go)各有一把小闸门:
	// 同一个文件的并发请求只抽一次帧 / 只切一次分片,后来的等它出结果。抽帧另有并发上限
	pJobs keylock
	kJobs keylock
	pSem  chan struct{}
}

// keylock 是"同一个 key 上的活只跑一次"的小闸门:领头的做,其余的等在通道上。
type keylock struct {
	mu   sync.Mutex
	jobs map[string]chan struct{}
}

// claim 领活:lead 为真时调用者负责做,做完调 release;否则拿到一个等它收尾的通道。
func (k *keylock) claim(key string) (chan struct{}, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if wait, ok := k.jobs[key]; ok {
		return wait, false
	}
	wait := make(chan struct{})
	k.jobs[key] = wait
	return wait, true
}

func (k *keylock) release(key string, wait chan struct{}) {
	k.mu.Lock()
	delete(k.jobs, key)
	k.mu.Unlock()
	close(wait)
}

// tcJob 是一次转码任务:进程与进度只在内存里活着,产物在磁盘上。
type tcJob struct {
	key     string
	privacy bool
	src     string // 源文件绝对路径:改名 / 移动 / 删除前要按它找任务叫停
	cmd     *exec.Cmd
	state   string
	errMsg  string

	duration float64  // 输入总时长(秒)
	done     float64  // 已转码的秒数
	logs     []string // stderr 末尾几行,便于排查
	bad      []string // stderr 里像错误的行,失败时拿它当原因
}

func newTranscoder(cfg *config.Config) *transcoder {
	t := &transcoder{
		cfg:    cfg,
		extSet: map[string]bool{},
		jobs:   map[string]*tcJob{},
		pJobs:  keylock{jobs: map[string]chan struct{}{}},
		kJobs:  keylock{jobs: map[string]chan struct{}{}},
		// 抽帧是一次几秒的小活,但别让几十格图墙同时把 CPU 占满
		pSem: make(chan struct{}, max(1, cfg.Transcode.MaxJobs)),
	}
	for _, e := range transcodeExts(cfg) {
		t.exts = append(t.exts, e)
		t.extSet["."+e] = true
	}
	return t
}

// transcodeExts 列出视频模块里浏览器播不了的扩展名(不带点,升序)。
func transcodeExts(cfg *config.Config) []string {
	m, ok := cfg.Module("video")
	if !ok {
		return nil
	}
	out := make([]string, 0, len(m.Exts))
	for _, e := range m.Exts {
		if !browserVideoExts["."+e] {
			out = append(out, e)
		}
	}
	sort.Strings(out)
	return out
}

// cacheDir 是某个站点的产物缓存根:隐私站用独立目录,两边互不干扰。
func (t *transcoder) cacheDir(privacy bool) string {
	if privacy {
		return t.cfg.TranscodeCache + "-privacy"
	}
	return t.cfg.TranscodeCache
}

func (t *transcoder) jobDir(privacy bool, key string) string {
	return filepath.Join(t.cacheDir(privacy), key)
}

func (t *transcoder) playlist(privacy bool, key string) string {
	return filepath.Join(t.jobDir(privacy, key), "index.m3u8")
}

// key 由站点、模块、相对路径、文件大小与修改时间算出:文件一改,缓存自然作废。
func (t *transcoder) key(privacy bool, kind, rel string, info os.FileInfo) string {
	site := "home"
	if privacy {
		site = "privacy"
	}
	seed := fmt.Sprintf("%s|%s|%s|%d|%d", site, kind, rel, info.Size(), info.ModTime().UnixNano())
	sum := sha1.Sum([]byte(seed))
	return hex.EncodeToString(sum[:])[:16]
}

// product 读磁盘上的产物:播放列表还没落盘就是没开始转,没有 #EXT-X-ENDLIST 就是还在转。
// 只认播放列表:ffmpeg 先写分片、后写列表,只看分片数会把"列表还没写出来"当成"已经能播了"。
func (t *transcoder) product(privacy bool, key string) (string, int) {
	raw, err := os.ReadFile(t.playlist(privacy, key))
	if err != nil {
		return tcIdle, 0
	}
	segments := 0
	if entries, err := os.ReadDir(t.jobDir(privacy, key)); err == nil {
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".ts") {
				segments++
			}
		}
	}
	if strings.Contains(string(raw), tcEndList) {
		return tcReady, segments
	}
	return tcRunning, segments
}

// sweep 启动时清掉上次运行留下的半成品(没有 ENDLIST 的产物目录)。
func (t *transcoder) sweep() {
	for _, privacy := range []bool{false, true} {
		entries, err := os.ReadDir(t.cacheDir(privacy))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			key := e.Name()
			if !tcKeyRe.MatchString(key) {
				continue
			}
			if state, _ := t.product(privacy, key); state != tcReady {
				_ = os.RemoveAll(t.jobDir(privacy, key))
			}
		}
	}
}

// shutdown 收掉还在跑的 ffmpeg;留下的半成品交给下次启动的 sweep。
func (t *transcoder) shutdown() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, job := range t.jobs {
		if job.state == tcRunning && job.cmd.Process != nil {
			_ = job.cmd.Process.Kill()
		}
	}
}

// stopSource 叫停正在转某个源文件的任务,返回是否真的叫停过。
// 写操作(重命名 / 移动 / 删除)要动那个文件:Windows 上被 ffmpeg 打开的文件既改不了名也删不掉,
// 而且路径一变,按"路径 + 大小 + 修改时间"算出来的产物缓存也就作废了,不如直接收掉。
// 只杀进程,残留的半成品产物交给 finish 的失败分支清掉。
func (t *transcoder) stopSource(src string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	stopped := false
	for _, job := range t.jobs {
		if job.state != tcRunning || job.cmd.Process == nil || !samePath(job.src, src) {
			continue
		}
		log.Printf("写操作前叫停转码 %s", src)
		if err := job.cmd.Process.Kill(); err == nil {
			stopped = true
		}
	}
	return stopped
}

// running 数一下此刻还在转的任务数。
func (t *transcoder) running() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := 0
	for _, job := range t.jobs {
		if job.state == tcRunning {
			n++
		}
	}
	return n
}

// start 起一个 ffmpeg 任务;返回对外状态,msg 非空时是给用户看的失败说明。
func (t *transcoder) start(privacy bool, key, src string) (string, string) {
	if t.running() >= t.cfg.Transcode.MaxJobs {
		return tcBusy, fmt.Sprintf("同时转码数已达上限 %d,请稍后重试", t.cfg.Transcode.MaxJobs)
	}
	ffmpeg := resolveFFmpeg(t.cfg.Transcode.FFmpeg, filepath.Dir(t.cfg.SourcePath))
	if ffmpeg == "" {
		return tcError, fmt.Sprintf("未找到 ffmpeg(%s):放进 PATH 或上一级的 bin/,也可在 config.json 的 transcode.ffmpeg 里填完整路径", t.cfg.Transcode.FFmpeg)
	}
	dir := t.jobDir(privacy, key)
	_ = os.RemoveAll(dir) // 半成品一律重来,免得播放列表接不上
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return tcError, "无法创建转码缓存目录:" + err.Error()
	}

	// kux 容器里的分片各自带 FLV 头,得先切出来再用 concat 列表接成一整段,ffmpeg 才读得下去。
	// concat 输入报不出总时长(横幅里是 N/A),进度就按分片算好的时长来。
	total := 0.0
	input := []string{"-i", src}
	if isKux(src) {
		list, dur, err := t.kuxList(privacy, key, src)
		if err != nil {
			return tcError, "切分 kux 分片失败:" + err.Error()
		}
		input, total = []string{"-f", "concat", "-safe", "0", "-i", list}, dur
	}
	args := append([]string{"-hide_banner", "-nostdin", "-y"}, input...)
	args = append(args, t.cfg.Transcode.Args...)
	args = append(args, "-f", "hls",
		"-hls_time", strconv.Itoa(t.cfg.Transcode.HLSTime),
		"-hls_playlist_type", "event",
		"-hls_flags", "independent_segments",
		"-progress", "pipe:1", "-nostats",
		"-hls_segment_filename", filepath.Join(dir, "seg%05d.ts"),
		filepath.Join(dir, "index.m3u8"))
	cmd := exec.Command(ffmpeg, args...)
	hideWindow(cmd)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = os.RemoveAll(dir)
		return tcError, "无法读取 ffmpeg 输出"
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = os.RemoveAll(dir)
		return tcError, "无法读取 ffmpeg 输出"
	}
	job := &tcJob{key: key, privacy: privacy, src: src, cmd: cmd, state: tcRunning, duration: total}
	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(dir)
		return tcError, "启动 ffmpeg 失败:" + err.Error()
	}
	t.mu.Lock()
	t.jobs[key] = job
	t.mu.Unlock()

	// 两个协程各自读一条管道,读完才 Wait:管道没读完就 Wait 会丢输出。
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); t.readStderr(job, stderr) }()
	go func() { defer wg.Done(); t.readProgress(job, stdout) }()
	go func() { wg.Wait(); t.finish(job, dir) }()
	return tcRunning, ""
}

// readStderr 读 ffmpeg 的日志:抓总时长、留末尾几行,并挑出像错误的行。
func (t *transcoder) readStderr(job *tcJob, r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		t.mu.Lock()
		if m := tcDurationRe.FindStringSubmatch(line); m != nil {
			job.duration = hms(m[1], m[2], m[3])
		}
		job.logs = appendTail(job.logs, line, 8)
		if tcBadLineRe.MatchString(line) {
			job.bad = appendTail(job.bad, line, 5)
		}
		t.mu.Unlock()
	}
}

// readProgress 读 -progress 的输出,更新已转码的秒数。
func (t *transcoder) readProgress(job *tcJob, r io.Reader) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		m := tcOutTimeRe.FindStringSubmatch(strings.TrimSpace(sc.Text()))
		if m == nil {
			continue
		}
		us, err := strconv.ParseFloat(m[1], 64)
		if err != nil {
			continue
		}
		t.mu.Lock()
		job.done = us / 1e6
		t.mu.Unlock()
	}
}

// finish 等 ffmpeg 收工:正常退出且写出了播放列表才算 ready,否则删掉半成品。
func (t *transcoder) finish(job *tcJob, dir string) {
	err := job.cmd.Wait()

	state, msg := tcReady, ""
	switch {
	case err != nil:
		state, msg = tcError, "转码失败:"+t.jobReason(job, err)
	default:
		if _, statErr := os.Stat(t.playlist(job.privacy, job.key)); statErr != nil {
			state, msg = tcError, "转码失败:ffmpeg 没有生成播放列表"
		}
	}
	t.mu.Lock()
	job.state, job.errMsg = state, msg
	t.mu.Unlock()
	if state != tcReady {
		_ = os.RemoveAll(dir) // 没有播放列表的产物留着只会占地方
	}
}

// jobReason 给出失败原因:优先 ffmpeg 自己吐的错误行,否则报退出码。
func (t *transcoder) jobReason(job *tcJob, err error) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if n := len(job.bad); n > 0 {
		return job.bad[n-1]
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return fmt.Sprintf("ffmpeg 退出码 %d", ee.ExitCode())
	}
	return err.Error()
}

// tcSnapshot 是任务状态的一份快照:读的时候加锁,免得和读管道的协程抢字段。
type tcSnapshot struct {
	live    bool
	failed  bool
	errMsg  string
	percent *float64
	log     []string
}

func (t *transcoder) snapshot(key string) tcSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	job := t.jobs[key]
	if job == nil {
		return tcSnapshot{}
	}
	s := tcSnapshot{live: job.state == tcRunning, failed: job.state == tcError, errMsg: job.errMsg}
	if job.duration > 0 {
		p := min(job.done/job.duration*100, 99.9) // 收尾那点尾巴留给 ready
		s.percent = &p
	}
	if n := len(job.logs); n > 0 {
		s.log = append([]string(nil), job.logs[max(n-3, 0):]...)
	}
	return s
}

// status 是接口的主体:产物齐了的直接复用,没转过的起任务,正在转的报进度,
// 失败过的只回报错误不再自动重试(免得反复烧 CPU)。
func (t *transcoder) status(privacy bool, key, src string) *tcStatus {
	st := &tcStatus{Key: key}
	st.State, st.Segments = t.product(privacy, key)
	if st.State == tcReady {
		return st
	}

	snap := t.snapshot(key)
	if snap.failed {
		st.State, st.Error = tcError, snap.errMsg
		return st
	}
	if !snap.live {
		state, msg := t.start(privacy, key, src)
		if msg != "" {
			st.State, st.Error = state, msg
			return st
		}
	}
	st.State = tcRunning
	if _, segments := t.product(privacy, key); segments > st.Segments {
		st.Segments = segments
	}
	snap = t.snapshot(key)
	st.Percent, st.Log = snap.percent, snap.log
	return st
}

// hms 把 ffmpeg 横幅里的时:分:秒换成秒。
func hms(h, m, s string) float64 {
	hh, _ := strconv.ParseFloat(h, 64)
	mm, _ := strconv.ParseFloat(m, 64)
	ss, _ := strconv.ParseFloat(s, 64)
	return hh*3600 + mm*60 + ss
}

// appendTail 追加一行,只留末尾 keep 行。
func appendTail(lines []string, line string, keep int) []string {
	lines = append(lines, line)
	if len(lines) > keep {
		lines = append([]string(nil), lines[len(lines)-keep:]...)
	}
	return lines
}

// resolveFFmpeg 找 ffmpeg:绝对路径直接用,否则先查 PATH,再试配置目录与它上一级的 bin/
// (Windows 上补 .exe)。都找不到返回空串。
func resolveFFmpeg(name, dir string) string {
	if filepath.IsAbs(name) {
		if st, err := os.Stat(name); err == nil && !st.IsDir() {
			return name
		}
		return ""
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	for _, cand := range []string{
		filepath.Join(dir, "bin", name+exeSuffix),
		filepath.Join(dir, "bin", name),
		filepath.Join(filepath.Dir(dir), "bin", name+exeSuffix),
		filepath.Join(filepath.Dir(dir), "bin", name),
	} {
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	return ""
}

// transcodeAPI 处理 /api/transcode:不带参数是能力说明,带 kind + rel 则启动或查询该文件的转码。
// 两条路径都挂在本站前缀下,隐私站的请求因此照旧受外层会话校验保护。
func (s *site) transcodeAPI(w http.ResponseWriter, r *http.Request) {
	tc := s.srv.tc
	kind, rel := r.URL.Query().Get("kind"), r.URL.Query().Get("rel")
	if kind == "" || rel == "" {
		writeJSON(w, tcCapability{
			Enabled: tc.cfg.Transcode.Enabled,
			Exts:    tc.exts,
			FFmpeg:  resolveFFmpeg(tc.cfg.Transcode.FFmpeg, filepath.Dir(tc.cfg.SourcePath)) != "",
			MaxJobs: tc.cfg.Transcode.MaxJobs,
		})
		return
	}
	if !tc.cfg.Transcode.Enabled {
		writeJSON(w, tcStatus{State: tcDisabled, Error: "转码未启用(config.json 里的 transcode.enabled)"})
		return
	}
	m, ok := s.srv.cfg.Module(kind)
	if !ok {
		http.NotFound(w, r)
		return
	}
	full, ok := s.pathIn(m, rel)
	if !ok {
		http.Error(w, "400 路径不合法", http.StatusBadRequest)
		return
	}
	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	if !tc.extSet[strings.ToLower(filepath.Ext(full))] {
		http.Error(w, "400 这个格式浏览器能直接播,不需要转码", http.StatusBadRequest)
		return
	}
	key := tc.key(s.privacy, kind, rel, info)
	st := tc.status(s.privacy, key, full)
	st.URL = s.base + "/tc/" + key + "/index.m3u8"
	writeJSON(w, st)
}

// transcodeFile 提供转码产物(播放列表与分片)。隐私站的产物挂在 /privacy/tc/ 下,
// 由外层会话校验保护,未登录一律 403。
func (s *site) transcodeFile(w http.ResponseWriter, r *http.Request) {
	key, name := r.PathValue("key"), r.PathValue("file")
	if !tcKeyRe.MatchString(key) || !tcFileRe.MatchString(name) {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(filepath.Join(s.srv.tc.cacheDir(s.privacy), key, name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	if strings.HasSuffix(name, ".m3u8") {
		// 播放列表在转码期间一直在长,浏览器不能拿旧的那一份
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		w.Header().Set("Cache-Control", "no-store")
	} else {
		w.Header().Set("Content-Type", "video/mp2t")
		w.Header().Set("Cache-Control", "private, max-age=86400")
	}
	http.ServeContent(w, r, name, info.ModTime(), f)
}

// writeJSON 回一份不缓存的 JSON。
func writeJSON(w http.ResponseWriter, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		http.Error(w, "500 序列化失败", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(body)
}
