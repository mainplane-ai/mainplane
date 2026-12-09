package worker

import (
	"bytes"
	"encoding/binary"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

// knfsd has no named attributes, so a Mac keeps a file's extended
// attributes in an AppleDouble ._ file beside it, and each one costs a Mac
// listing of its folder 10-40 round trips. Most hold only what macOS stamps
// on a file by itself, which nothing on a drive needs. The server removes
// these junk files once they have been quiet a minute. A ._ file with
// anything else stays: a resource fork, Finder info, or another attribute,
// such as a tag. So does ._., which holds a folder's own attributes and, at
// a drive's root, its icon.
var junkXattrs = [][]byte{
	[]byte("com.apple.quarantine"),
	[]byte("com.apple.lastuseddate#PS"),
	[]byte("com.apple.provenance"),
	[]byte("com.apple.macl"),
}

const (
	junkEvery = time.Minute
	junkQuiet = time.Minute
	junkMax   = 64 << 10 // a Mac writes 4096 bytes; more is a real resource fork or attribute
)

// blankFork is the resource fork macOS writes into every ._ file: a
// header, a note, and an empty map.
var blankFork = func() []byte {
	b := make([]byte, 286)
	head := []byte{0, 0, 1, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0x1e}
	copy(b, head)
	copy(b[16:], "This resource fork intentionally left blank   ")
	copy(b[256:], head)
	copy(b[280:], []byte{0, 0x1c, 0, 0x1e, 0xff, 0xff})
	return b
}()

var (
	sweeping atomic.Bool
	swept    time.Time // reconcile's alone
)

// sweepJunk removes junk ._ files from the drives this machine serves, at
// most once each junkEvery, apart from reconcile, so a big drive does not
// hold up the mounts.
func sweepJunk(have []Drive) {
	if time.Since(swept) < junkEvery || !sweeping.CompareAndSwap(false, true) {
		return
	}
	swept = time.Now()
	go func() {
		defer sweeping.Store(false)
		for _, d := range have {
			if d.State != Serving || d.Name == Sessions {
				continue
			}
			_ = filepath.WalkDir(d.Path, func(p string, e fs.DirEntry, err error) error {
				if err == nil && e.Type().IsRegular() && strings.HasPrefix(e.Name(), "._") && e.Name() != "._." {
					removeJunk(p)
				}
				return nil
			})
		}
	}()
}

// removeJunk removes the ._ file at p if it is junk and quiet. It reads it
// first, which recalls no Mac's read delegation. Then a write open does,
// so a Mac drops its cached copy before the file goes. A Mac that writes
// the file, locks it, or still holds a delegation keeps it until a later
// sweep.
func removeJunk(p string) {
	var st, now unix.Stat_t
	if unix.Lstat(p, &st) != nil || st.Size > junkMax || time.Since(time.Unix(st.Ctim.Unix())) < junkQuiet {
		return
	}
	r, err := os.OpenFile(p, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return
	}
	b := make([]byte, junkMax+1)
	n, _ := r.ReadAt(b, 0)
	_ = r.Close()
	if !junk(b[:n]) {
		return
	}
	f, err := os.OpenFile(p, os.O_RDWR|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	lk := unix.Flock_t{Type: unix.F_WRLCK}
	if unix.FcntlFlock(f.Fd(), unix.F_OFD_SETLK, &lk) != nil || unix.Fstat(int(f.Fd()), &now) != nil || now.Ino != st.Ino || now.Ctim != st.Ctim {
		return
	}
	if unix.Lstat(p, &now) == nil && now.Ino == st.Ino && os.Remove(p) == nil {
		log.Printf("drives: removed junk %s", p)
	}
}

// junk says whether b, an AppleDouble file as macOS writes one, holds only
// junkXattrs: no resource fork but blankFork, Finder info of
// zeros, and no other entry.
func junk(b []byte) bool {
	be := binary.BigEndian
	if len(b) < 26 || be.Uint32(b) != 0x00051607 || be.Uint32(b[4:]) != 0x00020000 {
		return false
	}
	n := int(be.Uint16(b[24:]))
	if 26+12*n > len(b) {
		return false
	}
	for i := range n {
		e := b[26+12*i:]
		id, off, size := be.Uint32(e), int(be.Uint32(e[4:])), int(be.Uint32(e[8:]))
		if off+size > len(b) {
			return false
		}
		v := b[off : off+size]
		switch id {
		case 2: // resource fork
			if size != 0 && !bytes.Equal(v, blankFork) {
				return false
			}
		case 9: // Finder info, then the attributes
			if size < 32 || slices.ContainsFunc(v[:32], func(c byte) bool { return c != 0 }) || !onlyJunk(v) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// onlyJunk says whether the attributes after Finder info v are junkXattrs
// alone: a header "ATTR" after 2 bytes of padding, its count at 34, then
// entries of offset, length, flags, a name length and a name, each padded
// to 4 bytes.
func onlyJunk(v []byte) bool {
	if len(v) <= 34 {
		return true
	}
	h := v[34:]
	if len(h) < 36 || string(h[:4]) != "ATTR" {
		return false
	}
	e := h[36:]
	for range binary.BigEndian.Uint16(h[34:]) {
		if len(e) < 11 || len(e) < 11+int(e[10]) {
			return false
		}
		name := bytes.TrimRight(e[11:11+int(e[10])], "\x00")
		if !slices.ContainsFunc(junkXattrs, func(x []byte) bool { return bytes.Equal(x, name) }) {
			return false
		}
		e = e[min(len(e), (11+int(e[10])+3)&^3):]
	}
	return true
}
