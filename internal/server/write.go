// 模块目录的写操作:上传(写进当前看的文件夹)、重命名、移动到本模块的子文件夹。
// 三条规则贯穿所有操作:目标必须落在模块目录之内、文件名必须是单层名字、
// 扩展名必须属于该模块(否则写进去也列不出来,等于丢文件)。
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

	"github.com/deminzhang/light-web/internal/config"
	"github.com/deminzhang/light-web/internal/library"
)

// formMemory 是 multipart 表单在内存里的上限,超出部分由标准库落到系统临时文件;
// 上传的文件始终流式写盘,不整块进内存。
const formMemory = 32 << 20

// allowWrite 检查配置是否允许写操作。
func (s *site) allowWrite(w http.ResponseWriter) bool {
	if s.srv.cfg.DisableWrite {
		http.Error(w, "403 写操作已关闭(disable_write)", http.StatusForbidden)
		return false
	}
	return true
}

// writeBack 写操作结束后回到模块列表页,并把结果提示挂在查询串上;
// dir 决定列表回来时停在哪个文件夹(对应列表页顶部的文件夹筛选)。
func (s *site) writeBack(w http.ResponseWriter, r *http.Request, m config.Module, dir, msg string, failed bool) {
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

// upload 把 multipart 表单里的文件写进 dir 指定的子目录(留空 = 模块根目录)。
// 先整批校验再落盘:任何一个文件不合格就全批拒绝,不会留下半截结果。
func (s *site) upload(m config.Module) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.allowWrite(w) {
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
		root := filepath.Join(s.root, m.Dir)
		dirClean, dirFull, ok := targetDir(root, raw, true)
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
		library.Invalidate(root, m)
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
		if !s.allowWrite(w) {
			return
		}
		root := filepath.Join(s.root, m.Dir)
		rel := r.FormValue("rel")
		src, ok := library.Resolve(root, rel)
		if !ok {
			http.Error(w, "400 路径不合法", http.StatusBadRequest)
			return
		}
		info, err := os.Stat(src)
		if err != nil || info.IsDir() {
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
		if err := os.Rename(src, dst); err != nil {
			s.writeBack(w, r, m, dirClean, "重命名失败:"+err.Error(), true)
			return
		}
		library.Invalidate(root, m)
		log.Printf("重命名 %s → %s", src, dst)
		s.writeBack(w, r, m, dirClean, "已重命名为 "+name, false)
	}
}

// move 把文件挪到本模块的另一个子文件夹(留空 = 模块根目录),文件夹不存在就建。
func (s *site) move(m config.Module) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.allowWrite(w) {
			return
		}
		root := filepath.Join(s.root, m.Dir)
		rel := r.FormValue("rel")
		src, ok := library.Resolve(root, rel)
		if !ok {
			http.Error(w, "400 路径不合法", http.StatusBadRequest)
			return
		}
		info, err := os.Stat(src)
		if err != nil || info.IsDir() {
			http.Error(w, "404 文件不存在", http.StatusNotFound)
			return
		}
		dirClean, dirFull, ok := targetDir(root, r.FormValue("dir"), true)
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
		if err := os.Rename(src, dst); err != nil {
			s.writeBack(w, r, m, dirClean, "移动失败:"+err.Error(), true)
			return
		}
		library.Invalidate(root, m)
		log.Printf("移动 %s → %s", src, dst)
		s.writeBack(w, r, m, dirClean,
			fmt.Sprintf("已把 %s 移动到 %s", name, dirLabel(dirClean)), false)
	}
}
