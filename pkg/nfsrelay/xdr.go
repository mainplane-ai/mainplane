package nfsrelay

import (
	"bytes"
	"encoding/binary"
	"math"
	"math/bits"
)

var be = binary.BigEndian

// rd reads XDR. A read past the end returns zeros and sets bad.
type rd struct {
	b   []byte
	bad bool
}

func (r *rd) take(n int) []byte {
	if n < 0 || n > len(r.b) {
		r.bad, r.b = true, nil
		return make([]byte, min(max(n, 0), 64))
	}
	v := r.b[:n]
	r.b = r.b[n:]
	return v
}
func (r *rd) u32() uint32 { return be.Uint32(r.take(4)) }
func (r *rd) u64() uint64 { return be.Uint64(r.take(8)) }
func (r *rd) opaque() []byte {
	n := int(r.u32())
	v := r.take(n)
	r.take((4 - n%4) % 4)
	return v
}

func (r *rd) bitmap() (m uint64) {
	n := r.u32()
	for i := uint32(0); i < n && !r.bad; i++ {
		w := uint64(r.u32())
		if i < 2 {
			m |= w << (32 * i)
		} else if w != 0 {
			r.bad = true
		}
	}
	return
}

func p32(b []byte, v uint32) []byte { return be.AppendUint32(b, v) }
func p64(b []byte, v uint64) []byte { return be.AppendUint64(b, v) }
func popaque(b, v []byte) []byte {
	b = append(p32(b, uint32(len(v))), v...)
	return append(b, make([]byte, (4-len(v)%4)%4)...)
}
func pbitmap(b []byte, m uint64) []byte { return p32(p32(p32(b, 2), uint32(m)), uint32(m>>32)) }

// Attribute numbers of NFSv4.0 (RFC 7530 5.6, 5.7).
const (
	aType, aChange, aSize, aReadError, aHandle = 1, 3, 4, 11, 19
	aFileID, aMode, aNumLinks, aOwner, aGroup  = 20, 33, 35, 36, 37
	aSpaceFree, aTimeMetadata, aTimeModify     = 43, 52, 53
)

// unread is fs_locations, which parseAttrs does not read and the relay does not ask for.
const unread = 1 << 24

// attrs are a file's attributes as the server wrote them.
type attrs struct {
	have uint64 // what the server returned
	b    []byte
	at   [56][2]uint16 // where in b each one is
}

func parseAttrs(r *rd) *attrs {
	a := &attrs{have: r.bitmap(), b: r.opaque()}
	v := rd{b: a.b}
	if len(a.b) > math.MaxUint16 {
		r.bad = true
		return &attrs{}
	}
	for m := a.have; m != 0; m &= m - 1 {
		i := bits.TrailingZeros64(m)
		start := len(a.b) - len(v.b)
		switch i {
		case 1, 2, 5, 6, 7, 9, 10, 11, 13, 14, 15, 16, 17, 18, 25, 26, 28, 29, 33, 34, 35, 46:
			v.take(4)
		case 3, 4, 20, 21, 22, 23, 27, 30, 31, 38, 39, 40, 41, 42, 43, 44, 45, 55:
			v.take(8)
		case 0:
			v.take(4 * int(v.u32()))
		case 12: // ACL
			for n := v.u32(); n > 0 && !v.bad; n-- {
				v.take(12)
				v.opaque()
			}
		case 8:
			v.take(16)
		case 47, 49, 50, 51, 52, 53:
			v.take(12)
		case 19, 36, 37:
			v.opaque()
		default:
			r.bad = true
			return &attrs{}
		}
		if v.bad {
			r.bad = true
			return &attrs{}
		}
		a.at[i] = [2]uint16{uint16(start), uint16(len(a.b) - len(v.b))}
	}
	a.b = bytes.Clone(a.b) // not the whole reply it is in
	return a
}

// raw is attribute i, or nil.
func (a *attrs) raw(i int) []byte {
	if a.have>>i&1 == 1 {
		return a.b[a.at[i][0]:a.at[i][1]]
	}
	return nil
}

func (a *attrs) fh() string {
	r := rd{b: a.raw(aHandle)}
	return string(r.opaque())
}

// change is the change attribute. ok is false when the server gave none.
func (a *attrs) change() (c uint64, ok bool) {
	b := a.raw(aChange)
	if b == nil {
		return 0, false
	}
	return be.Uint64(b), true
}

// put appends those of the attributes want that the server returned.
func (a *attrs) put(b []byte, want uint64) []byte {
	m := want & a.have
	b = pbitmap(b, m)
	at := len(b)
	b = p32(b, 0)
	for ; m != 0; m &= m - 1 {
		b = append(b, a.raw(bits.TrailingZeros64(m))...)
	}
	be.PutUint32(b[at:], uint32(len(b)-at-4))
	return b
}
