// 模块目录的写操作:上传(写进当前看的文件夹)、新建子文件夹、重命名、移动到本模块的子文件夹、删除文件。
// 三条规则贯穿所有操作:目标必须落在模块目录之内、文件名必须是单层名字、
// 扩展名必须属于该模块(否则写进去也列不出来,等于丢文件)。
// 删除是唯一不可撤销的操作,只认文件、不认目录,页面上的按钮还要过一次确认。
// 配置里 disable_write=true 时这些路径一律 403,页面上也不会出现表单。
// 隐私站的写操作由 privacyHandler 那层会话校验兜底,未登录是 403。
package server

import (
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/deminzhang/light-web/internal/config"
	"github.com/deminzhang/light-web/internal/library"
)

// formMemory 是 multipart 表单在内存里的上限,超出部分由标准库落到系统临时文件;
// 上传的文件始终流式写盘,不整块进内存。
const formMemory = 32 << 20

// logOp 记一笔写操作。页面上"点了没反应"时,这份记录是唯一能分清
// "请求根本没到" 与 "请求到了但被拒 / 失败" 的东西,排查省事;
// 末尾带上客户端标记,好知道是哪个浏览器在点。
func logOp(r *http.Request, m config.Module, format string, args ...any) {
	log.Printf("%s %s [%s] %s (%s)", r.Method, r.URL.Path, m.Slug(), fmt.Sprintf(format, args...), clientHint(r))
}

// clientHint 从 User-Agent 里挑一个能认出浏览器的短标记。
func clientHint(r *http.Request) string {
	ua := r.UserAgent()
	if ua == "" {
		return "无 UA"
	}
	if i := strings.IndexByte(ua, ' '); i > 0 && i < 40 {
		return ua[:i]
	}
	if len(ua) > 40 {
		return ua[:40]
	}
	return ua
}

// allowWrite 检查配置是否允许写操作。
func (s *site) allowWrite(w http.ResponseWriter, r *http.Request, m config.Module) bool {
	if s.srv.cfg.DisableWrite {
		logOp(r, m, "拒绝:配置里关掉了写操作")
		http.Error(w, "403 写操作已关闭(disable_write)", http.StatusForbidden)
		return false
	}
	return true
}

// writeBack 写操作结束后回到模块列表页,并把结果提示挂在查询串上;
// dir 决定列表回来时停在哪个文件夹(对应列表页顶部的文件夹筛选)。
func (s *site) writeBack(w http.ResponseWriter, r *http.Request, m config.Module, dir, msg string, failed bool) {
	if failed {
		logOp(r, m, "失败:%s", msg)
	} else {
		logOp(r, m, "%s", msg)
	}
	q := url.Values{}
	if dir != "" {
		q.Set("dir", dir)
	}
	if failed {
		q.Set("err", msg)
	} else {
		q.Set("ok", msg)
	}
	target := s.base + "/" + m.Slug()
	if len(q) != 0 {
		target += "?" + q.Encode()
	}
	http.Redirect(w, r, target, http.StatusSeeOther)
}

// targetDir 校验上传 / 移动的目标文件夹:必须在模块目录之内,不能是已存在的文件,
// 路径里也不能出现隐藏段(以 . 或 $ 开头的目录不进列表,写进去等于丢文件)。
// create 为真时建好缺失的层级。返回相对模块目录的路径(顶级为空)与磁盘绝对路径。
func targetDir(root, rel string, create bool) (string, string, bool) {
	rel = strings.TrimSpace(rel)
	if rel == "" || rel == "." {
		return "", root, true
	}
	full, ok := library.Resolve(root, rel)
	if !ok {
		return "", "", false
	}
	back, err := filepath.Rel(root, full)
	if err != nil || back == ".." || strings.HasPrefix(back, ".."+string(filepath.Separator)) {
		return "", "", false
	}
	back = filepath.ToSlash(back)
	for _, seg := range strings.Split(back, "/") {
		if seg == "" || seg[0] == '.' || seg[0] == '$' {
			return "", "", false
		}
	}
	switch info, err := os.Stat(full); {
	case err == nil && !info.IsDir():
		return "", "", false
	case err == nil:
		return back, full, true
	}
	if !create {
		return "", "", false
	}
	if err := os.MkdirAll(full, 0o755); err != nil {
		return "", "", false
	}
	return back, full, true
}

// safeName 校验用户给的文件名:单层名字,不含分隔符、控制字符与 Windows 非法字符,
// 也不是隐藏文件 / Office 锁文件。
func safeName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." || len([]rune(name)) > 180 {
		return "", false
	}
	if strings.ContainsAny(name, `/\:*?"<>|`) || strings.ContainsRune(name, 0) {
		return "", false
	}
	switch []rune(name)[0] {
	case '.', '$', '~':
		return "", false
	}
	if strings.HasSuffix(name, ".") {
		return "", false // Windows 会把结尾的点吃掉
	}
	return name, true
}

// fileDir 取相对路径所在的文件夹(顶级为空),用于回到列表时定位。
func fileDir(rel string) string {
	dir := path.Dir(filepath.ToSlash(rel))
	if dir == "." {
		return ""
	}
	return dir
}

// dirLabel 把目标文件夹名。
func dirLabel(dir string) string {
	if dir == "" {
		return "模块根目录"
	}
	return dir
}

// extHint 列出模块收录的扩展名,出错提示里用。
func extHint(m config.Module) string { return strings.Join(m.Exts, " / ") }

// 改名 / 删除撞上"文件被占用"时的等待:重试次数 × 间隔。
// 占住文件的通常是刚被叫停、还在收尾的 ffmpeg,或正在断开连接的播放流,等几百毫秒就会让开。
const (
	busyRetries = 8
	busyWait    = 250 * time.Millisecond
)

// retryBusy 反复试一个会被"文件被占用"挡住的动作(改名 / 删除)。
// 别的错误(路径不存在、权限不足)立刻返回,不做无谓等待。
func retryBusy(op func() error) error {
	err := op()
	for i := 0; err != nil && fileBusy(err) && i < busyRetries; i++ {
		time.Sleep(busyWait)
		err = op()
	}
	return err
}

// busyHint 给失败提示补一句人话:Windows 上最常见的失败原因是文件正被播放 / 转码占用。
func busyHint(err error) string {
	if fileBusy(err) {
		return "，文件正被别的程序占用(比如正在播放或转码)，停掉后再试"
	}
	return ""
}

// mkdir 在模块目录下新建一个子文件夹(可多级,如 合集/第二季),好让上传有个落脚的地方。
// 和别的写操作守同一条规矩:只能落在模块目录之内,隐藏目录与盘符一律拒绝;
// 已经存在的当成功提示,重复点一下不该报红。
func (s *site) mkdir(m config.Module) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.allowWrite(w, r, m) {
			return
		}
		raw := strings.TrimSpace(r.FormValue("dir"))
		if raw == "" {
			s.writeBack(w, r, m, "", "新建文件夹要先填个名字", true)
			return
		}
		if rel, _, ok := s.targetIn(m, raw, false); ok {
			s.writeBack(w, r, m, rel, "文件夹已经存在:"+rel, false)
			return
		}
		rel, _, ok := s.targetIn(m, raw, true)
		if !ok {
			// 撞上已有文件和名字不合法是两码事,分开说
			base, _, rest := s.moduleRoot(m, raw)
			if full, valid := library.Resolve(base, rest); valid {
				if info, err := os.Stat(full); err == nil && !info.IsDir() {
					s.writeBack(w, r, m, "", "这里已经有个同名文件:"+raw, true)
					return
				}
			}
			s.writeBack(w, r, m, "", "文件夹名不合法(不能越出模块目录,也不能以 . 或 $ 开头)", true)
			return
		}
		s.writeBack(w, r, m, rel, "已新建文件夹 "+rel+",接下来传到这儿就行", false)
	}
}

// upload 把 multipart 表单里的文件写进 dir 指定的子目录(留空 = 模块根目录)。
// 先整批校验再落盘:任何一个文件不合格就全批拒绝,不会留下半截结果。
func (s *site) upload(m config.Module) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.allowWrite(w, r, m) {
			return
		}
		if err := r.ParseMultipartForm(formMemory); err != nil {
			http.Error(w, "400 表单解析失败:"+err.Error(), http.StatusBadRequest)
			return
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()

		raw := r.FormValue("dir")
		headers := r.MultipartForm.File["file"]
		if len(headers) == 0 {
			s.writeBack(w, r, m, raw, "没有选择文件", true)
			return
		}
		base, _, _ := s.moduleRoot(m, raw)
		dirClean, dirFull, ok := s.targetIn(m, raw, true)
		if !ok {
			s.writeBack(w, r, m, raw, "目标文件夹不合法", true)
			return
		}
		names := make([]string, 0, len(headers))
		dsts := make([]string, 0, len(headers))
		seen := make(map[string]bool, len(headers))
		for _, fh := range headers {
			name, ok := safeName(filepath.Base(strings.ReplaceAll(fh.Filename, `\`, "/")))
			if !ok {
				s.writeBack(w, r, m, dirClean, "文件名不合法:"+fh.Filename, true)
				return
			}
			if !m.HasExt(filepath.Ext(name)) {
				s.writeBack(w, r, m, dirClean,
					fmt.Sprintf("%s 不属于%s，本模块收录:%s", name, m.Label, extHint(m)), true)
				return
			}
			if seen[name] {
				s.writeBack(w, r, m, dirClean, "同一次上传里有重名文件:"+name, true)
				return
			}
			dst := filepath.Join(dirFull, name)
			if _, err := os.Stat(dst); err == nil {
				s.writeBack(w, r, m, dirClean, name+" 已经存在，换个名字或先重命名", true)
				return
			}
			seen[name] = true
			names = append(names, name)
			dsts = append(dsts, dst)
		}

		for i, fh := range headers {
			// 先写 .part 再改名:传了一半的文件不会出现在列表里(扫描会跳过 .part)
			tmp := dsts[i] + ".part"
			if err := saveUpload(fh, tmp); err != nil {
				_ = os.Remove(tmp)
				s.writeBack(w, r, m, dirClean, "写入失败:"+err.Error(), true)
				return
			}
			if err := os.Rename(tmp, dsts[i]); err != nil {
				_ = os.Remove(tmp)
				s.writeBack(w, r, m, dirClean, "保存失败:"+err.Error(), true)
				return
			}
			log.Printf("上传 %s", dsts[i])
		}
		library.Invalidate(base, m)
		s.writeBack(w, r, m, dirClean,
			fmt.Sprintf("已上传 %d 个文件到 %s:%s", len(names), dirLabel(dirClean), strings.Join(names, "、")), false)
	}
}

// saveUpload 把表单里的一个文件流式写到 dst。
func saveUpload(fh *multipart.FileHeader, dst string) error {
	src, err := fh.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, src); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// rename 只改文件名,文件留在原文件夹;新名字的扩展名仍须属于本模块。
func (s *site) rename(m config.Module) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.allowWrite(w, r, m) {
			return
		}
		rel := r.FormValue("rel")
		base, _, _ := s.moduleRoot(m, rel)
		src, ok := s.pathIn(m, rel)
		if !ok {
			logOp(r, m, "拒绝:路径不合法 %q", rel)
			http.Error(w, "400 路径不合法", http.StatusBadRequest)
			return
		}
		info, err := os.Stat(src)
		if err != nil || info.IsDir() {
			logOp(r, m, "拒绝:文件不存在 %q", rel)
			http.Error(w, "404 文件不存在", http.StatusNotFound)
			return
		}
		dirClean := fileDir(rel)
		name, ok := safeName(r.FormValue("name"))
		if !ok {
			s.writeBack(w, r, m, dirClean, "文件名不合法", true)
			return
		}
		if !m.HasExt(filepath.Ext(name)) {
			s.writeBack(w, r, m, dirClean,
				fmt.Sprintf("%s 不属于%s，本模块收录:%s", name, m.Label, extHint(m)), true)
			return
		}
		dst := filepath.Join(filepath.Dir(src), name)
		if dst == src {
			s.writeBack(w, r, m, dirClean, "名称没有变化", false)
			return
		}
		// 只改大小写时目标就是自己,不算重名
		if _, err := os.Stat(dst); err == nil && !strings.EqualFold(dst, src) {
			s.writeBack(w, r, m, dirClean, name+" 已经存在", true)
			return
		}
		// 转码中的 ffmpeg 捏着源文件:不叫停,Windows 上改不了名,产物也随路径一起作废
		s.srv.tc.stopSource(src)
		if err := retryBusy(func() error { return os.Rename(src, dst) }); err != nil {
			s.writeBack(w, r, m, dirClean, "重命名失败:"+err.Error()+busyHint(err), true)
			return
		}
		library.Invalidate(base, m)
		log.Printf("重命名 %s → %s", src, dst)
		s.writeBack(w, r, m, dirClean, "已重命名为 "+name, false)
	}
}

// move 把文件挪到本模块的另一个子文件夹(留空 = 模块根目录),文件夹不存在就建。
func (s *site) move(m config.Module) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.allowWrite(w, r, m) {
			return
		}
		rel := r.FormValue("rel")
		base, _, _ := s.moduleRoot(m, rel)
		src, ok := s.pathIn(m, rel)
		if !ok {
			logOp(r, m, "拒绝:路径不合法 %q", rel)
			http.Error(w, "400 路径不合法", http.StatusBadRequest)
			return
		}
		info, err := os.Stat(src)
		if err != nil || info.IsDir() {
			logOp(r, m, "拒绝:文件不存在 %q", rel)
			http.Error(w, "404 文件不存在", http.StatusNotFound)
			return
		}
		dirClean, dirFull, ok := s.targetIn(m, r.FormValue("dir"), true)
		if !ok {
			s.writeBack(w, r, m, fileDir(rel), "目标文件夹不合法", true)
			return
		}
		name := filepath.Base(src)
		dst := filepath.Join(dirFull, name)
		if dst == src {
			s.writeBack(w, r, m, dirClean, "文件已经在这个文件夹里", false)
			return
		}
		if _, err := os.Stat(dst); err == nil {
			s.writeBack(w, r, m, dirClean, name+" 在目标文件夹里已经存在", true)
			return
		}
		s.srv.tc.stopSource(src) // 同上:转码占着源文件
		if err := retryBusy(func() error { return os.Rename(src, dst) }); err != nil {
			s.writeBack(w, r, m, dirClean, "移动失败:"+err.Error()+busyHint(err), true)
			return
		}
		library.Invalidate(base, m)
		log.Printf("移动 %s → %s", src, dst)
		s.writeBack(w, r, m, dirClean,
			fmt.Sprintf("已把 %s 移动到 %s", name, dirLabel(dirClean)), false)
	}
}

// remove 删除模块目录里的一个文件,删掉就找不回来了(页面上先弹一次确认)。
// 文件夹不在这条路上:目录不存在管理器,误删一整目录的代价太大,与重命名 / 移动一样只认文件。
func (s *site) remove(m config.Module) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.allowWrite(w, r, m) {
			return
		}
		rel := r.FormValue("rel")
		base, _, _ := s.moduleRoot(m, rel)
		src, ok := s.pathIn(m, rel)
		if !ok {
			logOp(r, m, "拒绝:路径不合法 %q", rel)
			http.Error(w, "400 路径不合法", http.StatusBadRequest)
			return
		}
		info, err := os.Stat(src)
		if err != nil || info.IsDir() {
			logOp(r, m, "拒绝:文件不存在 %q", rel)
			http.Error(w, "404 文件不存在", http.StatusNotFound)
			return
		}
		dirClean := fileDir(rel)
		s.srv.tc.stopSource(src) // 转码中的 ffmpeg 捏着源文件,不叫停就删不掉
		if err := retryBusy(func() error { return os.Remove(src) }); err != nil {
			s.writeBack(w, r, m, dirClean, "删除失败:"+err.Error()+busyHint(err), true)
			return
		}
		library.Invalidate(base, m)
		log.Printf("删除 %s", src)
		s.writeBack(w, r, m, dirClean, "已删除 "+filepath.Base(src), false)
	}
}
