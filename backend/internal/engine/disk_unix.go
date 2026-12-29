//go:build unix

package engine

import (
	"path/filepath"
	"syscall"
)

func availableDiskBytes(targetPath string) (uint64, error) {
	dir := targetPath
	if dir == "" || dir == ":memory:" {
		return 0, nil
	}
	dir = filepath.Dir(dir)
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, err
	}
	if st.Bsize <= 0 {
		return 0, nil
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}
