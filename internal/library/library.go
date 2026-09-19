// Package library 负责把一个模块目录下的文件列出来:递归扫描、带 TTL 的缓存、
// 自然序排序,以及把 URL 里的相对路径安全地解析成磁盘路径。
package library

import (
	"io/fs"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/deminzhang/light-web/internal/config"
)

// Entry 是模块目录下的一个文件。
type Entry struct {
	Rel  string    // 相对模块目录的路径,始终用 / 分隔
	Name string    // 文件名
	Dir  string    // 所在子目录(相对模块目录,/ 分隔,顶层为空)
	Size int64     // 字节数
	Mod  time.Time // 修改时间
}

// Skip 名单:临时文件、系统文件、隐藏项。
var skipNames = map[string]bool{
	"thumbs.db":   true,
	"desktop.ini": true,
}

var skipExts = map[string]bool{
	".tmp":        true,
	".part":       true,
	".crdownload": true,
}

type cached struct {
	entries []Entry
	exp     time.Time
}

var (
	mu    sync.Mutex
	cache = map[string]cached{}
)

// cacheKey 是扫描缓存的键:一个资源根下的一个模块。
func cacheKey(base string, mod config.Module) string { return base + "\x00" + mod.Kind }

// Invalidate 丢掉某个模块的扫描缓存;上传 / 重命名 / 移动 / 删除之后调用,
// 列表页立刻能看到变化,不用等 ScanCacheTTL 过期。
func Invalidate(base string, mod config.Module) {
	mu.Lock()
	delete(cache, cacheKey(base, mod))
	mu.Unlock()
}

// Scan 列出 base 下 mod 收录的所有文件;结果按 TTL 缓存,免得每次请求都重新遍历。
func Scan(base string, mod config.Module, ttl time.Duration) []Entry {
	key := cacheKey(base, mod)
	now := time.Now()
	mu.Lock()
	if c, ok := cache[key]; ok && now.Before(c.exp) {
		entries := c.entries
		mu.Unlock()
		return entries
	}
	mu.Unlock()

	entries := walk(base, mod)

	mu.Lock()
	cache[key] = cached{entries: entries, exp: now.Add(ttl)}
	mu.Unlock()
	return entries
}

func walk(base string, mod config.Module) []Entry {
	out := make([]Entry, 0, 64)
	_ = filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // 读不了的目录直接跳过,不影响其它文件
		}
		name := d.Name()
		if d.IsDir() {
			if p == base {
				return nil
			}
			if skipDir(name) {
				return fs.SkipDir
			}
			return nil
		}
		if skipFile(name) || !mod.HasExt(filepath.Ext(name)) {
			return nil
		}
		rel, err := filepath.Rel(base, p)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		// 先统一成 / 分隔,path.Dir 才认得 Windows 的层级。
		rel = filepath.ToSlash(rel)
		dir := path.Dir(rel)
		if dir == "." {
			dir = ""
		}
		out = append(out, Entry{
			Rel:  rel,
			Name: name,
			Dir:  dir,
			Size: info.Size(),
			Mod:  info.ModTime(),
		})
		return nil
	})
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return NaturalLess(out[i].Dir, out[j].Dir)
		}
		return NaturalLess(out[i].Name, out[j].Name)
	})
	return out
}

// Sort 按目录与文件名自然序排列(合并多个资源根的条目后用)。
func Sort(entries []Entry) {
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Dir != entries[j].Dir {
			return NaturalLess(entries[i].Dir, entries[j].Dir)
		}
		return NaturalLess(entries[i].Name, entries[j].Name)
	})
}

// SortNames 按自然序排列一组相对路径(合并多个资源根的目录列表后用)。
func SortNames(names []string) {
	sort.Slice(names, func(i, j int) bool { return NaturalLess(names[i], names[j]) })
}

// Prefix 给一批条目套上资源根的 URL 前缀(附加资源根用),返回新切片:
// Scan 的缓存里那份不能被就地改掉,前缀只改 Rel 与 Dir。
func Prefix(entries []Entry, prefix string) []Entry {
	if prefix == "" {
		return entries
	}
	out := make([]Entry, len(entries))
	for i, e := range entries {
		e.Rel = prefix + "/" + e.Rel
		if e.Dir == "" {
			e.Dir = prefix
		} else {
			e.Dir = prefix + "/" + e.Dir
		}
		out[i] = e
	}
	return out
}

func skipDir(name string) bool {
	return name == "" || name[0] == '.' || name[0] == '$' || skipNames[strings.ToLower(name)]
}

func skipFile(name string) bool {
	if name == "" || name[0] == '.' || name[0] == '$' {
		return true
	}
	if strings.HasPrefix(name, "~$") { // Office 的锁文件
		return true
	}
	return skipExts[strings.ToLower(filepath.Ext(name))] || skipNames[strings.ToLower(name)]
}

// Folders 返回列表里出现过的子目录(自然序),供页面做文件夹筛选。
func Folders(entries []Entry) []string {
	seen := map[string]bool{}
	out := make([]string, 0, 8)
	for _, e := range entries {
		if e.Dir != "" && !seen[e.Dir] {
			seen[e.Dir] = true
			out = append(out, e.Dir)
		}
	}
	sort.Slice(out, func(i, j int) bool { return NaturalLess(out[i], out[j]) })
	return out
}

// Subdirs 列出 base 下真实存在的子目录(相对路径,/ 分隔,自然序),
// 供上传目标与移动目标用:空目录也能选到,不像 Folders 只看有文件的目录。
func Subdirs(base string) []string {
	out := make([]string, 0, 16)
	_ = filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() || p == base {
			return nil
		}
		if skipDir(d.Name()) {
			return fs.SkipDir
		}
		rel, err := filepath.Rel(base, p)
		if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			return fs.SkipDir
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	SortNames(out)
	return out
}

// Resolve 把 URL 里的相对路径 rel 解析到 base 之下,越界或含非法字符时返回 false。
func Resolve(base, rel string) (string, bool) {
	rel = strings.ReplaceAll(rel, `\`, "/")
	if rel == "" || strings.ContainsRune(rel, 0) || strings.Contains(rel, ":") {
		return "", false
	}
	for _, seg := range strings.Split(rel, "/") {
		if seg == ".." { // 上级目录段一律拒绝,不做静默回退
			return "", false
		}
	}
	clean := strings.TrimPrefix(path.Clean("/"+rel), "/")
	if clean == "" || clean == "." {
		return "", false
	}
	full := filepath.Join(base, filepath.FromSlash(clean))
	back, err := filepath.Rel(base, full)
	if err != nil || back == ".." || strings.HasPrefix(back, ".."+string(filepath.Separator)) {
		return "", false
	}
	return full, true
}

// NaturalLess 按自然序比较:数字段按数值比,这样 "第2章" 排在 "第10章" 前面。
func NaturalLess(a, b string) bool {
	ar, br := []rune(a), []rune(b)
	i, j := 0, 0
	for i < len(ar) && j < len(br) {
		if unicode.IsDigit(ar[i]) && unicode.IsDigit(br[j]) {
			si, sj := i, j
			for i < len(ar) && unicode.IsDigit(ar[i]) {
				i++
			}
			for j < len(br) && unicode.IsDigit(br[j]) {
				j++
			}
			na := strings.TrimLeft(string(ar[si:i]), "0")
			nb := strings.TrimLeft(string(br[sj:j]), "0")
			if len(na) != len(nb) {
				return len(na) < len(nb)
			}
			if na != nb {
				return na < nb
			}
			continue
		}
		la, lb := unicode.ToLower(ar[i]), unicode.ToLower(br[j])
		if la != lb {
			return la < lb
		}
		i++
		j++
	}
	return len(ar)-i < len(br)-j
}
