package server

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/deminzhang/light-web/internal/config"
	"github.com/deminzhang/light-web/internal/library"
	"github.com/deminzhang/light-web/internal/reader"
)

// site 是挂在某个 URL 前缀下的一份资源:主站 base="" 或隐私镜像站 base="/privacy"。
// 两边跑同一套页面逻辑,只是资源根目录与鉴权不同。
type site struct {
	srv     *Server
	root    string
	base    string
	privacy bool
}

func newSite(srv *Server, root string, privacy bool) *site {
	base := ""
	if privacy {
		base = "/privacy"
	}
	return &site{srv: srv, root: root, base: base, privacy: privacy}
}

func (s *site) siteName() string {
	if s.privacy {
		return "隐私专区"
	}
	return "媒体中心"
}

// routes 注册该站点的全部路由;隐私站额外注册登录/退出。
// 模块路径按配置逐个注册成字面量,避免与 /static/ 这类前缀相互遮挡。
func (s *site) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /{$}", s.portal)
	// 按需转码:能力说明 / 任务状态接口,以及产物(播放列表与分片)的静态服务
	mux.HandleFunc("GET /api/transcode", s.transcodeAPI)
	mux.HandleFunc("GET /tc/{key}/{file}", s.transcodeFile)
	for _, m := range s.srv.cfg.Modules {
		mux.HandleFunc("GET /"+m.Slug(), s.modulePage(m))
		mux.HandleFunc("GET /media/"+m.Slug()+"/{rel...}", s.media(m))
		// 写操作:只在配置没关掉时真的干活,否则一律 403(见 write.go)。
		mux.HandleFunc("POST /"+m.Slug()+"/upload", s.upload(m))
		mux.HandleFunc("POST /"+m.Slug()+"/rename", s.rename(m))
		mux.HandleFunc("POST /"+m.Slug()+"/move", s.move(m))
		if hasReader(m.Kind) {
			mux.HandleFunc("GET /"+m.Slug()+"/read", s.read(m))
		}
	}
	if s.privacy {
		mux.HandleFunc("GET /login", s.loginForm)
		mux.HandleFunc("POST /login", s.loginSubmit)
		mux.HandleFunc("GET /logout", s.logout)
	}
}

// page 生成页面的公共数据(标题、导航、当前模块高亮)。
func (s *site) page(name, active string) *pageData {
	d := &pageData{
		Base:    s.base,
		Page:    name,
		Title:   s.siteName(),
		Privacy: s.privacy,
	}
	for _, m := range s.srv.cfg.Modules {
		d.Nav = append(d.Nav, moduleVM{
			Label:  m.Label,
			Href:   s.base + "/" + m.Slug(),
			Active: m.Slug() == active,
		})
	}
	return d
}

// portal 主页:六个模块的卡片 + 每个模块的文件数与总体积。
func (s *site) portal(w http.ResponseWriter, r *http.Request) {
	d := s.page("portal", "")
	d.Heading = s.siteName()
	var files int
	labels := make([]string, 0, len(s.srv.cfg.Modules))
	for _, m := range s.srv.cfg.Modules {
		entries := s.scan(m)
		files += len(entries)
		labels = append(labels, m.Label)
		d.Cards = append(d.Cards, moduleVM{
			Label: m.Label,
			Href:  s.base + "/" + m.Slug(),
			Count: s.summary(entries),
			Note:  m.Desc,
		})
	}
	if s.privacy {
		d.Sub = fmt.Sprintf("独立资源目录 %s，共 %d 个文件", s.root, files)
	} else {
		d.Sub = fmt.Sprintf("局域网媒体库:%s，共 %d 个文件", strings.Join(labels, " / "), files)
	}
	s.render(w, "portal.html", d)
}

// modulePage 模块页:列出该模块下的文件,按模块类型选列表 / 图墙 / 播放器。
func (s *site) modulePage(m config.Module) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		entries := s.scan(m)
		d := s.page(m.Kind, m.Slug()) // 页面类名用 kind,链接用 slug
		d.Heading = m.Label
		d.Title = m.Label + " - " + s.siteName()
		d.Kind = m.Slug()
		d.KindLabel = m.Label
		d.Count = s.summary(entries)
		d.Folders = library.Folders(entries)
		d.Audio = m.Kind == "audio"
		d.CurDir = r.URL.Query().Get("dir")
		d.Write = !s.srv.cfg.DisableWrite
		if d.Write {
			d.Dirs = library.Subdirs(filepath.Join(s.root, m.Dir))
		}
		if msg := r.URL.Query().Get("ok"); msg != "" {
			d.Flash = msg
		} else if msg := r.URL.Query().Get("err"); msg != "" {
			d.Flash, d.FlashErr = msg, true
		}
		switch m.Kind {
		case "image":
			d.View = "grid"
		case "video", "audio":
			d.View = "player"
		default:
			d.View = "list"
		}
		cur := r.URL.Query().Get("f")
		for _, e := range entries {
			f := s.fileVM(m, e)
			if cur != "" && f.Rel == cur {
				d.PlayerSrc = f.URL
				d.PlayerTitle = f.Name
			}
			d.Files = append(d.Files, f)
		}
		if len(entries) == 0 {
			d.Notice = fmt.Sprintf("这里还没有资源，把文件放进 %s 就能看到。", filepath.Join(s.root, m.Dir))
		}
		s.render(w, "files.html", d)
	}
}

// read 阅读页:小说 / 图书转成章节后按章渲染,csv 直接出表格。
func (s *site) read(m config.Module) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rel := r.URL.Query().Get("f")
		full, ok := library.Resolve(filepath.Join(s.root, m.Dir), rel)
		if !ok {
			http.Error(w, "400 路径不合法", http.StatusBadRequest)
			return
		}
		info, err := os.Stat(full)
		if err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}
		d := s.page("reader", m.Slug())
		d.Heading = filepath.Base(rel)
		d.Title = d.Heading + " - " + s.siteName()
		d.Kind = m.Slug()
		d.KindLabel = m.Label
		d.File = rel
		d.FileURL = s.mediaURL(m.Slug(), rel)
		d.BackHref = s.base + "/" + m.Slug()
		d.Count = humanSize(info.Size())

		if !readable(m.Kind, rel) {
			d.Notice = "该格式暂不支持在线阅读，请下载后用本地软件打开。"
			s.render(w, "reader.html", d)
			return
		}
		cur := r.URL.Query().Get("c")
		switch strings.ToLower(filepath.Ext(rel)) {
		case ".txt", ".md":
			raw, err := os.ReadFile(full)
			if err != nil {
				d.Notice = "读取失败:" + err.Error()
				break
			}
			d.fillChapters(reader.SplitChapters(reader.Decode(raw)), cur)
		case ".docx":
			text, err := reader.DocxText(full)
			if err != nil {
				d.Notice = err.Error()
				break
			}
			d.fillChapters(reader.SplitChapters(text), cur)
		case ".doc":
			text, err := reader.DocText(full)
			if err != nil {
				if errors.Is(err, reader.ErrNoWord) {
					d.Notice = "这台机器上没有可用的 Word，.doc 没法在页面里转成文字；可下载原文件后用本地软件打开。"
				} else {
					d.Notice = "读取 .doc 失败:" + err.Error()
				}
				break
			}
			d.fillChapters(reader.SplitChapters(text), cur)
		case ".pdf":
			// pdf 交给浏览器自带的阅读器,内嵌在本页里
			d.Embed = d.FileURL
		case ".epub":
			chapters, err := reader.EpubChapters(full)
			if err != nil {
				d.Notice = err.Error()
				break
			}
			d.fillChapters(chapters, cur)
		case ".csv":
			rows, err := reader.CSV(full)
			if err != nil {
				d.Notice = err.Error()
				break
			}
			d.Sheets = []sheetVM{{Title: d.Heading, Rows: rows}}
			d.Count = fmt.Sprintf("%d 行", len(rows))
		default:
			d.Notice = "该格式暂不支持在线阅读，请下载后用本地软件打开。"
		}
		s.render(w, "reader.html", d)
	}
}

// fillChapters 把章节列表与当前章填进阅读页数据,c 是当前章序号。
func (d *pageData) fillChapters(chapters []reader.Chapter, c string) {
	if len(chapters) == 0 {
		d.Notice = "没有可读内容"
		return
	}
	i, err := strconv.Atoi(c)
	if err != nil || i < 0 || i >= len(chapters) {
		i = 0
	}
	d.Count = fmt.Sprintf("共 %d 章", len(chapters))
	d.ChapterTitle = chapters[i].Title
	d.Paragraphs = paragraphs(chapters[i].Text)
	d.Chapters = make([]tocVM, 0, len(chapters))
	for n, ch := range chapters {
		d.Chapters = append(d.Chapters, tocVM{
			Title:  ch.Title,
			Href:   d.chapterHref(n),
			Active: n == i,
		})
	}
	if i > 0 {
		d.Prev = d.chapterHref(i - 1)
	}
	if i < len(chapters)-1 {
		d.Next = d.chapterHref(i + 1)
	}
}

func (d *pageData) chapterHref(n int) string {
	return fmt.Sprintf("%s/%s/read?f=%s&c=%d", d.Base, d.Kind, url.QueryEscape(d.File), n)
}

// scan 扫描某个模块目录(TTL 缓存)。
func (s *site) scan(m config.Module) []library.Entry {
	return library.Scan(filepath.Join(s.root, m.Dir), m, s.srv.cfg.ScanTTL)
}

func (s *site) summary(entries []library.Entry) string {
	if len(entries) == 0 {
		return "暂无资源"
	}
	return fmt.Sprintf("%d 个文件 · %s", len(entries), humanSize(totalSize(entries)))
}

// mediaURL 把相对路径编成媒体直链:逐段转义,保留目录分隔符。
func (s *site) mediaURL(kind, rel string) string {
	segs := strings.Split(rel, "/")
	for i, seg := range segs {
		segs[i] = url.PathEscape(seg)
	}
	return s.base + "/media/" + kind + "/" + strings.Join(segs, "/")
}

// fileVM 决定一个文件在列表里的链接方式:播放、阅读还是下载。
func (s *site) fileVM(m config.Module, e library.Entry) fileVM {
	v := fileVM{
		Name: e.Name,
		Rel:  e.Rel,
		Dir:  e.Dir,
		Size: humanSize(e.Size),
		Mod:  e.Mod.Format("2006-01-02"),
		URL:  s.mediaURL(m.Slug(), e.Rel),
	}
	if !s.srv.cfg.DisableWrite { // 每一行/每张图上的重命名与移动表单
		v.Rename = s.base + "/" + m.Slug() + "/rename"
		v.Move = s.base + "/" + m.Slug() + "/move"
	}
	v.Href, v.NewTab = v.URL, true // 默认直接打开原文件
	switch {
	case m.Kind == "video" || m.Kind == "audio":
		v.Play = true
		v.NewTab = false
		v.Href = s.base + "/" + m.Slug() + "?f=" + url.QueryEscape(e.Rel)
	case m.Kind == "app":
		v.Download = true
	case hasReader(m.Kind) && readable(m.Kind, e.Name):
		v.NewTab = false
		v.Href = s.base + "/" + m.Slug() + "/read?f=" + url.QueryEscape(e.Rel)
		v.Alt = v.URL
	}
	return v
}

func (s *site) render(w http.ResponseWriter, name string, d *pageData) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := s.srv.tpl.ExecuteTemplate(w, name, d); err != nil {
		log.Printf("渲染 %s 失败: %v", name, err)
	}
}
