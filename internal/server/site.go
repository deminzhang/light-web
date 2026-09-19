package server

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/deminzhang/light-web/internal/config"
	"github.com/deminzhang/light-web/internal/library"
	"github.com/deminzhang/light-web/internal/reader"
)

// site 是挂在某个 URL 前缀下的一份资源:主站 base="" 或隐私镜像站 base="/privacy"。
// 两边跑同一套页面逻辑,只是资源根目录与鉴权不同。
// 一份资源可以由多个资源根组成:第一个是主根,相对路径原样对应磁盘;其余根各带一段前缀
// (如 Res/),它们的文件因此在同一个列表里与主根并列,同名的文件也不会互相盖住。
type site struct {
	srv     *Server
	roots   []config.RootPath
	base    string
	privacy bool
}

func newSite(srv *Server, roots []config.RootPath, privacy bool) *site {
	base := ""
	if privacy {
		base = "/privacy"
	}
	return &site{srv: srv, roots: roots, base: base, privacy: privacy}
}

// moduleRoot 定位模块目录:rel 的第一段若是某个附加根的前缀,就换成那个根并把前缀摘掉。
// 返回模块目录的绝对路径、识别到的前缀(主根为空)与相对模块目录的剩余部分。
// 前缀优先于同名目录:主根下真有一个叫 Res 的目录时,它以 Res/ 开头的路径归附加根。
func (s *site) moduleRoot(m config.Module, rel string) (base, prefix, rest string) {
	rel = strings.ReplaceAll(rel, `\`, "/")
	first, tail, hasTail := strings.Cut(rel, "/")
	for _, r := range s.roots {
		if r.Alias == "" || r.Alias != first {
			continue
		}
		if !hasTail {
			return filepath.Join(r.Dir, m.Dir), r.Alias, ""
		}
		return filepath.Join(r.Dir, m.Dir), r.Alias, tail
	}
	return filepath.Join(s.roots[0].Dir, m.Dir), "", rel
}

// pathIn 把模块内的相对路径(可带附加根前缀)解析成磁盘路径,越界返回 false。
func (s *site) pathIn(m config.Module, rel string) (string, bool) {
	base, _, rest := s.moduleRoot(m, rel)
	return library.Resolve(base, rest)
}

// targetIn 解析写操作的目标文件夹(可带附加根前缀,留空 = 该根的模块目录),
// create 为真时建好缺失的层级。返回带回前缀的相对路径与磁盘路径。
func (s *site) targetIn(m config.Module, rel string, create bool) (string, string, bool) {
	base, prefix, rest := s.moduleRoot(m, rel)
	clean, full, ok := targetDir(base, rest, create)
	if !ok {
		return "", "", false
	}
	if prefix != "" {
		clean = path.Join(prefix, clean) // 前缀本身也是一种目标:附加根的模块目录
	}
	return clean, full, true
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
		if m.Kind == "video" {
			// 图墙上每一格的预览帧(见 poster.go)
			mux.HandleFunc("GET /thumb/"+m.Slug()+"/{rel...}", s.thumb(m))
		}
		// 写操作:只在配置没关掉时真的干活,否则一律 403(见 write.go)。
		mux.HandleFunc("POST /"+m.Slug()+"/upload", s.upload(m))
		mux.HandleFunc("POST /"+m.Slug()+"/mkdir", s.mkdir(m))
		mux.HandleFunc("POST /"+m.Slug()+"/rename", s.rename(m))
		mux.HandleFunc("POST /"+m.Slug()+"/move", s.move(m))
		mux.HandleFunc("POST /"+m.Slug()+"/delete", s.remove(m))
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
		Base:      s.base,
		PageClass: name,
		Title:     s.siteName(),
		Privacy:   s.privacy,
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
		d.Sub = fmt.Sprintf("独立资源目录 %s，共 %d 个文件", config.Describe(s.roots), files)
	} else {
		d.Sub = fmt.Sprintf("局域网媒体库:%s，共 %d 个文件", strings.Join(labels, " / "), files)
	}
	s.render(w, "portal.html", d)
}

// filterEntries 按文件夹与关键词筛选列表:文件夹精确匹配(附加根的条目带自己的前缀),
// 关键词按相对路径做子串匹配(不区分大小写)。两个条件都为空时不筛。
func filterEntries(entries []library.Entry, dir, query string) []library.Entry {
	if dir == "" && query == "" {
		return entries
	}
	needle := strings.ToLower(query)
	out := make([]library.Entry, 0, len(entries))
	for _, e := range entries {
		if dir != "" && e.Dir != dir {
			continue
		}
		if needle != "" && !strings.Contains(strings.ToLower(e.Rel), needle) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// pageCount 是总页数,至少 1(空列表也算一页,页面上好显示"第 1/1 页"而不是 0)。
func pageCount(total, size int) int {
	if size <= 0 || total <= 0 {
		return 1
	}
	return (total + size - 1) / size
}

// pageAt 把请求里的页码夹进 [1, pages]:空、非法、越界一律回到边界页,
// 筛选之后页数变少时也不会剩下一个空页面。
func pageAt(raw string, pages int) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 1 {
		return 1
	}
	if n > pages {
		return pages
	}
	return n
}

// pageSlice 取第 page 页(1 起)的那一段。
func pageSlice(entries []library.Entry, page, size int) []library.Entry {
	if size <= 0 {
		return entries
	}
	from := (page - 1) * size
	if from >= len(entries) {
		return nil
	}
	to := from + size
	if to > len(entries) {
		to = len(entries)
	}
	return entries[from:to]
}

// entryIndex 在列表里找某个相对路径,找不到返回 -1。
func entryIndex(entries []library.Entry, rel string) int {
	for i := range entries {
		if entries[i].Rel == rel {
			return i
		}
	}
	return -1
}

// entryByRel 按相对路径取条目,第二个返回值表示有没有找到。
func entryByRel(entries []library.Entry, rel string) (library.Entry, bool) {
	if i := entryIndex(entries, rel); i >= 0 {
		return entries[i], true
	}
	return library.Entry{}, false
}

// pageInfo 是工具栏右侧那行分页说明:这一页是第几个到第几个、筛选后剩多少个。
// 一页装得下又没筛选时留空 —— 页头的总数已经说明了一切。
func pageInfo(page, size, total int, filtered bool) string {
	if total == 0 {
		return ""
	}
	first := (page-1)*size + 1
	shown := total - first + 1
	if shown > size {
		shown = size
	}
	last := first + shown - 1
	if filtered {
		return fmt.Sprintf("筛选后 %d 个 · 第 %d–%d 个", total, first, last)
	}
	if page == 1 && shown == total {
		return ""
	}
	return fmt.Sprintf("第 %d–%d 个 / 共 %d 个", first, last, total)
}

// pageHref 拼列表页的页码链接:只带筛选参数,深链 ?f= 不带过去
// (翻页时不该顺手又打开播放器);第一页写成不带页码的干净网址。
func (s *site) pageHref(m config.Module, dir, query string, page int) string {
	q := url.Values{}
	if dir != "" {
		q.Set("dir", dir)
	}
	if query != "" {
		q.Set("q", query)
	}
	if page > 1 {
		q.Set("p", strconv.Itoa(page))
	}
	href := s.base + "/" + m.Slug()
	if len(q) != 0 {
		href += "?" + q.Encode()
	}
	return href
}

// modulePage 模块页:列出该模块下的文件,按模块类型选列表 / 图墙 / 播放器。
// 列表先按关键词(q)与文件夹(dir)筛,再按模块的 page_size 分页(p):一页只渲染
// 一页的文件 —— 几千个文件的模块也只传一页的 HTML、只发一页的图,打开就快。
func (s *site) modulePage(m config.Module) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		all := s.scan(m)
		qv := r.URL.Query()
		curDir := strings.TrimSpace(qv.Get("dir"))
		query := strings.TrimSpace(qv.Get("q"))
		deep := qv.Get("f") // 深链:直接载入某个文件(视频 / 音频)
		size := m.PageLen()

		entries := filterEntries(all, curDir, query)
		pages := pageCount(len(entries), size)
		page := pageAt(qv.Get("p"), pages)

		// 深链指向的文件可能不在这一页(比如 ?f= 之后没有带页码):把请求带到
		// 它所在的那一页,图墙 / 列表里那一格才会出现并高亮。
		if deep != "" && pages > 1 {
			if i := entryIndex(entries, deep); i >= 0 && i/size+1 != page {
				q := url.Values{"f": {deep}, "p": {strconv.Itoa(i/size + 1)}}
				if curDir != "" {
					q.Set("dir", curDir)
				}
				if query != "" {
					q.Set("q", query)
				}
				http.Redirect(w, r, s.base+"/"+m.Slug()+"?"+q.Encode(), http.StatusFound)
				return
			}
		}

		d := s.page(m.Kind, m.Slug()) // 页面类名用 kind,链接用 slug
		d.Heading = m.Label
		d.Title = m.Label + " - " + s.siteName()
		d.Kind = m.Slug()
		d.KindLabel = m.Label
		d.Count = s.summary(all)
		d.Folders = library.Folders(all)
		d.Audio = m.Kind == "audio"
		d.CurDir = curDir
		d.Query = query
		d.Filtered = curDir != "" || query != ""
		d.Pages = pages
		d.Page = page
		d.PageInfo = pageInfo(page, size, len(entries), d.Filtered)
		if page > 1 {
			d.PrevHref = s.pageHref(m, curDir, query, page-1)
		}
		if page < pages {
			d.NextHref = s.pageHref(m, curDir, query, page+1)
		}
		d.Write = !s.srv.cfg.DisableWrite
		if d.Write {
			d.Dirs = s.dirs(m)
		}
		if msg := qv.Get("ok"); msg != "" {
			d.Flash = msg
		} else if msg := qv.Get("err"); msg != "" {
			d.Flash, d.FlashErr = msg, true
		}
		switch m.Kind {
		case "image":
			d.View = "grid"
		case "video":
			d.View = "grid" // 视频也摆成平铺格子:瓦片上是抽出来的帧图,点击在浮层里播
			d.Video = true
		case "audio":
			d.View = "player"
		default:
			d.View = "list"
		}
		// 深链 ?f=:被筛掉或不在这一页也不影响起播,按完整列表找到它就播
		if deep != "" {
			if e, ok := entryByRel(all, deep); ok {
				d.PlayerSrc = s.mediaURL(m.Slug(), e.Rel)
				d.PlayerTitle = e.Name
			}
		}
		for _, e := range pageSlice(entries, page, size) {
			d.Files = append(d.Files, s.fileVM(m, e))
		}
		if len(entries) == 0 {
			if d.Filtered {
				d.Notice = "没有匹配的资源，清空上面的筛选条件就能看到全部。"
			} else {
				d.Notice = fmt.Sprintf("这里还没有资源，把文件放进 %s 就能看到。", strings.Join(s.moduleDirs(m), " 或 "))
			}
		}
		s.render(w, "files.html", d)
	}
}

// read 阅读页:小说 / 图书转成章节后按章渲染,csv 直接出表格。
func (s *site) read(m config.Module) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rel := r.URL.Query().Get("f")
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

// scan 扫描某个模块下的文件(TTL 缓存按资源根各存一份):附加根的条目带上自己的前缀,
// 最后合成一张按目录 / 文件名自然序排好的列表。
func (s *site) scan(m config.Module) []library.Entry {
	if len(s.roots) == 1 { // 单根是最常见的情形:直接用缓存那一份,不再复制
		return library.Scan(filepath.Join(s.roots[0].Dir, m.Dir), m, s.srv.cfg.ScanTTL)
	}
	var out []library.Entry
	for _, r := range s.roots {
		entries := library.Scan(filepath.Join(r.Dir, m.Dir), m, s.srv.cfg.ScanTTL)
		out = append(out, library.Prefix(entries, r.Alias)...)
	}
	library.Sort(out)
	return out
}

// dirs 列出模块下可选的文件夹(上传 / 移动的目标):每个资源根的真实子目录,
// 附加根还要带上它的前缀本身(那是该根的模块目录)。
func (s *site) dirs(m config.Module) []string {
	var out []string
	for _, r := range s.roots {
		subs := library.Subdirs(filepath.Join(r.Dir, m.Dir))
		if r.Alias == "" {
			out = append(out, subs...)
			continue
		}
		out = append(out, r.Alias)
		for _, sub := range subs {
			out = append(out, r.Alias+"/"+sub)
		}
	}
	library.SortNames(out)
	return out
}

// moduleDirs 是模块在每个资源根下的绝对路径,列表为空时提示往哪儿放文件。
func (s *site) moduleDirs(m config.Module) []string {
	out := make([]string, 0, len(s.roots))
	for _, r := range s.roots {
		out = append(out, filepath.Join(r.Dir, m.Dir))
	}
	return out
}

func (s *site) summary(entries []library.Entry) string {
	if len(entries) == 0 {
		return "暂无资源"
	}
	return fmt.Sprintf("%d 个文件 · %s", len(entries), humanSize(totalSize(entries)))
}

// relURL 把相对路径拼成站内直链:逐段转义,保留目录分隔符。
func (s *site) relURL(prefix, kind, rel string) string {
	segs := strings.Split(rel, "/")
	for i, seg := range segs {
		segs[i] = url.PathEscape(seg)
	}
	return s.base + "/" + prefix + "/" + kind + "/" + strings.Join(segs, "/")
}

// mediaURL 是原始文件的直链(播放 / 下载 / 内嵌都用它)。
func (s *site) mediaURL(kind, rel string) string {
	return s.relURL("media", kind, rel)
}

// posterURL 是视频图墙瓦片上的预览帧直链(见 poster.go)。
func (s *site) posterURL(kind, rel string) string {
	return s.relURL("thumb", kind, rel)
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
	if !s.srv.cfg.DisableWrite { // 每一行/每张图上的重命名 / 移动 / 删除表单
		v.Rename = s.base + "/" + m.Slug() + "/rename"
		v.Move = s.base + "/" + m.Slug() + "/move"
		v.Delete = s.base + "/" + m.Slug() + "/delete"
	}
	v.Href, v.NewTab = v.URL, true // 默认直接打开原文件
	switch {
	case m.Kind == "video" || m.Kind == "audio":
		v.Play = true
		v.NewTab = false
		// 图墙上的瓦片:链接指向深链,禁用 JS 时点开就是 ?f=<路径>
		v.Href = s.base + "/" + m.Slug() + "?f=" + url.QueryEscape(e.Rel)
		if m.Kind == "video" {
			v.Poster = s.posterURL(m.Slug(), e.Rel)
		}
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
