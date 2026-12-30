package nfsrelay

import (
	"fmt"
	"slices"
	"time"
)

// NFSv4.0 operations (RFC 7530 16).
const (
	opAccess, opClose, opCommit, opCreate, opGetattr, opGetfh = 3, 4, 5, 6, 9, 10
	opLink, opLock, opLocku, opLookup, opOpen, opOpenConfirm  = 11, 12, 14, 15, 18, 20
	opOpenDowngrade, opPutfh, opRead, opReaddir, opReadlink   = 21, 22, 25, 26, 27
	opRemove, opRename, opRenew, opRestorefh, opSavefh        = 28, 29, 30, 31, 32
	opSetattr, opWrite, opReleaseLockowner                    = 34, 38, 39

	noEnt = 2 // the status NFS4ERR_NOENT
)

type op struct {
	code     uint32
	fh, name []byte
	want     uint64
	cookie   uint64 // of READDIR, or the mask of ACCESS
	maxcount uint32
}
type call struct {
	xid       uint32
	cred, tag []byte
	ops       []op
	readonly  bool        // only metadata ops this relay can answer
	barrier   int         // index of the last op that changes, opens or locks something, or -1
	touch     []string    // the file handles it does that to
	gone      [][2]string // folder and name of files it removes or replaces
	opens     bool        // a file by name, and does not create one
	all       bool        // it may touch anything
	bulk      bool        // a large read and nothing else
	raw       []byte
	came      time.Time // from the client
	sent      time.Time
	gave      []state // what the relay's answer to it says
	held      state   // of the file it opened, if the Mac still has another
}

// parse reads a call. One it does not know may touch anything.
func parse(msg []byte) (c *call) {
	c = &call{raw: msg, barrier: -1, all: true}
	b := rd{b: msg}
	c.xid = b.u32()
	if b.u32() != 0 || b.u32() != 2 || b.u32() != 100003 || b.u32() != 4 || b.u32() != 1 {
		return
	}
	start := b.b
	sys := b.u32() == 1 // not Kerberos, whose replies the relay cannot sign
	b.opaque()
	c.cred = start[:len(start)-len(b.b)]
	b.u32()
	b.opaque()
	c.tag = b.opaque()
	minor, n := b.u32(), int(b.u32())
	if !sys || minor != 0 || b.bad {
		return
	}
	readonly, large := true, false
	var cur, saved string
	for i := 0; i < n; i++ {
		o := op{code: b.u32()}
		touch := func(fhs ...string) {
			readonly, c.barrier = false, i
			c.touch = append(c.touch, fhs...)
		}
		switch o.code {
		case opPutfh:
			o.fh = b.opaque()
			cur = string(o.fh)
		case opGetattr:
			o.want = b.bitmap()
		case opLookup:
			o.name = b.opaque()
			cur = "" // unknown here
		case opGetfh:
		case opRestorefh:
			cur = saved
		case opSavefh:
			saved = cur
		case opReaddir:
			o.cookie = b.u64()
			b.take(12)
			o.maxcount = b.u32()
			o.want = b.bitmap()
		case opAccess:
			o.cookie = uint64(b.u32())
		// below: always forwarded. First what changes nothing
		case opReadlink:
			readonly = false
		case opRenew:
			b.u64()
			readonly = false
		case opReleaseLockowner:
			b.u64()
			b.opaque()
			readonly = false
		case opRead:
			b.take(24)
			large = b.u32() >= bulkRead
			readonly = false
		// then what must be seen by every later answer
		case opClose, opOpenConfirm:
			b.take(20)
			touch(cur)
		case opOpenDowngrade:
			b.take(28)
			touch(cur)
		case opLock:
			b.take(24)
			if b.u32() != 0 {
				b.take(32)
				b.opaque()
			} else {
				b.take(20)
			}
			touch(cur)
		case opLocku:
			b.take(40)
			touch(cur)
		case opOpen:
			b.take(20)
			b.opaque()
			if b.u32() != 0 { // it creates
				if b.u32() < 2 {
					b.bitmap()
					b.opaque()
				} else {
					b.take(8)
				}
				touch(cur)
			}
			touch()
			if b.u32() != 0 { // claim other than by name
				return
			}
			c.opens = len(c.touch) == 0
			b.opaque()
			cur = ""
		case opWrite:
			b.take(28)
			b.opaque()
			touch(cur)
		case opCommit:
			b.take(12)
			touch(cur)
		case opSetattr:
			b.take(16)
			b.bitmap()
			b.opaque()
			touch(cur)
		case opCreate:
			switch b.u32() {
			case 5:
				b.opaque()
			case 3, 4:
				b.take(8)
			}
			b.opaque()
			b.bitmap()
			b.opaque()
			touch(cur)
			cur = ""
		case opRemove:
			touch(cur)
			c.gone = append(c.gone, [2]string{cur, string(b.opaque())})
		case opRename:
			touch(saved, cur)
			c.gone = append(c.gone, [2]string{saved, string(b.opaque())}, [2]string{cur, string(b.opaque())})
		case opLink:
			b.opaque()
			touch(saved, cur)
		default:
			return
		}
		if b.bad || slices.Contains(c.touch, "") {
			return
		}
		c.ops = append(c.ops, o)
	}
	c.readonly, c.all, c.bulk = readonly, false, large && c.barrier < 0
	return
}

// learn reads the attributes in the reply to a forwarded call. Those after its
// last change, open or lock count. The macOS client asks for the handle of a
// new file before or with its attributes.
func (c *call) learn(m []byte, got func(fh string, want uint64, a *attrs)) {
	b, _, n := reply(m)
	var cur, saved string
	for i := 0; i < n && i < len(c.ops) && !b.bad; i++ {
		if b.u32() != c.ops[i].code || b.u32() != 0 {
			return
		}
		switch c.ops[i].code {
		case opPutfh:
			cur = string(c.ops[i].fh)
		case opSavefh:
			saved = cur
		case opRestorefh:
			cur = saved
		case opGetattr:
			a := parseAttrs(b)
			if b.bad {
				return
			}
			if cur == "" {
				cur = a.fh()
			}
			if i > c.barrier && cur != "" {
				got(cur, c.ops[i].want, a)
			}
		case opGetfh:
			cur = string(b.opaque())
		case opLookup:
			cur = ""
		case opAccess, opCommit:
			b.take(8)
		case opClose, opLock, opLocku, opOpenConfirm, opOpenDowngrade, opWrite:
			b.take(16)
		case opSetattr:
			b.bitmap()
		case opRemove, opLink:
			b.take(20)
		case opRename:
			b.take(40)
		case opCreate:
			b.take(20)
			b.bitmap()
			cur = ""
		case opOpen:
			b.take(40)
			b.bitmap()
			if b.u32() != 0 { // a delegation, which this server does not give
				return
			}
			cur = ""
		default:
			return
		}
	}
}

func compound(n uint32) []byte { return p32(p32(p32(nil, 0), 0), n) }

// reply opens a reply to a compound: its status and how many results follow.
func reply(m []byte) (b *rd, status uint32, n int) {
	b = &rd{b: m}
	b.take(12)
	b.u32()
	b.opaque()
	if b.u32() != 0 {
		b.bad = true
	}
	status = b.u32()
	b.opaque()
	return b, status, int(b.u32())
}

// result opens a reply that must be all ok.
func result(m []byte) (*rd, error) {
	b, st, _ := reply(m)
	if st != 0 || b.bad {
		return nil, fmt.Errorf("nfs status %d", st)
	}
	return b, nil
}
