package nfsrelay

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"net"
	"testing"
	"time"
)

const wants = 1<<aType | 1<<aChange | 1<<aSize | 1<<aHandle

// file is attributes as a server writes them.
func file(typ uint32, change, size uint64, fh string) []byte {
	v := popaque(p64(p64(p32(nil, typ), change), size), []byte(fh))
	return popaque(pbitmap(nil, wants), v)
}

func callOf(ops int, body []byte) *call {
	m := []byte{0, 0, 0, 7}
	for _, v := range []uint32{0, 2, 100003, 4, 1, 1, 0, 0, 0} {
		m = p32(m, v)
	}
	return parse(append(m, append(compound(uint32(ops)), body...)...))
}

func replyOf(ops int, body []byte) []byte {
	m := []byte{0, 0, 0, 7}
	for _, v := range []uint32{1, 0, 0, 0, 0, 0, 0, uint32(ops)} {
		m = p32(m, v)
	}
	return append(m, body...)
}

func putfh(fh string) []byte { return popaque(p32(nil, opPutfh), []byte(fh)) }
func getattr(fh string) *call {
	return callOf(2, pbitmap(p32(putfh(fh), opGetattr), wants))
}

func attrReply(a []byte) []byte {
	return append(replyOf(2, p32(p32(p32(p32(nil, opPutfh), 0), opGetattr), 0)), a...)
}

// listed is a reply to the relay's read of folder d with files a, b and c.
func listed(change, size uint64) []byte {
	b := append(attrReply(file(2, change, 0, "d")), p32(p32(nil, opReaddir), 0)...)
	b = p64(b, 0)
	for i, n := range []string{"a", "b", "c"} {
		b = append(popaque(p64(p32(b, 1), uint64(i+3)), []byte(n)), file(1, 1, size, "fh-"+n)...)
	}
	return p32(p32(b, 0), 1)
}

func sizeOf(c *cache, fh string) int {
	a := c.attrsOf(fh, wants)
	if a == nil {
		return -1
	}
	return int(be.Uint64(a.raw(aSize)))
}

func check(t *testing.T, what string, got, want int) {
	t.Helper()
	if got != want {
		t.Fatalf("%s: got %d, want %d", what, got, want)
	}
}

func withPage(t *testing.T, size uint64) *cache {
	t.Helper()
	c := newCache()
	if err := c.addPage("d", 0, wants, time.Now(), listed(1, size)); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestAnswersAreTheServersBytes(t *testing.T) {
	c := withPage(t, 5)
	out, n := c.eval(getattr("fh-b"))
	if want := attrReply(file(1, 1, 5, "fh-b")); !bytes.Equal(out, want) {
		t.Fatalf("missing %v\n got %x\nwant %x", n, out, want)
	}
	// a name is found, and one the folder lacks is not
	look := func(name string) []byte {
		out, _ := c.eval(callOf(3, p32(popaque(p32(putfh("d"), opLookup), []byte(name)), opGetfh)))
		return out
	}
	if out := look("c"); !bytes.HasSuffix(out, popaque(nil, []byte("fh-c"))) {
		t.Fatalf("lookup c: %x", out)
	}
	_, st, _ := reply(look("z"))
	check(t, "lookup z", int(st), 2)
}

func TestOldAnswerNeverReplacesNew(t *testing.T) {
	c := newCache()
	old, now := time.Now().Add(-100*time.Millisecond), time.Now()
	_ = c.addPage("d", 0, wants, now, listed(2, 9))
	_ = c.addPage("d", 0, wants, old, listed(1, 5))
	check(t, "size", sizeOf(c, "fh-a"), 9)
}

func TestAge(t *testing.T) {
	c := withPage(t, 5)
	check(t, "young", sizeOf(c, "fh-a"), 5)
	time.Sleep(ttl + 10*time.Millisecond)
	check(t, "old", sizeOf(c, "fh-a"), -1)
}

func TestNamesNeedTheFoldersChange(t *testing.T) {
	c := withPage(t, 5)
	g := getattr("d")
	c.begin(g)
	c.settle(g, attrReply(file(2, 2, 0, "d"))) // someone changed the folder
	if out, n := c.eval(callOf(3, p32(popaque(p32(putfh("d"), opLookup), []byte("a")), opGetfh))); out != nil || n.kind != 'd' {
		t.Fatalf("answered from old names: %x %v", out, n)
	}
}

// A write makes what was asked for before its reply too old, while it is on
// its way and after, and a page asked for before it cannot bring it back.
func TestOwnWrite(t *testing.T) {
	c := withPage(t, 5)
	asked := time.Now()
	w := callOf(2, popaque(append(p32(putfh("fh-a"), opWrite), make([]byte, 28)...), []byte("data")))
	if w.readonly || w.all {
		t.Fatalf("parsed as %+v", w)
	}
	c.begin(w)
	check(t, "in flight", sizeOf(c, "fh-a"), -1)
	check(t, "another file", sizeOf(c, "fh-b"), 5)
	c.settle(w, replyOf(2, append(p32(p32(p32(p32(nil, opPutfh), 0), opWrite), 0), make([]byte, 16)...)))
	_ = c.addPage("d", 0, wants, asked, listed(1, 5))
	check(t, "asked before", sizeOf(c, "fh-a"), -1)
	time.Sleep(time.Millisecond)
	_ = c.addPage("d", 0, wants, time.Now(), listed(1, 9))
	check(t, "asked after", sizeOf(c, "fh-a"), 9)
	if len(c.busy) != 0 {
		t.Fatalf("still busy: %v", c.busy)
	}
}

func TestLostReplySettles(t *testing.T) {
	c := withPage(t, 5)
	rm := callOf(2, popaque(p32(putfh("d"), opRemove), []byte("a")))
	c.begin(rm)
	check(t, "removed file", sizeOf(c, "fh-a"), -1)
	c.settle(rm, nil)
	check(t, "after", sizeOf(c, "fh-a"), -1)
	if len(c.busy) != 0 || c.busyAll != 0 {
		t.Fatalf("still busy: %v %d", c.busy, c.busyAll)
	}
}

func TestUnknownCallFlushes(t *testing.T) {
	c := withPage(t, 5)
	u := callOf(1, p32(nil, 19)) // OPENATTR
	if !u.all || u.readonly {
		t.Fatalf("parsed as %+v", u)
	}
	c.begin(u)
	check(t, "in flight", sizeOf(c, "fh-b"), -1)
	c.settle(u, nil)
	check(t, "after", sizeOf(c, "fh-b"), -1)
}

// Only a walk over different files of a folder is a listing.
func TestScan(t *testing.T) {
	c := withPage(t, 5)
	for range 5 {
		if c.scanned(getattr("fh-a")) {
			t.Fatal("one file asked for again is no listing")
		}
	}
	c.scanned(getattr("fh-b"))
	if !c.scanned(getattr("fh-c")) {
		t.Fatal("three files are")
	}
}

func TestBrokenByPanic(t *testing.T) {
	r := &Relay{broken: make(chan struct{}), c: newCache()}
	r.safe(func() { r.locked(func() { panic("bug") }) })
	<-r.Broken()
	r.locked(func() {})
}

// Whatever arrives, from the client or the server, nothing panics.
func FuzzMessages(f *testing.F) {
	g := getattr("fh-a")
	w := callOf(2, popaque(append(p32(putfh("fh-a"), opWrite), make([]byte, 28)...), []byte("data")))
	for _, c := range []*call{g, w, callOf(3, p32(popaque(p32(putfh("d"), opLookup), []byte("a")), opGetfh))} {
		f.Add(c.raw, attrReply(file(1, 1, 5, "fh-a")))
		f.Add(c.raw, listed(1, 5))
	}
	f.Fuzz(func(t *testing.T, a, b []byte) {
		if len(a) < 4 || len(b) < 4 {
			return
		}
		k := newCache()
		_ = k.addPage("d", 0, wants, time.Now(), listed(1, 5))
		_ = k.addPage("d", 0, wants, time.Now(), b)
		c := parse(a)
		k.begin(c)
		k.settle(c, b)
		if len(k.busy) != 0 || k.busyAll != 0 {
			t.Fatal("still busy")
		}
		if c.readonly {
			k.scanned(c)
			k.eval(c)
		}
	})
}

// A call sent first can be done last: the file does not go back in time.
func TestOlderChange(t *testing.T) {
	c, g := newCache(), getattr("fh-a")
	c.begin(g)
	time.Sleep(time.Millisecond)
	sent := time.Now()
	time.Sleep(time.Millisecond)
	c.settle(g, attrReply(file(1, 2, 9, "fh-a")))
	if err := c.addPage("d", 0, wants, sent, listed(1, 5)); err != nil || sizeOf(c, "fh-a") != 9 {
		t.Error(err, sizeOf(c, "fh-a"))
	}
}

// Of two answers that cross, the one with the higher change wins, whichever
// call went first. A lower one is taken once the kept one is too old, and
// those refused before do not make that later.
func TestCrossedChange(t *testing.T) {
	c, now := newCache(), time.Now()
	put := func(sent time.Time, a []byte) { c.store("d", known{sent, now, wants, parseAttrs(&rd{b: a})}) }
	put(now, file(2, 1, 1, "d"))
	put(now.Add(-time.Second), file(2, 2, 2, "d"))
	check(t, "higher, sent first", int(c.objs["d"].a.raw(aSize)[7]), 2)
	kept := c.objs["d"]
	now = now.Add(time.Millisecond)
	put(now, file(2, 1, 1, "d"))
	if c.objs["d"] != kept {
		t.Fatal("a lower one replaced it or made it younger")
	}
	kept.recv = kept.recv.Add(-slowTTL)
	c.objs["d"] = kept
	put(now, file(2, 1, 1, "d"))
	check(t, "lower, the kept one too old", int(c.objs["d"].a.raw(aSize)[7]), 1)
	// one without a change says nothing of the order
	put(now, popaque(pbitmap(nil, 1<<aType), p32(nil, 2)))
	put(now.Add(-time.Millisecond), file(2, 9, 9, "d"))
	if c.objs["d"].a.raw(aSize) != nil {
		t.Fatal("one sent before replaced it")
	}
}

// A page is on its way for long, and an answer that overtakes it is too old
// before it comes. If both are of one state the page's is taken, with its own
// times: one from before a change of the Mac's own stays unusable.
func TestOvertakenPage(t *testing.T) {
	const wants = wants | 1<<aMode | 1<<aNumLinks | 1<<aOwner | 1<<aGroup | 1<<aTimeMetadata | 1<<aTimeModify
	now := time.Now()
	of := func(size, mtime uint64, mode uint32) *attrs {
		v := popaque(p64(p64(p32(nil, 2), 7), size), []byte("d"))
		v = popaque(popaque(p32(p32(v, mode), 1), []byte("u")), []byte("g"))
		v = p32(p64(p32(p64(v, 1), 0), mtime), 0)
		return parseAttrs(&rd{b: popaque(pbitmap(nil, wants), v)})
	}
	bare := parseAttrs(&rd{b: file(2, 7, 1, "d")})
	page := known{now.Add(-2 * time.Second), now, wants, of(1, 1, 0o755)}
	for _, x := range []struct {
		what  string
		a     *attrs
		age   time.Duration
		taken bool
	}{
		{"one state", of(1, 1, 0o755), time.Second, true},
		{"the kept one still young", of(1, 1, 0o755), 0, false},
		{"another size", of(2, 1, 0o755), time.Second, false},
		{"another time", of(1, 2, 0o755), time.Second, false},
		{"another mode", of(1, 1, 0o700), time.Second, false},
		{"no times to compare", bare, time.Second, false},
	} {
		c := newCache()
		c.store("d", known{now.Add(-x.age - time.Millisecond), now.Add(-x.age), wants, x.a})
		c.store("d", page)
		if got := c.objs["d"] == page; got != x.taken {
			t.Errorf("%s: taken %v", x.what, got)
		}
		if x.taken {
			c.evicted["d"] = now.Add(-time.Second)
			if c.attrsOf("d", wants) != nil {
				t.Error("used after a change of the Mac's own")
			}
		}
	}
}

// A call of no operations goes to the server.
func TestEmptyCall(t *testing.T) {
	if New(nil).answer(callOf(0, nil)) != nil {
		t.Error("answered here")
	}
}

// A small call that asks for a large answer goes to the server.
func TestLargeAnswer(t *testing.T) {
	b := popaque(p32(nil, opPutfh), make([]byte, pageSize/4))
	for range 9 {
		b = p32(b, opGetfh)
	}
	if out, _ := newCache().eval(callOf(10, b)); out != nil {
		t.Error("answered here")
	}
}

// A listing goes on from any of the cookies it gave, to its end.
func TestListing(t *testing.T) {
	c, got, at := withPage(t, 5), "", uint64(0)
	for range 3 {
		b := pbitmap(p32(p32(append(p64(p32(putfh("d"), opReaddir), at), make([]byte, 8)...), 8192), 100), wants)
		out, n := c.eval(callOf(2, b))
		if out == nil {
			t.Fatal("missing", n)
		}
		v, err := result(out)
		if v.take(24); err != nil || v.u32() != 1 {
			t.Fatalf("no entry after %d: %x", at, out)
		}
		at = v.u64()
		got += string(v.opaque())
		parseAttrs(v)
		if more, eof := v.u32(), v.u32() == 1; more != 0 || eof != (at == 5) || v.bad {
			t.Fatalf("after %d: more %d eof %v", at, more, eof)
		}
	}
	if got != "abc" {
		t.Fatal(got)
	}
}

// A listing and a call for one file share a read of the same page. It is no
// answer for the listing if the Mac changed the folder meanwhile, and is not
// used for longer than another.
func TestSharedRead(t *testing.T) {
	reads, reply := make(chan bool, 8), make(chan bool)
	r := New(func([]int) (net.Conn, error) {
		a, b := net.Pipe()
		go func() {
			for m, err := readMsg(b); err == nil; m, err = readMsg(b) {
				reads <- true
				go func() {
					<-reply
					_ = writeMsg(b, append(p32(nil, be.Uint32(m)), listed(1, 5)[4:]...))
				}()
			}
		}()
		return a, nil
	})
	defer r.Close()
	list := func() *call {
		return callOf(2, pbitmap(p32(p32(append(p64(p32(putfh("d"), opReaddir), 0), make([]byte, 8)...), 8192), 8192), wants))
	}
	out := make(chan []byte, 2)
	ask := func(c *call) {
		go func() { out <- r.answer(c) }()
		time.Sleep(20 * time.Millisecond)
	}
	for _, changed := range []bool{false, true} {
		r.locked(func() {
			r.c = withPage(t, 5)
			r.c.objs = map[string]known{}
			r.c.misses["d"] = miss{at: time.Now(), of: "fh-b", n: steps}
		})
		ask(getattr("fh-a"))
		<-reads
		select {
		case a := <-out:
			if a != nil {
				t.Fatal("one file answered")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("one file waits for the folder")
		}
		if changed {
			r.locked(func() { r.c.evicted["d"] = time.Now() })
		}
		ask(list())
		check(t, "reads besides the first", len(reads), 0)
		reply <- true
		if a := <-out; (a == nil) != changed {
			t.Fatalf("changed %v: %x", changed, a)
		}
		check(t, "another read", len(reads), 0)
	}
	r.locked(func() {
		r.c = withPage(t, 5)
		r.c.scan["d"] = time.Now().Add(-walk) // a read as long as this ends just now
	})
	if ask(list()); <-out == nil || !within(r.c.scan["d"], time.Second) {
		t.Fatal("a listing that goes on is not seen as one")
	}
	time.Sleep(ttl + 50*time.Millisecond)
	ask(list())
	select {
	case <-reads:
	case <-time.After(5 * time.Second):
		t.Fatal("not read again when too old")
	}
	reply <- true
	<-out
}

// folder is a server's, of which files come and go. The even ones stay.
type folder struct {
	files  uint64
	change uint64
	here   map[uint64]bool // by place
}

func (d *folder) next(i uint64) uint64 {
	for i < d.files && !d.here[i] {
		i++
	}
	return i
}

// serve lists at most n files from a cookie on. That of a file is the place of
// the next one, as knfsd has it.
func (d *folder) serve(at uint64, n int) []byte {
	b := p64(append(attrReply(file(2, d.change, 0, "d")), p32(p32(nil, opReaddir), 0)...), 0)
	i := d.next(max(at, 3))
	for ; i < d.files && n > 0; n-- {
		after := d.next(i + 1)
		b = append(popaque(p64(p32(b, 1), after), fmt.Append(nil, i)), file(1, 1, 5, fmt.Sprint("fh-", i))...)
		i = after
	}
	if i < d.files {
		return p32(p32(b, 0), 0)
	}
	return p32(p32(b, 0), 1)
}

// piece is the Mac's call for what follows at, answered by the relay if it can,
// with pages of at most most files.
func (d *folder) piece(t *testing.T, c *cache, rnd *rand.Rand, at uint64, most int) (m []byte, relay bool) {
	b := p32(pbitmap(p32(putfh("d"), opGetattr), wants), opReaddir)
	ask := callOf(3, pbitmap(p32(p32(append(p64(b, at), make([]byte, 8)...), 8192), 400), wants))
	m, n := c.eval(ask)
	if m == nil {
		if n, ok := c.better(n, ask, ""); ok {
			if err := c.addPage("d", n.page, wants, time.Now(), d.serve(n.page, most)); err != nil {
				t.Fatal(err)
			}
		}
		if rnd.IntN(4) == 0 {
			c.evicted["d"] = time.Now()
		}
		m, _ = c.eval(ask)
	}
	if m != nil {
		return m, true
	}
	m = d.serve(at, 1+rnd.IntN(6))
	c.begin(ask)
	c.settle(ask, m)
	return m, false
}

// show counts the files in m, the reply for what follows at, and says where it ends.
func show(t *testing.T, m []byte, at uint64, seen map[uint64]int) (end uint64, eof bool) {
	v, err := result(m)
	if err != nil {
		t.Fatal(err)
	}
	v.take(16)
	parseAttrs(v)
	for v.take(16); v.u32() == 1; {
		from, k := at, uint64(0)
		at = v.u64()
		if _, err := fmt.Sscan(string(v.opaque()), &k); err != nil || k < from || k >= at {
			t.Fatalf("%d is not between %d and %d", k, from, at)
		}
		seen[k]++
		parseAttrs(v)
	}
	if eof = v.u32() == 1; v.bad {
		t.Fatal("bad reply")
	}
	return at, eof
}

// A listing whose pieces come from the relay and from the server in turn, while
// files come, go and are closed, has each file that stays exactly once, in
// order, and ends where the server's ends.
func TestMixedListing(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 2))
	d := &folder{files: 60, change: 1, here: map[uint64]bool{}}
	for i := uint64(3); i < d.files; i++ {
		d.here[i] = true
	}
	by := map[bool]int{}
	for round := range 400 {
		c, seen, at := newCache(), map[uint64]int{}, uint64(0)
		for eof := false; !eof; {
			m, relay := d.piece(t, c, rnd, at, []int{60, 20}[round%2])
			by[relay]++
			at, eof = show(t, m, at, seen)
			if rnd.IntN(3) == 0 {
				k := 3 + 2*rnd.Uint64N(d.files/2-1)
				d.here[k] = !d.here[k]
				d.change++
				if rnd.IntN(2) == 0 {
					c.evicted["d"] = time.Now()
				}
			}
			c.evicted[fmt.Sprint("fh-", rnd.Uint64N(d.files))] = time.Now() // the Finder closes one
		}
		for k := uint64(4); k < d.files; k += 2 {
			check(t, fmt.Sprint("round ", round, ", times it showed file ", k), seen[k], 1)
		}
	}
	if min(by[true], by[false]) < 400 {
		t.Fatal("no mix:", by)
	}
}

// Lookups in a folder with very many files soon go to the server.
func TestBigFolder(t *testing.T) {
	pages := uint64(0)
	r := New(func([]int) (net.Conn, error) {
		a, b := net.Pipe()
		go func() {
			for m, err := readMsg(b); err == nil; m, err = readMsg(b) {
				pages++
				out := append(append(p32(nil, be.Uint32(m)), attrReply(file(2, 1, 0, "d"))[4:]...), p32(p32(nil, opReaddir), 0)...)
				out = p64(out, 0)
				for i := range uint64(5000) {
					n := fmt.Sprint(pages, "-", i)
					out = append(popaque(p64(p32(out, 1), pages*5000+i), []byte(n)), file(1, 1, 5, n)...)
				}
				_ = writeMsg(b, p32(p32(out, 0), 0)) // and there are more
			}
		}()
		return a, nil
	})
	defer r.Close()
	d := withPage(t, 5).objs["d"].a
	for i := range steps + 2*bigDir {
		r.locked(func() { r.c.store("d", known{time.Now(), time.Now(), wants, d}) })
		if out := r.answer(callOf(3, p32(popaque(p32(putfh("d"), opLookup), fmt.Append(nil, "none", i)), opGetfh))); out != nil {
			t.Fatal("answered")
		}
		for busy := true; busy; time.Sleep(time.Millisecond) {
			r.locked(func() { busy = len(r.flights) > 0 })
		}
	}
	if pages == 0 || pages > bigDir+2 {
		t.Fatalf("read %d pages", pages)
	}
}

// A page for each file is slower than the file alone.
func TestOrder(t *testing.T) {
	c := newCache()
	hops := func(files, step int) int {
		c.misses["d"] = miss{}
		for i := range files {
			fh := fmt.Sprint(i * step % files)
			c.home[fh] = home{"d", uint64(i * step % files / 100)}
			c.walks("d", fh)
		}
		return c.misses["d"].hops
	}
	check(t, "the server's order", hops(1000, 1), 0)
	check(t, "another", hops(1000, 301), 8)
}

// A fetch is tried once more if its connection ends.
func TestDeadConnection(t *testing.T) {
	dials := 0
	r := New(func([]int) (net.Conn, error) {
		dials++
		a, b := net.Pipe()
		go func() {
			defer func() { _ = b.Close() }()
			if m, err := readMsg(b); err == nil && dials < 3 { // one reply each, then none
				_ = writeMsg(b, m)
				_, _ = readMsg(b)
			}
		}()
		return a, nil
	})
	defer r.Close()
	for i, want := range []int{1, 2, 3} {
		_, err := r.fetch.call(p64(nil, 0), nil)
		if dials != want || (err != nil) != (i == 2) {
			t.Fatalf("call %d: %d dials, %v", i, dials, err)
		}
	}
}

// Large reads have a connection of their own. When it ends with one on its
// way the client's ends too, and one the server ends idle is made again.
func TestBulk(t *testing.T) {
	servers := make(chan net.Conn, 4)
	r := New(func([]int) (net.Conn, error) {
		a, b := net.Pipe()
		servers <- b
		return a, nil
	})
	defer r.Close()
	mac, cl := net.Pipe()
	go r.Serve(cl)
	<-servers
	read := callOf(2, p32(append(p32(putfh("fh-a"), opRead), make([]byte, 24)...), bulkRead)).raw
	for range 2 {
		_ = writeMsg(mac, read)
		b := <-servers
		m, _ := readMsg(b)
		_ = writeMsg(b, replyOf(0, nil))
		if out, err := readMsg(mac); err != nil || !bytes.Equal(m, read) || !bytes.Equal(out, replyOf(0, nil)) {
			t.Fatalf("%x %x %v", m, out, err)
		}
		_ = b.Close()
		time.Sleep(20 * time.Millisecond)
	}
	_ = writeMsg(mac, read)
	b := <-servers
	_, _ = readMsg(b)
	_ = b.Close()
	if _, err := readMsg(mac); err == nil {
		t.Fatal("still open")
	}
}

// The free space of a folder is answered for as long as any answer. Its
// attributes alone are not, when the Mac lists nothing.
func TestFreeSpace(t *testing.T) {
	r := New(nil)
	defer r.Close()
	want := uint64(wants | 1<<aSpaceFree)
	ask := func(want uint64) *call { return callOf(2, pbitmap(p32(putfh("d"), opGetattr), want)) }
	reply := attrReply(popaque(pbitmap(nil, want), p64(popaque(p64(p64(p32(nil, 2), 1), 0), []byte("d")), 1000)))
	c := ask(want)
	r.locked(func() { r.c.begin(c); r.c.settle(c, reply) })
	if out := r.answer(ask(want)); !bytes.Equal(out, reply) {
		t.Fatalf("got %x", out)
	}
	if r.answer(ask(wants)) != nil {
		t.Fatal("answered without the free space")
	}
	time.Sleep(ttl + 10*time.Millisecond)
	if r.answer(ask(want)) != nil {
		t.Fatal("answered from an old one")
	}
}

func attrsOf(change, size uint64) *attrs { return parseAttrs(&rd{b: file(1, change, size, "fh-a")}) }

// opening is a Mac that opens fh-a through r, whose server says it has change
// and size 9. The replies the Mac gets come on got. The server calls came
// before it answers.
func opening(t *testing.T, create uint32, came func(*Relay)) (r *Relay, mac net.Conn, got chan uint32) {
	t.Helper()
	b := p32(append(p32(putfh("d"), opOpen), make([]byte, 20)...), 0) // seqid, access, deny, client, owner
	if b = p32(b, create); create != 0 {
		b = p32(pbitmap(p32(b, 0), 0), 0) // unchecked, no attributes
	}
	b = pbitmap(p32(popaque(p32(b, 0), []byte("a")), opGetattr), wants)
	open := callOf(3, b)
	if open.all || open.opens != (create == 0) {
		t.Fatalf("parsed as %+v", open)
	}
	reply := p32(append(p32(p32(p32(p32(nil, opPutfh), 0), opOpen), 0), make([]byte, 40)...), 0)
	reply = append(p32(p32(p32(reply, 0), opGetattr), 0), file(1, 9, 9, "fh-a")...)
	r = New(func([]int) (net.Conn, error) {
		a, b := net.Pipe()
		go func() {
			for m, err := readMsg(b); err == nil; m, err = readMsg(b) {
				if came != nil {
					came(r)
				}
				_ = writeMsg(b, append(p32(nil, be.Uint32(m)), replyOf(3, reply)[4:]...))
			}
		}()
		return a, nil
	})
	mac, cl := net.Pipe()
	go r.Serve(cl)
	got = make(chan uint32, 8)
	go func() {
		defer close(got)
		for m, err := readMsg(mac); err == nil; m, err = readMsg(mac) {
			got <- be.Uint32(m)
		}
	}()
	time.AfterFunc(20*time.Millisecond, func() { _ = writeMsg(mac, open.raw) })
	t.Cleanup(func() { _ = mac.Close(); r.Close() })
	return r, mac, got
}

// next is the number of the next reply, or 0 if the connection ended.
func next(t *testing.T, got chan uint32) int {
	t.Helper()
	select {
	case xid := <-got:
		return int(xid)
	case <-time.After(2 * holdMax):
		t.Fatal("no reply")
		return 0
	}
}

// The reply to an open waits while the Mac has another state of the file, and
// only then. Other replies pass it.
func TestOpenWaits(t *testing.T) {
	for _, x := range []struct {
		what   string
		told   *attrs
		age    time.Duration
		create uint32
		again  bool // it is told the old state once more meanwhile
		want   time.Duration
	}{
		{"older state", attrsOf(8, 8), 0, 0, false, macKeeps},
		{"later state, as after a restore", attrsOf(10, 9), 0, 0, false, macKeeps},
		{"half of the time gone", attrsOf(8, 8), macKeeps / 2, 0, false, macKeeps / 2},
		{"told again", attrsOf(8, 8), 0, 0, true, macKeeps * 3 / 2},
		{"same state", attrsOf(9, 9), 0, 0, false, 0},
		{"never told", nil, 0, 0, false, 0},
		{"told long ago", attrsOf(8, 8), macKeeps, 0, false, 0},
		{"it creates", attrsOf(8, 8), 0, 1, false, 0},
	} {
		t.Run(x.what, func(t *testing.T) {
			t.Parallel()
			start := time.Now()
			r, mac, got := opening(t, x.create, nil)
			tell := func() { r.locked(func() { r.c.told["fh-a"] = state{"fh-a", x.told, time.Now().Add(-x.age)} }) }
			if x.told != nil {
				tell()
			}
			if x.again {
				time.AfterFunc(macKeeps/2, tell)
			}
			if x.want > 0 {
				other := bytes.Clone(getattr("fh-b").raw)
				be.PutUint32(other, 8)
				time.AfterFunc(100*time.Millisecond, func() { _ = writeMsg(mac, other) })
				check(t, "first reply", next(t, got), 8)
			}
			check(t, "the open's reply", next(t, got), 7)
			if d := time.Since(start); d < x.want || d > x.want+400*time.Millisecond {
				t.Errorf("after %v, want %v", d, x.want)
			}
			r.Close()
		})
	}
}

// A relay that ends passes on a reply that waits. One that waits when the
// Mac's connection ends goes with it.
func TestOpenWaitsAtTheEnd(t *testing.T) {
	for _, cut := range []bool{false, true} {
		r, mac, got := opening(t, 0, nil)
		r.locked(func() { r.c.tell(state{fh: "fh-a", a: attrsOf(8, 8)}) })
		time.Sleep(200 * time.Millisecond)
		if cut {
			_ = mac.Close()
		}
		r.Close()
		if x := next(t, got); (x == 0) != cut {
			t.Errorf("cut %v: reply %d", cut, x)
		}
		if n := r.conns.Load(); n != 0 {
			t.Errorf("%d connections left", n)
		}
	}
}

// Nor is one lost when the relay ends just as it comes.
func TestOpenAnsweredAtTheEnd(t *testing.T) {
	r, _, got := opening(t, 0, func(r *Relay) {
		r.mu.Lock() // answered stops at settle
		go r.Close()
		time.AfterFunc(200*time.Millisecond, r.mu.Unlock)
	})
	r.locked(func() { r.c.tell(state{fh: "fh-a", a: attrsOf(8, 8)}) })
	check(t, "the open's reply", next(t, got), 7)
}

// A reply waits for holdMax at most, also if the Mac is told the old state again and again.
func TestOpenWaitEnds(t *testing.T) {
	t.Parallel()
	start := time.Now()
	r, _, got := opening(t, 0, nil)
	stop := time.Now().Add(2 * holdMax)
	// The third look at the clock is just before the end.
	r.locked(func() { r.c.told["fh-a"] = state{"fh-a", attrsOf(8, 8), time.Now().Add(-350 * time.Millisecond)} })
	go func() {
		for time.Sleep(100 * time.Millisecond); time.Now().Before(stop); time.Sleep(50 * time.Millisecond) {
			r.locked(func() { r.c.tell(state{fh: "fh-a", a: attrsOf(8, 8)}) })
		}
	}()
	check(t, "the open's reply", next(t, got), 7)
	if d := time.Since(start); d < holdMax || d > holdMax+400*time.Millisecond {
		t.Errorf("after %v, want %v", d, holdMax)
	}
}

// Its own write tells the Mac the new state, so an open after it does not wait.
func TestOpenAfterWrite(t *testing.T) {
	c := withPage(t, 5)
	c.tell(state{fh: "fh-a", a: attrsOf(1, 5)})
	w := callOf(3, pbitmap(p32(popaque(append(p32(putfh("fh-a"), opWrite), make([]byte, 28)...), []byte("data")), opGetattr), wants))
	c.begin(w)
	b := append(p32(p32(p32(p32(nil, opPutfh), 0), opWrite), 0), make([]byte, 16)...)
	c.settle(w, replyOf(3, append(p32(p32(b, opGetattr), 0), file(1, 9, 9, "fh-a")...)))
	if c.waits(state{fh: "fh-a", a: attrsOf(9, 9)}) != 0 {
		t.Error("waits after its own write")
	}
	if c.waits(state{fh: "fh-a", a: attrsOf(10, 9)}) <= 0 {
		t.Error("does not wait after another's")
	}
}

// The Mac does not take the attributes in the reply that confirms an open: the
// next open waits as if they never came.
func TestOpenAfterConfirm(t *testing.T) {
	c := withPage(t, 5)
	c.tell(state{fh: "fh-a", a: attrsOf(1, 5)})
	w := callOf(3, pbitmap(p32(append(p32(putfh("fh-a"), opOpenConfirm), make([]byte, 20)...), opGetattr), wants))
	if w.all {
		t.Fatal("not parsed")
	}
	c.begin(w)
	b := append(p32(p32(p32(p32(nil, opPutfh), 0), opOpenConfirm), 0), make([]byte, 16)...)
	c.settle(w, replyOf(3, append(p32(p32(b, opGetattr), 0), file(1, 2, 9, "fh-a")...)))
	if w.held.a != nil {
		t.Error("the confirmation waits")
	}
	if c.waits(state{fh: "fh-a", a: attrsOf(2, 9)}) <= 0 {
		t.Error("the next open does not wait")
	}
}

// What the relay answers, a file or a listing, is what the Mac was told.
func TestTold(t *testing.T) {
	r := New(nil)
	defer r.Close()
	r.c = withPage(t, 5)
	r.c.scan["d"] = time.Now()
	list := callOf(2, pbitmap(p32(p32(append(p64(p32(putfh("d"), opReaddir), 0), make([]byte, 8)...), 8192), 8192), wants))
	if r.answer(list) == nil {
		t.Fatal("not answered")
	}
	check(t, "files told", len(r.c.told), 3)
	r.c.told = map[string]state{}
	r.c.misses["d"] = miss{at: time.Now(), n: steps}
	if r.answer(getattr("fh-b")) == nil {
		t.Fatal("not answered")
	}
	check(t, "files told", len(r.c.told), 1)
	r.c.told["fh-b"] = state{"fh-b", r.c.told["fh-b"].a, time.Now().Add(-macKeeps)}
	r.c.purge()
	check(t, "after a while", len(r.c.told), 0)
}
