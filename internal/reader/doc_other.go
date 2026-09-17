//go:build !windows

package reader

// docText 在非 Windows 平台无法调用 Word,一律按"本机没有 Word"处理。
func docText(_ string) (string, error) {
	return "", ErrNoWord
}
