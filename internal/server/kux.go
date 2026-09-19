// 优酷客户端的 kux 下载容器:开头是 KDK,后面挂着一串各自的 FLV 分片 —— 每片自带 FLV 头、
// 时间戳都从 0 起,拼成一条完整的视频。ffmpeg 既认不出这个容器,顺着读也只认第一片
// (第二片的头会让它把时间戳倒回去),所以这里先认出容器、按 FLV 的标签链把分片切进缓存:
// 抽帧只用第一片(取点都在片头几秒内),转码用 concat 播放列表把全部分片接成一整段。
package server

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	kuxMagic   = "KDK\x00" // 容器头的四个字节
	kuxDir     = "kux"     // 缓存根下的子目录,与转码产物目录平级
	kuxChunk   = 4 << 20   // 扫分片时的读块大小
	kuxFlvHead = 13        // FLV 头(9 字节)+ 首个 PrevTagSize(4 字节)
	kuxTagHead = 11        // FLV 标签头
)

// kuxSig 是 FLV 头的开头:版本 1 紧跟其后,后面还要对头部长度与首个 PrevTagSize。
var kuxSig = []byte("FLV\x01")

// kuxPart 是容器里的一片 FLV:在源文件里的位置、长度与时长(秒)。
type kuxPart struct {
	off  int64
	size int64
	dur  float64
}

// isKux 按文件头认容器:扩展名可以随便改,这四个字节不会变。
func isKux(src string) bool {
	f, err := os.Open(src)
	if err != nil {
		return false
	}
	defer f.Close()
	var magic [len(kuxMagic)]byte
	if _, err := f.ReadAt(magic[:], 0); err != nil {
		return false
	}
	return string(magic[:]) == kuxMagic
}

// kuxParts 扫出容器里的 FLV 分片,按在文件里的先后顺序返回。
// 分片之间隔着给对齐留的空洞,所以只能靠 FLV 头 + 标签链来找,不能按固定步长跳。
func kuxParts(src string) ([]kuxPart, error) {
	f, err := os.Open(src)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := st.Size()
	var magic [len(kuxMagic)]byte
	if _, err := f.ReadAt(magic[:], 0); err != nil || string(magic[:]) != kuxMagic {
		return nil, fmt.Errorf("不是 kux 容器(文件头不是 KDK)")
	}

	var parts []kuxPart
	buf := make([]byte, kuxChunk)
	for pos := int64(0); pos+kuxFlvHead <= size; {
		n, _ := f.ReadAt(buf, pos)
		if n < len(kuxSig) {
			break
		}
		i := bytes.Index(buf[:n], kuxSig)
		if i < 0 {
			pos += int64(n) - int64(len(kuxSig)) + 1 // 留几个字节,别把跨块的 FLV 头切断
			continue
		}
		off := pos + int64(i)
		end, dur := kuxPartEnd(f, off, size)
		if end-off < kuxFlvHead+kuxTagHead+4 {
			pos = off + 1 // 头都没走通:码流里凑巧出现的 "FLV",接着往后找
			continue
		}
		parts = append(parts, kuxPart{off: off, size: end - off, dur: dur})
		pos = end
	}
	if len(parts) == 0 {
		return nil, fmt.Errorf("kux 容器里没扫到 FLV 分片(共 %d 字节)", size)
	}
	return parts, nil
}

// kuxPartEnd 从 off 处的 FLV 头顺着标签链走到这一片的末尾,返回结束位置与时长(秒);
// 头不合法时返回 off。每一步都拿 PrevTagSize 回验一次:链能对上,才认这是真分片
// 而不是码流里碰巧的四个字节。最后看到的标签时间戳就是这一片的时长 —— 转码进度要靠它
// (concat 输入报不出总时长,只给一个 N/A)。
func kuxPartEnd(f *os.File, off, limit int64) (int64, float64) {
	var head [kuxFlvHead]byte
	if _, err := f.ReadAt(head[:], off); err != nil {
		return off, 0
	}
	if string(head[:3]) != "FLV" || head[3] != 1 || be32(head[5:9]) != 9 || be32(head[9:13]) != 0 {
		return off, 0
	}
	var last int64 // 末尾标签的毫秒时间戳
	p := off + kuxFlvHead
	for p+kuxTagHead <= limit {
		var tag [kuxTagHead]byte
		if _, err := f.ReadAt(tag[:], p); err != nil {
			break
		}
		if tag[0] != 8 && tag[0] != 9 && tag[0] != 18 { // 只认音频 / 视频 / 脚本标签
			break
		}
		if tag[8] != 0 || tag[9] != 0 || tag[10] != 0 { // 流号必须是 0
			break
		}
		size := int64(tag[1])<<16 | int64(tag[2])<<8 | int64(tag[3])
		if ts := int64(tag[4])<<16 | int64(tag[5])<<8 | int64(tag[6]) | int64(tag[7])<<24; ts > last {
			last = ts
		}
		next := p + kuxTagHead + size
		if next > limit {
			return off, 0 // 标签声明的长度超出文件,这一片根本不成链
		}
		if next+4 > limit {
			return next, float64(last) / 1000 // 到文件末尾了:最后一片就收在这儿
		}
		var prev [4]byte
		if _, err := f.ReadAt(prev[:], next); err != nil {
			break
		}
		if be32(prev[:]) != uint32(size+kuxTagHead) {
			break
		}
		p = next + 4
	}
	return p, float64(last) / 1000
}

// be32 读一个大端 uint32。
func be32(b []byte) uint32 {
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

// kuxSplit 保证 src 的分片都切在缓存里,返回分片表与它们在缓存里的路径(两边同一个顺序)。
// 同一个文件的并发请求(图墙几格一起进视口、抽帧与转码撞上)只切一次,后来的等它出结果;
// 领先的那个失败时,等的人按磁盘上齐不齐来判断 —— 与预览帧那套是同一个路子。
func (t *transcoder) kuxSplit(privacy bool, key, src string) ([]kuxPart, []string, error) {
	parts, err := kuxParts(src)
	if err != nil {
		return nil, nil, err
	}
	wait, lead := t.kJobs.claim(key)
	if lead {
		defer t.kJobs.release(key, wait)
		for i, p := range parts {
			dst := t.kuxPartPath(privacy, key, i)
			if kuxPartOK(dst, p.size) {
				continue
			}
			if err := kuxCopy(src, dst, p.off, p.size); err != nil {
				return nil, nil, err
			}
		}
	} else {
		<-wait
	}

	paths := make([]string, len(parts))
	for i, p := range parts {
		paths[i] = t.kuxPartPath(privacy, key, i)
		if !kuxPartOK(paths[i], p.size) {
			return nil, nil, fmt.Errorf("kux 分片没切全:%s", paths[i])
		}
	}
	return parts, paths, nil
}

// kuxList 切出全部分片并写好 concat 播放列表,返回列表路径与整段的时长(秒)。
func (t *transcoder) kuxList(privacy bool, key, src string) (string, float64, error) {
	parts, paths, err := t.kuxSplit(privacy, key, src)
	if err != nil {
		return "", 0, err
	}
	var b strings.Builder
	total := 0.0
	for i, p := range paths {
		// 单引号里再出现单引号要按 ffmpeg 的规矩转义;路径本身是我们自己拼的,只防缓存根里带引号
		b.WriteString("file '" + strings.ReplaceAll(filepath.ToSlash(p), "'", `'\''`) + "'\n")
		total += parts[i].dur
	}
	list := filepath.Join(t.kuxDirPath(privacy, key), "list.txt")
	tmp := list + ".part"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o644); err != nil {
		return "", 0, err
	}
	_ = os.Remove(list) // Windows 上 rename 不覆盖已存在的文件
	if err := os.Rename(tmp, list); err != nil {
		return "", 0, err
	}
	return list, total, nil
}

// kuxDirPath 是某个 kux 分片的落点:与转码产物平级,同一个 key 一个子目录。
func (t *transcoder) kuxDirPath(privacy bool, key string) string {
	return filepath.Join(t.cacheDir(privacy), kuxDir, key)
}

// kuxPartPath 是第 i 片的落点。
func (t *transcoder) kuxPartPath(privacy bool, key string, i int) string {
	return filepath.Join(t.kuxDirPath(privacy, key), fmt.Sprintf("part%05d.flv", i))
}

// kuxPartOK 判断切好的分片能不能直接用:大小对得上才算切全。
func kuxPartOK(path string, size int64) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir() && st.Size() == size
}

// kuxCopy 把源文件 [off, off+size) 原样抄到 dst:先写 .part 再改名,免得半截分片被 ffmpeg 取走。
func kuxCopy(src, dst string, off, size int64) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".part"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, io.NewSectionReader(in, off, size)); err != nil {
		out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	_ = os.Remove(dst) // Windows 上 rename 不覆盖已存在的文件
	return os.Rename(tmp, dst)
}
