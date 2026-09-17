//go:build windows

package reader

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// docTimeout 是单次 Word 转换允许的最长时间,超时即放弃。
const docTimeout = 120 * time.Second

// docExitNoWord 是脚本发现本机没有 Word 时的退出码。
const docExitNoWord = 3

// docNoWordMark 是脚本发现本机没有 Word 时打印的标记。
const docNoWordMark = "LW-NOWORD"

// docOutLimit 是错误信息里附带命令输出的字符数上限。
const docOutLimit = 500

// docScript 用 Word COM 把 .doc 另存为 Unicode 文本(格式 7 = wdFormatUnicodeText)。
// 输入/输出路径只经环境变量传入,不拼进脚本,免得路径里的引号、空格、非 ASCII 出问题。
const docScript = `$ErrorActionPreference='Stop'
try { $w = New-Object -ComObject Word.Application } catch { Write-Output 'LW-NOWORD'; exit 3 }
$w.Visible=$false
$w.DisplayAlerts=0
try {
  $d = $w.Documents.Open($env:LW_DOC_IN, $false, $true)
  $d.SaveAs2($env:LW_DOC_OUT, 7)
} finally {
  if ($d) { $d.Close(0) }
  $w.Quit()
}
Write-Output 'LW-OK'
`

// docText 用本机 Word 把 path 另存为 Unicode 文本,返回其原始字节(交给 Decode 解码)。
func docText(path string) (string, error) {
	dir, err := os.MkdirTemp("", "lw-doc-")
	if err != nil {
		return "", errors.New("无法创建临时目录")
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "out.txt")

	ctx, cancel := context.WithTimeout(context.Background(), docTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, "powershell.exe",
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass",
		"-EncodedCommand", encodePS(docScript))
	cmd.Env = append(os.Environ(), "LW_DOC_IN="+path, "LW_DOC_OUT="+out)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	if err := cmd.Run(); err != nil {
		if isNoWord(err, stdout.String()) {
			return "", ErrNoWord
		}
		return "", docErr(ctx, err, stdout.String(), stderr.String())
	}

	raw, err := os.ReadFile(out)
	if err != nil {
		return "", errors.New("Word 没有生成文本")
	}
	return string(raw), nil
}

// isNoWord 判断失败是不是因为本机没有 Word:脚本会打印标记并以 3 退出。
func isNoWord(err error, stdout string) bool {
	if strings.Contains(stdout, docNoWordMark) {
		return true
	}
	var ee *exec.ExitError
	return errors.As(err, &ee) && ee.ExitCode() == docExitNoWord
}

// docErr 把命令失败整理成简短的中文错误,附上退出码与裁剪过的输出。
func docErr(ctx context.Context, err error, stdout, stderr string) error {
	if ctx.Err() != nil {
		return errors.New("Word 转换超时")
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return fmt.Errorf("Word 转换失败(退出码 %d):%s", ee.ExitCode(), docMsg(stdout, stderr))
	}
	return errors.New("无法启动 PowerShell")
}

var (
	// docCLIXMLErrorRe 抓出 CLIXML 里的错误正文:stderr 被重定向时,
	// powershell.exe 不输出纯文本,而是把错误序列化成 CLIXML。
	docCLIXMLErrorRe = regexp.MustCompile(`(?s)<S S="Error">(.*?)</S>`)
	// docCLIXMLEscRe 匹配 CLIXML 的 _x000D_ 这类字符转义。
	docCLIXMLEscRe = regexp.MustCompile(`_x([0-9A-Fa-f]{4})_`)
)

// docMsg 从命令输出里取出给用户看的正文:剥掉 CLIXML 外壳,按系统代码页解码成
// UTF-8,压成一行并裁剪到 docOutLimit 个字符。优先用 stderr,它为空时才用 stdout。
func docMsg(stdout, stderr string) string {
	raw := stderr
	if strings.TrimSpace(raw) == "" {
		raw = stdout
	}
	if ms := docCLIXMLErrorRe.FindAllStringSubmatch(raw, -1); len(ms) > 0 {
		var sb strings.Builder
		for _, m := range ms {
			sb.WriteString(m[1])
		}
		raw = sb.String()
	}
	raw = docCLIXMLEscRe.ReplaceAllStringFunc(raw, unescapeCLIXML)
	out := strings.Join(strings.Fields(html.UnescapeString(Decode([]byte(raw)))), " ")
	if r := []rune(out); len(r) > docOutLimit {
		return string(r[:docOutLimit]) + "…"
	}
	return out
}

// unescapeCLIXML 把 _x000D_ 还原成对应字符,认不出就原样保留。
func unescapeCLIXML(esc string) string {
	v, err := strconv.ParseUint(esc[2:6], 16, 32)
	if err != nil {
		return esc
	}
	return string(rune(v))
}

// encodePS 把脚本转成 powershell -EncodedCommand 需要的 base64(UTF-16LE)。
func encodePS(script string) string {
	codes := utf16.Encode([]rune(script))
	buf := make([]byte, 0, len(codes)*2)
	for _, c := range codes {
		buf = append(buf, byte(c), byte(c>>8))
	}
	return base64.StdEncoding.EncodeToString(buf)
}
