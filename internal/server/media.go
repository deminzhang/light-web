package server

import (
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/deminzhang/light-web/internal/config"
	"github.com/deminzhang/light-web/internal/library"
)

// mediaTypes 覆盖 mime 库里没有或不准的扩展名(安装包、电子书、冷门视频音频)。
var mediaTypes = map[string]string{
	".apk":  "application/vnd.android.package-archive",
	".apks": "application/vnd.android.package-archive",
	".xapk": "application/vnd.android.package-archive",
	".ipa":  "application/octet-stream",
	".epub": "application/epub+zip",
	".mobi": "application/x-mobipocket-ebook",
	".azw3": "application/vnd.amazon.ebook",
	".chm":  "application/vnd.ms-htmlhelp",
	".mkv":  "video/x-matroska",
	".rmvb": "application/vnd.rn-realmedia-vbr",
	".f4v":  "video/x-f4v",
	".flv":  "video/x-flv",
	".ts":   "video/mp2t",
	".kux":  "application/octet-stream",
	".qmv":  "application/octet-stream",
	".m4a":  "audio/mp4",
	".flac": "audio/flac",
	".opus": "audio/ogg",
	".ape":  "audio/x-ape",
	".wma":  "audio/x-ms-wma",
	".webp": "image/webp",
	".avif": "image/avif",
	".txt":  "text/plain; charset=utf-8",
	".md":   "text/plain; charset=utf-8",
	".csv":  "text/csv; charset=utf-8",
	// 不依赖系统注册表:.pdf 必须能被浏览器内嵌渲染,否则会被当成附件下载
	".pdf": "application/pdf",
	".7z":  "application/x-7z-compressed",
	".rar": "application/vnd.rar",
	".deb": "application/vnd.debian.binary-package",
	".rpm": "application/x-rpm",
	".dmg": "application/x-apple-diskimage",
	".iso": "application/x-iso9660-image",
}

func contentType(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if ct, ok := mediaTypes[ext]; ok {
		return ct
	}
	if ct := mime.TypeByExtension(ext); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

// media 提供模块目录下的文件:http.ServeContent 负责 Range / 条件请求,播放器才能拖进度。
func (s *site) media(m config.Module) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		full, ok := library.Resolve(filepath.Join(s.root, m.Dir), r.PathValue("rel"))
		if !ok {
			http.Error(w, "400 路径不合法", http.StatusBadRequest)
			return
		}
		f, err := os.Open(full)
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
		w.Header().Set("Content-Type", contentType(full))
		if m.Kind == "app" { // 安装包一律当附件下载
			w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(filepath.Base(full)))
		}
		w.Header().Set("Cache-Control", "private, max-age=3600")
		http.ServeContent(w, r, filepath.Base(full), info.ModTime(), f)
	}
}
