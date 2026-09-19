// 视频图墙上的预览帧:模块页把视频摆成平铺格子,每格贴一张从片子里抽出来的帧图。
// 抽帧复用转码那份 ffmpeg 与缓存根 —— 产物落在 <cache>/posters/<key>.jpg,key 与转码产物
// 同一个算法(站点 + 模块 + 路径 + 大小 + 修改时间),文件一改名 / 一改动缓存自然作废。
// 抽不出来(没装 ffmpeg、转码关掉、解码不了)一律 404,前端把那一格降级成占位图。
package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/deminzhang/light-web/internal/config"
)

const (
	posterDir     = "posters" // 缓存根下的子目录,与转码产物目录平级
	posterWidth   = 480       // 一格的宽度,再大也用不上
	posterQuality = "4"       // image2 出 JPEG 的质量(2 最好,31 最差)
	posterTimeout = 30 * time.Second
)

// posterSeeks 是抽帧的取点(秒):3 秒处比首帧有代表性(片头多半是黑场或台标),
// 短片抽不出来时再退回首帧。
var posterSeeks = []string{"3", "0"}

// errPoster 表示这一格拿不到预览帧。
var errPoster = errors.New("没能抽出预览帧")

// ffmpegErr 说明这次失败的责任在 ffmpeg:它跑过了,却解不开这个片子。thumb 只对这类失败写日志,
// 每条都指着一个具体的文件;没有 ffmpeg(整台机器的事)、切片、落盘、并发等不到结果这些都不写 ——
// 图墙上那一格照旧退回占位图(见 README)。
type ffmpegErr struct{ err error }

func (e ffmpegErr) Error() string { return e.err.Error() }

func (e ffmpegErr) Unwrap() error { return e.err }

// posterPath 是某个文件预览帧的缓存位置。
func (t *transcoder) posterPath(privacy bool, key string) string {
	return filepath.Join(t.cacheDir(privacy), posterDir, key+".jpg")
}

// poster 返回现成的预览帧路径,没有就现抽一张。同一个文件的并发请求(几格图墙一起进视口)
// 只跑一次 ffmpeg,后来的等它出结果;领先的那个失败时,等的人按磁盘上有没有文件来判断。
func (t *transcoder) poster(privacy bool, key, src string) (string, error) {
	path := t.posterPath(privacy, key)
	if usable(path) {
		return path, nil
	}

	wait, lead := t.pJobs.claim(key)
	if lead {
		defer t.pJobs.release(key, wait)
		t.pSem <- struct{}{}
		err := t.extract(privacy, key, src)
		<-t.pSem
		if err != nil {
			return "", err
		}
	} else {
		<-wait
	}

	if !usable(path) {
		return "", errPoster
	}
	return path, nil
}

// extract 抽一帧存进缓存:先写 .part 再改名,免得写了一半的图被浏览器取走。
func (t *transcoder) extract(privacy bool, key, src string) error {
	ffmpeg := resolveFFmpeg(t.cfg.Transcode.FFmpeg, filepath.Dir(t.cfg.SourcePath))
	if ffmpeg == "" {
		// 没有 ffmpeg 是整台机器的事,不是这个片子的错:页面照旧降级成占位图,
		// 转码接口与播放器那边已经明说了(见 README),这里不逐格刷日志。
		return fmt.Errorf("未找到 ffmpeg(%s)", t.cfg.Transcode.FFmpeg)
	}
	path := t.posterPath(privacy, key)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// kux 容器里是一串各自带 FLV 头的分片,ffmpeg 认不出容器:切出第一片来抽帧,
	// 取点都在片头几秒内,用不着后面的分片
	if isKux(src) {
		_, parts, err := t.kuxSplit(privacy, key, src)
		if err != nil {
			return err
		}
		src = parts[0]
	}
	tmp := path + ".part"
	var last error
	for _, at := range posterSeeks {
		_ = os.Remove(tmp)
		if last = t.frame(ffmpeg, src, tmp, at); last == nil {
			_ = os.Remove(path) // Windows 上 rename 不覆盖已存在的文件
			return os.Rename(tmp, path)
		}
	}
	_ = os.Remove(tmp)
	return last
}

// frame 用 ffmpeg 抽第 at 秒的一帧到 out。抽帧是同步的活,超时就掐掉,别把请求挂死。
func (t *transcoder) frame(ffmpeg, src, out, at string) error {
	ctx, cancel := context.WithTimeout(context.Background(), posterTimeout)
	defer cancel()
	// -ss 放在 -i 前面:跳到那一刻再解,比从头解快得多
	cmd := exec.CommandContext(ctx, ffmpeg,
		"-hide_banner", "-nostdin", "-y",
		"-ss", at, "-i", src,
		"-frames:v", "1", "-an", "-sn", "-dn",
		"-vf", "scale="+strconv.Itoa(posterWidth)+":-2",
		"-q:v", posterQuality,
		"-f", "image2", out)
	hideWindow(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return ffmpegErr{fmt.Errorf("ffmpeg 抽帧失败: %w(%.200s)", err, strings.TrimSpace(stderr.String()))}
	}
	if !usable(out) {
		// 退出码是 0 却没落下可用的帧:账还是算在 ffmpeg 头上
		return ffmpegErr{errPoster}
	}
	return nil
}

// usable 判断缓存里的预览帧能不能直接用:存在、不是目录、也不是 0 字节的半成品。
func usable(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir() && st.Size() > 0
}

// thumb 提供视频图墙上每一格的预览帧。抽不出来一律 404:前端把那一格降级成占位图,
// 这台机器没有 ffmpeg 时页面照常能用。
func (s *site) thumb(m config.Module) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tc := s.srv.tc
		if !tc.cfg.Transcode.Enabled {
			http.NotFound(w, r)
			return
		}
		rel := r.PathValue("rel")
		full, ok := s.pathIn(m, rel)
		if !ok {
			http.Error(w, "400 路径不合法", http.StatusBadRequest)
			return
		}
		info, err := os.Stat(full)
		if err != nil || info.IsDir() || !m.HasExt(filepath.Ext(full)) {
			http.NotFound(w, r)
			return
		}
		path, err := tc.poster(s.privacy, tc.key(s.privacy, m.Slug(), rel, info), full)
		if err != nil {
			var ff ffmpegErr
			if errors.As(err, &ff) { // 只有 ffmpeg 自己的失败才记日志(见 ffmpegErr)
				log.Printf("抽预览帧失败 %s: %v", full, err)
			}
			http.NotFound(w, r)
			return
		}
		f, err := os.Open(path)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "private, max-age=86400")
		http.ServeContent(w, r, "poster.jpg", st.ModTime(), f)
	}
}
