package collect

import (
	"os"
	"syscall"
)

func changeTime(fi os.FileInfo) int64 {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return st.Ctimespec.Nano()
	}
	return fi.ModTime().UnixNano()
}
