package mesh

import (
	"net/netip"
	"testing"

	"github.com/tailscale/wireguard-go/tun"
)

// longTUN reads as wireguard-go's Windows TUN does a packet longer than the
// buffer: cut to the buffer, its whole size reported.
type longTUN struct {
	tun.Device
	sizes []int
}

func (d *longTUN) Read(bufs [][]byte, sizes []int, offset int) (int, error) {
	for i, s := range d.sizes {
		b := bufs[i][offset:]
		clear(b)
		b[0] = 0x60
		copy(b[24:40], netip.MustParseAddr("fd7c::1").AsSlice())
		sizes[i] = s
	}
	return len(d.sizes), nil
}

func TestReadDropsLong(t *testing.T) {
	const offset = 16
	fits := func(netip.Addr) bool { return true }
	for _, c := range []struct {
		sizes []int
		want  []int
	}{
		{[]int{2159}, []int{}},
		{[]int{2159, 100}, []int{100}},
		{[]int{100, 2159, 2000}, []int{100, 2000}},
	} {
		f := newFragmenter(&longTUN{sizes: c.sizes}, fits)
		bufs := make([][]byte, len(c.sizes))
		for i := range bufs {
			bufs[i] = make([]byte, 2016)
		}
		sizes := make([]int, len(bufs))
		n, err := f.Read(bufs, sizes, offset)
		if err != nil || n != len(c.want) {
			t.Fatalf("%v: n=%d err=%v, want %d", c.sizes, n, err, len(c.want))
		}
		for i, w := range c.want {
			if sizes[i] != w {
				t.Errorf("%v: sizes[%d]=%d, want %d", c.sizes, i, sizes[i], w)
			}
		}
	}
}
