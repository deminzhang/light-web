package server

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/deminzhang/light-web/internal/library"
)

// pageData 是所有页面模板共用的数据。Base 决定站内链接前缀("" 或 "/privacy")。
type pageData struct {
	Base      string
	PageClass string // body 上的 page-<PageClass> 类名
	Title     string // <title>
	Heading   string // 页面大标题
	Sub       string // 主页副标题
	Privacy   bool

	Nav   []moduleVM // 顶部导航
	Cards []moduleVM // 主页卡片(仅主页)

	// 模块页
	Kind        string
	KindLabel   string
	View        string // grid | player | list
	Count       string
	Notice      string
	Flash       string   // 写操作的结果提示
	FlashErr    bool     // 提示是失败还是成功
	Write       bool     // 是否开放上传 / 重命名 / 移动 / 删除
	Dirs        []string // 模块下已存在的子目录(上传目标 / 移动目标)
	CurDir      string   // 当前选中的文件夹
	Query       string   // 名称筛选关键词
	Filtered    bool     // 当前是否带着文件夹 / 关键词筛选
	Files       []fileVM
	Folders     []string
	Page        int    // 当前页码,从 1 起
	Pages       int    // 总页数,至少 1
	PageInfo    string // 工具栏右侧的分页说明(一页装得下且没筛选时为空)
	PrevHref    string // 上一页链接,第一页为空
	NextHref    string // 下一页链接,最后一页为空
	Audio       bool
	Video       bool // 视频模块:图墙瓦片 + 浮层播放器
	PlayerSrc   string
	PlayerTitle string

	// 阅读页
	BackHref     string
	File         string
	FileURL      string // 原文件直链
	Embed        string // 内嵌查看的地址(pdf)
	ChapterTitle string
	Chapters     []tocVM
	Paragraphs   []string
	Sheets       []sheetVM
	Prev         string
	Next         string

	// 登录页
	LoginNext string
	Err       string
}

type moduleVM struct {
	Label  string
	Href   string
	Count  string
	Note   string
	Active bool
}

type fileVM struct {
	Name     string
	Rel      string
	Dir      string
	Size     string
	Mod      string
	URL      string // 媒体直链
	Poster   string // 视频图墙瓦片上的预览帧(其余模块为空)
	Href     string // 主链接:播放/阅读/下载
	Alt      string // 次链接(原文件)
	Play     bool   // 点击后载入播放器
	NewTab   bool
	Download bool

	// 写操作的表单地址(rel 由表单自己带,这里只放 action)
	Rename string
	Move   string
	Delete string
}

type tocVM struct {
	Title  string
	Href   string
	Active bool
}

type sheetVM struct {
	Title string
	Rows  [][]string
}

// humanSize 把字节数转成 1.5 MB 这样的可读文本。
func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KB", "MB", "GB", "TB", "PB"}
	v := float64(n)
	i := -1
	for v >= unit && i < len(units)-1 {
		v /= unit
		i++
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}

// totalSize 汇总一批文件的字节数。
func totalSize(entries []library.Entry) int64 {
	var n int64
	for _, e := range entries {
		n += e.Size
	}
	return n
}

// paragraphs 把正文按行拆成段落,丢掉空行。
func paragraphs(text string) []string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// hasReader 判断模块是否有站内阅读页(图书、小说)。
func hasReader(kind string) bool { return kind == "book" || kind == "novel" }

// readable 判断某个模块下的文件能否在浏览器里直接阅读(.doc 靠本机 Word 转换)。
func readable(kind, name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	if kind == "novel" {
		return ext == ".txt" || ext == ".md"
	}
	switch ext {
	case ".txt", ".md", ".docx", ".doc", ".epub", ".csv", ".pdf":
		return true
	}
	return false
}
