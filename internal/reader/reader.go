// Package reader 提供电子文档的读取与解析:
// 文本编码探测(Decode)、小说章节切分(SplitChapters)、
// DOCX 段落文本(DocxText)、EPUB 章节(EpubChapters)、CSV 表格(CSV)。
package reader

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	xunicode "golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

// Chapter 是可读文档中的一个可导航单元。
type Chapter struct {
	Title string `json:"title"`
	Text  string `json:"text"`
}

var bomUTF8 = []byte{0xEF, 0xBB, 0xBF}

// Decode 将文本文件的原始字节转换为 UTF-8 文本。
// 依次尝试:去掉 UTF-8 BOM → 按 BOM 指定的字节序解码 UTF-16 →
// 无 BOM 但 NUL 字节占比达四分之一的按 UTF-16 处理 → 本身合法则原样返回 →
// GB18030 → 最后用有损 UTF-8(非法字节替换为 U+FFFD)。
func Decode(raw []byte) string {
	raw = bytes.TrimPrefix(raw, bomUTF8)
	if len(raw) >= 2 {
		switch {
		case raw[0] == 0xFF && raw[1] == 0xFE:
			return decodeUTF16(raw, xunicode.LittleEndian)
		case raw[0] == 0xFE && raw[1] == 0xFF:
			return decodeUTF16(raw, xunicode.BigEndian)
		}
	}
	if looksUTF16(raw) {
		return decodeUTF16NoBOM(raw)
	}
	if utf8.Valid(raw) {
		return string(raw)
	}
	if s, _, err := transform.String(simplifiedchinese.GB18030.NewDecoder(), string(raw)); err == nil {
		return s
	}
	return lossyUTF8(raw)
}

// decodeUTF16 按 BOM 指定的字节序解码 UTF-16(解码器会去掉 BOM)。
func decodeUTF16(raw []byte, endian xunicode.Endianness) string {
	s, _, err := transform.String(xunicode.UTF16(endian, xunicode.UseBOM).NewDecoder(), string(raw))
	if err != nil {
		return lossyUTF8(raw)
	}
	return s
}

// looksUTF16 用 NUL 字节占比启发式识别没有 BOM 的 UTF-16 文本。
func looksUTF16(raw []byte) bool {
	n := len(raw)
	if n < 4 {
		return false
	}
	if n > 512 {
		n = 512
	}
	nuls := 0
	for _, b := range raw[:n] {
		if b == 0 {
			nuls++
		}
	}
	return nuls > 0 && nuls*4 >= n
}

// decodeUTF16NoBOM 无 BOM 时字节序未知,两种都试后取更像文本的一种,平局取小端。
func decodeUTF16NoBOM(raw []byte) string {
	le, _, errLE := transform.String(xunicode.UTF16(xunicode.LittleEndian, xunicode.IgnoreBOM).NewDecoder(), string(raw))
	be, _, errBE := transform.String(xunicode.UTF16(xunicode.BigEndian, xunicode.IgnoreBOM).NewDecoder(), string(raw))
	switch {
	case errLE != nil && errBE != nil:
		return lossyUTF8(raw)
	case errLE != nil:
		return be
	case errBE != nil:
		return le
	}
	if textScore(be) > textScore(le) {
		return be
	}
	return le
}

// textScore 给解码结果打分:可打印字符加分,替换字符与控制字符扣分。
func textScore(s string) int {
	score := 0
	for _, r := range s {
		switch {
		case r == utf8.RuneError:
			score -= 100
		case r == '\n' || r == '\r' || r == '\t':
			score++
		case unicode.IsPrint(r):
			score += 2
		default:
			score--
		}
	}
	return score
}

// lossyUTF8 把任意字节转成 UTF-8,非法字节替换为 U+FFFD。
func lossyUTF8(b []byte) string {
	return strings.ToValidUTF8(string(b), "\uFFFD")
}

// pySpace 等价于 Python 正则的 \s:ASCII 空白 + Unicode 空白(含全角空格 \u3000)。
// Go 的 \s 只认 ASCII,直接用会漏掉"　第一章"这类以全角空格开头的标记行。
const pySpace = `\t\n\v\f\r\x{1c}-\x{1f} \x{85}\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}`

// 章节标记:第 N 章/回/卷/节/部,可带最多 40 字的标题。
var chapterMarkRe = regexp.MustCompile(`^[` + pySpace + `]*第[` + pySpace + `]*[0-9零一二三四五六七八九十百千两〇]+[` + pySpace + `]*[章回卷节部][^\n]{0,40}$`)

// SplitChapters 按章节标记切分纯文本。
// 标记行之后的正文到下一个标记行之前为该章内容;正文为空的标记(目录区那种
// 连排的空壳标记)会被跳过;完全切不出章节时整篇作为一章"全文"返回。
func SplitChapters(text string) []Chapter {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")

	type mark struct {
		line  int
		title string
	}
	var marks []mark
	for i, l := range lines {
		if chapterMarkRe.MatchString(l) {
			marks = append(marks, mark{line: i, title: strings.TrimSpace(l)})
		}
	}

	chapters := []Chapter{}
	for idx, m := range marks {
		end := len(lines)
		if idx+1 < len(marks) {
			end = marks[idx+1].line
		}
		body := strings.TrimSpace(strings.Join(lines[m.line+1:end], "\n"))
		if body == "" {
			continue
		}
		chapters = append(chapters, Chapter{Title: m.title, Text: body})
	}
	if len(chapters) == 0 {
		return []Chapter{{Title: "全文", Text: strings.TrimSpace(text)}}
	}
	return chapters
}

var (
	docxParaRe = regexp.MustCompile(`(?s)<w:p[ >].*?</w:p>`)
	docxTextRe = regexp.MustCompile(`<w:t[^>]*>([^<]*)</w:t>`)
)

// DocxText 解析 .docx:从 word/document.xml 按段落顺序提取文本。
func DocxText(path string) (string, error) {
	z, err := zip.OpenReader(path)
	if err != nil {
		return "", errors.New("不是有效的 DOCX 文件")
	}
	defer z.Close()

	var xml string
	found := false
	for _, f := range z.File {
		if f.Name != "word/document.xml" {
			continue
		}
		s, err := readZipLossy(f)
		if err != nil {
			return "", errors.New("不是有效的 DOCX 文件")
		}
		xml, found = s, true
		break
	}
	if !found {
		return "", errors.New("不是有效的 DOCX 文件")
	}

	var out []string
	for _, p := range docxParaRe.FindAllString(xml, -1) {
		texts := docxTextRe.FindAllStringSubmatch(p, -1)
		if len(texts) == 0 {
			continue
		}
		var sb strings.Builder
		for _, t := range texts {
			sb.WriteString(t[1])
		}
		out = append(out, sb.String())
	}
	text := strings.TrimSpace(strings.Join(out, "\n"))
	if text == "" {
		return "", errors.New("DOCX 内没有可读文本")
	}
	return text, nil
}

var (
	epubFullPathRe = regexp.MustCompile(`full-path="([^"]+)"`)
	epubItemRe     = regexp.MustCompile(`<item\b[^>]*\bid="([^"]+)"[^>]*\bhref="([^"]+)"`)
	epubRefRe      = regexp.MustCompile(`<itemref\b[^>]*\bidref="([^"]+)"`)
	epubHeadRe     = regexp.MustCompile(`(?is)<h[123][^>]*>(.*?)</h[123]>`)
	epubTitleRe    = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	epubHeadTagRe  = regexp.MustCompile(`(?is)<head[^>]*>.*?</head>`) // 头部元数据不进正文
	epubScriptRe   = regexp.MustCompile(`(?is)<script.*?</script>`)
	epubStyleRe    = regexp.MustCompile(`(?is)<style.*?</style>`)
	epubTagRe      = regexp.MustCompile(`(?s)<[^>]+>`)
	epubBlankRe    = regexp.MustCompile(`\n{3,}`)
	spaceRe        = regexp.MustCompile(`[` + pySpace + `]+`)
)

// EpubChapters 解析 .epub:按 spine 顺序提取各章节标题与正文文本。
func EpubChapters(path string) ([]Chapter, error) {
	z, err := zip.OpenReader(path)
	if err != nil {
		return nil, errors.New("不是有效的 EPUB 文件")
	}
	defer z.Close()

	files := make(map[string]*zip.File, len(z.File))
	for _, f := range z.File {
		files[f.Name] = f
	}

	if f, ok := files["mimetype"]; ok {
		mt, err := readZipLossy(f)
		if err != nil {
			return nil, errors.New("不是有效的 EPUB 文件")
		}
		if !strings.Contains(strings.ToLower(strings.TrimSpace(mt)), "epub") {
			return nil, errors.New("不是有效的 EPUB 文件")
		}
	}

	containerFile, ok := files["META-INF/container.xml"]
	if !ok {
		return nil, errors.New("缺少 META-INF/container.xml")
	}
	container, err := readZipLossy(containerFile)
	if err != nil {
		return nil, errors.New("不是有效的 EPUB 文件")
	}
	m := epubFullPathRe.FindStringSubmatch(container)
	if m == nil {
		return nil, errors.New("container.xml 缺少 rootfile")
	}
	opfPath := strings.TrimSpace(m[1])
	opfFile, ok := files[opfPath]
	if !ok {
		return nil, errors.New("不是有效的 EPUB 文件")
	}
	opf, err := readZipLossy(opfFile)
	if err != nil {
		return nil, errors.New("不是有效的 EPUB 文件")
	}

	base := zipDir(opfPath)
	manifest := make(map[string]string)
	for _, it := range epubItemRe.FindAllStringSubmatch(opf, -1) {
		manifest[it[1]] = it[2]
	}

	chapters := []Chapter{}
	for _, ref := range epubRefRe.FindAllStringSubmatch(opf, -1) {
		href, ok := manifest[ref[1]]
		if !ok {
			continue
		}
		f, ok := files[resolveZipPath(base, href)]
		if !ok {
			continue
		}
		doc, err := readZipLossy(f)
		if err != nil {
			continue
		}
		title, body := epubChapterText(doc)
		if title == "" {
			title = fmt.Sprintf("第 %d 节", len(chapters)+1)
		}
		if body == "" {
			continue
		}
		chapters = append(chapters, Chapter{Title: title, Text: body})
	}
	if len(chapters) == 0 {
		return nil, errors.New("EPUB 内没有可读章节")
	}
	return chapters, nil
}

// epubChapterText 从单个 XHTML 文档里取出标题与正文文本。
func epubChapterText(doc string) (title, body string) {
	if hm := epubHeadRe.FindStringSubmatch(doc); hm != nil {
		title = hm[1]
	} else if tm := epubTitleRe.FindStringSubmatch(doc); tm != nil {
		title = tm[1]
	}
	title = strings.TrimSpace(spaceRe.ReplaceAllString(html.UnescapeString(epubTagRe.ReplaceAllString(title, "")), " "))

	body = epubHeadTagRe.ReplaceAllString(doc, "")
	body = epubScriptRe.ReplaceAllString(body, "")
	body = epubStyleRe.ReplaceAllString(body, "")
	body = epubTagRe.ReplaceAllString(body, "\n")
	body = html.UnescapeString(body)
	body = epubBlankRe.ReplaceAllString(body, "\n\n")
	return title, strings.TrimSpace(body)
}

// resolveZipPath 把 EPUB 内部链接解析为 zip 里 / 分隔的条目名。
func resolveZipPath(base, href string) string {
	href = strings.TrimSpace(strings.ReplaceAll(href, `\`, "/"))
	if i := strings.IndexAny(href, "?#"); i >= 0 {
		href = href[:i]
	}
	var segs []string
	if base != "" && !strings.HasPrefix(href, "/") {
		segs = append(segs, strings.Split(strings.Trim(base, "/"), "/")...)
	}
	for _, s := range strings.Split(href, "/") {
		switch s {
		case "", ".":
		case "..":
			if len(segs) > 0 {
				segs = segs[:len(segs)-1]
			}
		default:
			segs = append(segs, s)
		}
	}
	return strings.Join(segs, "/")
}

// zipDir 返回 zip 条目名所在目录(无目录时为空串)。
func zipDir(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[:i]
	}
	return ""
}

// readZipLossy 读取 zip 条目内容,非法 UTF-8 字节替换为 U+FFFD。
func readZipLossy(f *zip.File) (string, error) {
	rc, err := f.Open()
	if err != nil {
		return "", err
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		return "", err
	}
	return lossyUTF8(b), nil
}

// CSV 读取 CSV 文件的所有行(含表头行),各行字段数可以不一致。
func CSV(path string) ([][]string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("解析 CSV 失败: %w", err)
	}
	r := csv.NewReader(strings.NewReader(Decode(raw)))
	r.FieldsPerRecord = -1
	rows, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("解析 CSV 失败: %w", err)
	}
	return rows, nil
}
