package reader

import (
	"archive/zip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	xunicode "golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

// writeZip 用内存里给定的条目写一个 zip 文件(按给定顺序),返回其路径。
func writeZip(t *testing.T, dir, name string, entries [][2]string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	f, err := os.Create(p)
	if err != nil {
		t.Fatalf("创建 %s 失败: %v", name, err)
	}
	zw := zip.NewWriter(f)
	for _, e := range entries {
		w, err := zw.Create(e[0])
		if err != nil {
			t.Fatalf("写入 %s 失败: %v", e[0], err)
		}
		if _, err := w.Write([]byte(e[1])); err != nil {
			t.Fatalf("写入 %s 失败: %v", e[0], err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("关闭 zip 失败: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("关闭文件失败: %v", err)
	}
	return p
}

const (
	epubContainer = `<?xml version="1.0" encoding="UTF-8"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>`
	epubOPF = `<?xml version="1.0" encoding="UTF-8"?>
<package xmlns="http://www.idpf.org/2007/opf" version="2.0" unique-identifier="bookid">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>测试书</dc:title></metadata>
  <manifest>` + epubManifest + `</manifest>
  <spine>` + epubSpine + `</spine>
</package>`
	epubManifest = `<item id="c1" href="chap1.xhtml" media-type="application/xhtml+xml"/>` +
		`<item id="c2" href="../OEBPS/chap2.xhtml" media-type="application/xhtml+xml"/>` +
		`<item id="miss" href="nope.xhtml" media-type="application/xhtml+xml"/>`
	epubSpine = `<itemref idref="c1"/><itemref idref="ghost"/><itemref idref="c2"/>`
)

// writeEpub 生成一个最小 EPUB:mimetype + container.xml + OPF,外加调用方给的文档条目。
func writeEpub(t *testing.T, dir, name, manifest, spine string, docs [][2]string) string {
	t.Helper()
	opf := strings.Replace(epubOPF, epubManifest, manifest, 1)
	opf = strings.Replace(opf, epubSpine, spine, 1)
	entries := [][2]string{
		{"mimetype", "application/epub+zip"},
		{"META-INF/container.xml", epubContainer},
		{"OEBPS/content.opf", opf},
	}
	return writeZip(t, dir, name, append(entries, docs...))
}

func TestSplitChapters(t *testing.T) {
	// 目录区是连排的空壳标记(标记行紧接着下一个标记行),不算章节。
	const withTOC = "目录\n" +
		"第一章 起始\n" +
		"第二章 结束\n" +
		"\n" +
		"第一章 起始\n" +
		"正文一\n" +
		"第二章 结束\n" +
		"正文二\n"
	want := []Chapter{
		{Title: "第一章 起始", Text: "正文一"},
		{Title: "第二章 结束", Text: "正文二"},
	}

	tests := []struct {
		name string
		in   string
		want []Chapter
	}{
		{"跳过目录空壳标记", withTOC, want},
		{"CRLF 输入结果一致", strings.ReplaceAll(withTOC, "\n", "\r\n"), want},
		{"无标记时全文一章", "没有任何章节标记的正文。\n第二行。",
			[]Chapter{{Title: "全文", Text: "没有任何章节标记的正文。\n第二行。"}}},
		{"多种标记与前后空白", "  第1章 开头  \n内容A\n第 2 回 中段\n内容B\n第3卷\n内容C\n第五部 尾声\n内容D\n",
			[]Chapter{
				{Title: "第1章 开头", Text: "内容A"},
				{Title: "第 2 回 中段", Text: "内容B"},
				{Title: "第3卷", Text: "内容C"},
				{Title: "第五部 尾声", Text: "内容D"},
			}},
		{"未匹配的行不切分", "第三段落不是章节\n第X章 也不是\n正文内容",
			[]Chapter{{Title: "全文", Text: "第三段落不是章节\n第X章 也不是\n正文内容"}}},
		{"全角空格开头的标记也算", "\u3000第一章 起始\n内容A\n\u3000\u3000第二章 结束\n内容B",
			[]Chapter{
				{Title: "第一章 起始", Text: "内容A"},
				{Title: "第二章 结束", Text: "内容B"},
			}},
		{"只有空壳标记时回退全文", "第1章\n",
			[]Chapter{{Title: "全文", Text: "第1章"}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := SplitChapters(tt.in)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("SplitChapters() = %#v, 期望 %#v", got, tt.want)
			}
		})
	}
}

func TestDecode(t *testing.T) {
	const text = "中文测试"
	gb18030 := func(s string) []byte {
		out, _, err := transform.Bytes(simplifiedchinese.GB18030.NewEncoder(), []byte(s))
		if err != nil {
			t.Fatalf("GB18030 编码失败: %v", err)
		}
		return out
	}
	utf16 := func(s string, endian xunicode.Endianness, bom xunicode.BOMPolicy) []byte {
		out, _, err := transform.Bytes(xunicode.UTF16(endian, bom).NewEncoder(), []byte(s))
		if err != nil {
			t.Fatalf("UTF-16 编码失败: %v", err)
		}
		return out
	}

	tests := []struct {
		name string
		in   []byte
		want string
	}{
		{"UTF-8 带 BOM", append([]byte{0xEF, 0xBB, 0xBF}, []byte(text)...), text},
		{"UTF-8 无 BOM", []byte(text), text},
		{"GB18030", gb18030(text), text},
		{"UTF-16LE 带 BOM", utf16(text, xunicode.LittleEndian, xunicode.UseBOM), text},
		{"UTF-16BE 带 BOM", utf16(text, xunicode.BigEndian, xunicode.UseBOM), text},
		{"UTF-16LE 无 BOM 走 NUL 启发式", utf16("hello", xunicode.LittleEndian, xunicode.IgnoreBOM), "hello"},
		{"非法字节有损回退", []byte("A\xffB"), "A\uFFFDB"},
		{"空输入", nil, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Decode(tt.in)
			if got != tt.want {
				t.Errorf("Decode(%q) = %q, 期望 %q", tt.in, got, tt.want)
			}
			if !utf8.ValidString(got) || strings.ContainsRune(got, 0) {
				t.Errorf("Decode(%q) 返回的不是无 NUL 的合法 UTF-8: %q", tt.in, got)
			}
		})
	}
}

func TestDocxText(t *testing.T) {
	dir := t.TempDir()
	const documentXML = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:p><w:r><w:t>第一段</w:t></w:r></w:p>
<w:p><w:r><w:t>第二</w:t><w:t>段</w:t></w:r></w:p>
</w:body></w:document>`

	tests := []struct {
		name    string
		entries [][2]string
		want    string
		wantErr string
	}{
		{
			name:    "两个段落",
			entries: [][2]string{{"word/document.xml", documentXML}},
			want:    "第一段\n第二段",
		},
		{
			name:    "缺少 document.xml",
			entries: [][2]string{{"docProps/app.xml", "<x/>"}},
			wantErr: "不是有效的 DOCX",
		},
		{
			name:    "document.xml 无文本",
			entries: [][2]string{{"word/document.xml", "<w:document><w:body></w:body></w:document>"}},
			wantErr: "DOCX 内没有可读文本",
		},
	}

	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := writeZip(t, dir, "doc"+string(rune('a'+i))+".docx", tt.entries)
			got, err := DocxText(p)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("DocxText() 错误 = %v, 期望包含 %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("DocxText() 出错: %v", err)
			}
			if got != tt.want {
				t.Errorf("DocxText() = %q, 期望 %q", got, tt.want)
			}
		})
	}

	// 完全不是 zip 文件也要报同一个错误。
	bad := filepath.Join(dir, "notzip.docx")
	if err := os.WriteFile(bad, []byte("not a zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := DocxText(bad); err == nil || !strings.Contains(err.Error(), "不是有效的 DOCX") {
		t.Errorf("DocxText(非 zip) 错误 = %v, 期望包含 不是有效的 DOCX", err)
	}
}

func TestEpubChapters(t *testing.T) {
	dir := t.TempDir()

	const chap1 = `<?xml version="1.0" encoding="utf-8"?>
<html xmlns="http://www.w3.org/1999/xhtml"><head><title>回退标题</title><style>p{color:red}</style></head>
<body><h1>第一章&#12288;&#12288;&nbsp;开始</h1><p>正文 <b>加粗</b> 结束</p><script>alert(1)</script></body></html>`
	const chap2 = `<?xml version="1.0" encoding="utf-8"?>
<html xmlns="http://www.w3.org/1999/xhtml"><head><title>第二章 结束</title></head>
<body><p>第二章内容</p></body></html>`

	book := writeEpub(t, dir, "book.epub", epubManifest, epubSpine, [][2]string{
		{"OEBPS/chap1.xhtml", chap1},
		{"OEBPS/chap2.xhtml", chap2},
	})

	chapters, err := EpubChapters(book)
	if err != nil {
		t.Fatalf("EpubChapters() 出错: %v", err)
	}
	if len(chapters) != 2 {
		t.Fatalf("EpubChapters() 返回 %d 章, 期望 2: %#v", len(chapters), chapters)
	}
	if want := "第一章 开始"; chapters[0].Title != want {
		t.Errorf("第 1 章标题 = %q, 期望 %q", chapters[0].Title, want)
	}
	if want := "第二章 结束"; chapters[1].Title != want {
		t.Errorf("第 2 章标题 = %q, 期望 %q", chapters[1].Title, want)
	}
	if !strings.Contains(chapters[0].Text, "\u00a0") {
		t.Errorf("&nbsp; 未解码为 \\u00a0: %q", chapters[0].Text)
	}
	for _, ch := range chapters {
		if strings.ContainsAny(ch.Text, "<>") {
			t.Errorf("正文残留标签: %q", ch.Text)
		}
		if strings.Contains(ch.Text, "alert(1)") || strings.Contains(ch.Text, "color:red") {
			t.Errorf("正文残留脚本/样式: %q", ch.Text)
		}
		if strings.Contains(ch.Text, "\n\n\n") {
			t.Errorf("正文空行未合并: %q", ch.Text)
		}
	}
	// <head> 里的标题等元数据不能混进正文。
	if strings.Contains(chapters[0].Text, "回退标题") {
		t.Errorf("正文混入了 <title> 文本: %q", chapters[0].Text)
	}
	if strings.Contains(chapters[1].Text, "第二章 结束") {
		t.Errorf("正文混入了 <title> 文本: %q", chapters[1].Text)
	}
	if !strings.Contains(chapters[0].Text, "正文") || !strings.Contains(chapters[0].Text, "加粗") {
		t.Errorf("第 1 章正文不完整: %q", chapters[0].Text)
	}
	if !strings.Contains(chapters[1].Text, "第二章内容") {
		t.Errorf("第 2 章正文不完整: %q", chapters[1].Text)
	}

	// 没有 h1/title 时回退成"第 N 节"。
	untitled := writeEpub(t, dir, "untitled.epub",
		`<item id="c1" href="chap1.xhtml" media-type="application/xhtml+xml"/>`,
		`<itemref idref="c1"/>`,
		[][2]string{{"OEBPS/chap1.xhtml", `<html><body><p>无标题正文</p></body></html>`}})
	ch, err := EpubChapters(untitled)
	if err != nil {
		t.Fatalf("EpubChapters(无标题) 出错: %v", err)
	}
	if len(ch) != 1 || ch[0].Title != "第 1 节" {
		t.Fatalf("EpubChapters(无标题) = %#v, 期望单章 第 1 节", ch)
	}

	// 错误场景。
	emptySpine := writeEpub(t, dir, "empty.epub",
		`<item id="c1" href="chap1.xhtml" media-type="application/xhtml+xml"/>`, "",
		[][2]string{{"OEBPS/chap1.xhtml", chap1}})
	noContainer := writeZip(t, dir, "nocontainer.epub", [][2]string{
		{"mimetype", "application/epub+zip"},
		{"OEBPS/content.opf", strings.Replace(strings.Replace(epubOPF, epubManifest, `<item id="c1" href="chap1.xhtml" media-type="application/xhtml+xml"/>`, 1), epubSpine, `<itemref idref="c1"/>`, 1)},
	})
	badMimetype := writeZip(t, dir, "badmime.epub", [][2]string{
		{"mimetype", "text/plain"},
		{"META-INF/container.xml", epubContainer},
		{"OEBPS/content.opf", strings.Replace(strings.Replace(epubOPF, epubManifest, `<item id="c1" href="chap1.xhtml" media-type="application/xhtml+xml"/>`, 1), epubSpine, `<itemref idref="c1"/>`, 1)},
		{"OEBPS/chap1.xhtml", chap1},
	})

	tests := []struct {
		name    string
		path    string
		wantErr string
	}{
		{"空 spine", emptySpine, "EPUB 内没有可读章节"},
		{"缺少 container.xml", noContainer, "缺少 META-INF/container.xml"},
		{"mimetype 不对", badMimetype, "不是有效的 EPUB 文件"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := EpubChapters(tt.path)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("EpubChapters() 错误 = %v, 期望包含 %q", err, tt.wantErr)
			}
		})
	}
}

func TestCSV(t *testing.T) {
	dir := t.TempDir()
	gb18030 := func(s string) []byte {
		out, _, err := transform.Bytes(simplifiedchinese.GB18030.NewEncoder(), []byte(s))
		if err != nil {
			t.Fatalf("GB18030 编码失败: %v", err)
		}
		return out
	}

	crlf := filepath.Join(dir, "crlf.csv")
	if err := os.WriteFile(crlf, []byte("name,age,note\r\n\"张,三\",30,ok\r\nalice,25\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gbk := filepath.Join(dir, "gbk.csv")
	if err := os.WriteFile(gbk, gb18030("名称,备注\r\n中文,好\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		path string
		want [][]string
	}{
		{"CRLF、逗号引号与参差行", crlf, [][]string{
			{"name", "age", "note"},
			{"张,三", "30", "ok"},
			{"alice", "25"},
		}},
		{"GB18030 文件", gbk, [][]string{
			{"名称", "备注"},
			{"中文", "好"},
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := CSV(tt.path)
			if err != nil {
				t.Fatalf("CSV() 出错: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("CSV() = %#v, 期望 %#v", got, tt.want)
			}
		})
	}

	if _, err := CSV(filepath.Join(dir, "missing.csv")); err == nil || !strings.Contains(err.Error(), "解析 CSV 失败") {
		t.Errorf("CSV(不存在) 错误 = %v, 期望包含 解析 CSV 失败", err)
	}
}
