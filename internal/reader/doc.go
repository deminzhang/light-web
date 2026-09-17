package reader

import (
	"errors"
	"os"
	"sync"
)

// ErrNoWord 表示本机没有可用的 Word,无法把 .doc 转成文本。
// 调用方可用 errors.Is(err, ErrNoWord) 判断并改成降级提示。
var ErrNoWord = errors.New("本机没有可用的 Word")

// docCacheCap 是 .doc 正文缓存的最大条目数。
const docCacheCap = 16

// docCacheKey 用路径 + 大小 + 修改时间标识一份 .doc:文件一改动,键就变,旧文本自然失效。
type docCacheKey struct {
	path  string
	size  int64
	mtime int64
}

// docCache 缓存已解码的 .doc 正文,超过容量时淘汰最早插入的一条。
var docCache = struct {
	sync.Mutex
	text  map[docCacheKey]string
	order []docCacheKey
}{text: make(map[docCacheKey]string, docCacheCap)}

// DocText 读取 .doc(Word 97-2003)的正文,返回 UTF-8 文本。
// 依赖本机安装的 Word:Windows 上由 COM 另存为 Unicode 文本再解码;
// 其他平台或本机没有 Word 时返回 ErrNoWord。
func DocText(path string) (string, error) {
	key, cacheable := docCacheKeyOf(path)
	if cacheable {
		if text, ok := docCacheGet(key); ok {
			return text, nil
		}
	}
	raw, err := docText(path)
	if err != nil {
		return "", err
	}
	text := Decode([]byte(raw))
	if cacheable {
		docCachePut(key, text)
	}
	return text, nil
}

// docCacheKeyOf 由文件信息算出缓存键;取不到文件信息时结果不缓存。
func docCacheKeyOf(path string) (docCacheKey, bool) {
	fi, err := os.Stat(path)
	if err != nil {
		return docCacheKey{}, false
	}
	return docCacheKey{path: path, size: fi.Size(), mtime: fi.ModTime().UnixNano()}, true
}

// docCacheGet 读缓存。
func docCacheGet(key docCacheKey) (string, bool) {
	docCache.Lock()
	defer docCache.Unlock()
	text, ok := docCache.text[key]
	return text, ok
}

// docCachePut 写缓存,超过容量时从头淘汰最早插入的条目。
func docCachePut(key docCacheKey, text string) {
	docCache.Lock()
	defer docCache.Unlock()
	if _, ok := docCache.text[key]; ok {
		docCache.text[key] = text
		return
	}
	for len(docCache.order) >= docCacheCap {
		old := docCache.order[0]
		docCache.order = docCache.order[1:]
		delete(docCache.text, old)
	}
	docCache.text[key] = text
	docCache.order = append(docCache.order, key)
}
