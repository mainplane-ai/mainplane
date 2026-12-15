//go:build !windows

package mesh

import (
	"os"
	"syscall"
)

func chown(f string, fi os.FileInfo) error {
	st := fi.Sys().(*syscall.Stat_t)
	return os.Chown(f, int(st.Uid), int(st.Gid))
}
