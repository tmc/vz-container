//go:build linux

package ext4

import (
	"os"
	"syscall"
	"time"
)

func atimeOf(st *syscall.Stat_t, fi os.FileInfo) time.Time {
	if st == nil {
		return fi.ModTime()
	}
	return time.Unix(st.Atim.Unix())
}
