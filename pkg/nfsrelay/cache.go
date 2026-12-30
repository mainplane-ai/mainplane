package nfsrelay

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"
)

const (
	// An answer is at most this old, on top of the second the macOS client
	// keeps its own.
	ttl = 300 * time.Millisecond

	// One that took longer to come is used for as long as it took, up to this.
	// Over a slow path a folder would be read again and again for one listing.
	slowTTL = 3 * time.Second

	// Names are used again while the folder's change attribute is the one they
	// were read under, for at most this long.
	namesFor = 10 * time.Second

	// Calls for this many different files of a folder, each at most walk
	// after the last, are a listing. The Finder has about six calls for a file,
	// one after another: a second for each on a far server.
	steps = 3
	walk  = 3 * time.Second

	// What is not used for keepFor is forgotten. More than maxFiles files
	// known, about 600 bytes each, and all is: the next call reads again.
	keepFor  = time.Minute
	maxFiles = 100_000

	// How long the macOS client uses attributes: the drive's actimeo of 1 s,
	// and some more for the way to it.
	macKeeps = 1100 * time.Millisecond

	// The Finder looks at the drive's root and at other windows' folders too.
	recents = 8

	// A lookup in a folder with more pages than this reads no more of it.
	bigDir = 8
)

type known struct {
	sent, recv time.Time
	asked      uint64
	a          *attrs
}
type state struct { // attributes of a file as the Mac was told them
	fh string
	a  *attrs
	at time.Time
}
type entry struct {
	cookie   uint64
	name, fh string
}
type page struct { // one READDIR reply; pages are keyed by the cookie they start after
	recv    time.Time
	change  uint64
	entries []entry
	byName  map[string]string
	last    uint64
	eof     bool
}
type home struct {
	dir  string
	page uint64
}
type miss struct {
	at time.Time
	of string // the file or name missed last
	n  int    // different ones in a row
	pg uint64 // the page of the last file

	// Up 2 with a file of another page, down 1 with one of the same. High when
	// the Mac asks in another order than the server's: a page is then read for
	// each file.
	hops int
}
type flight struct {
	done chan struct{}
	err  error
}
type access struct {
	sent time.Time
	res  []byte
}
type need struct { // what eval misses. kind 0 with a nil answer: forward
	kind byte // 'a' attributes of fh, 'd' names of folder fh from page, 'p' permission
	fh   string
	page uint64
	acc  string
	list bool // the Mac itself is listing
}

// cache is what the server said, and what the Mac is doing. Its rules:
//  1. One newest answer per file. An older one does not replace it while it is
//     in use, so the Mac does not see a file go back in time.
//  2. Names of a folder count only while its newest change attribute is the
//     one they were read under.
//  3. A call that changes, opens or locks a file makes every answer asked for
//     before its reply too old.
//  4. Age counts from the arrival of the reply, and on the wall clock too:
//     the monotonic one stops while a Mac sleeps.
//  5. The Mac opens a file it knows by the attributes it has, and does not take
//     those in the reply. If they differ, the reply waits until it asks again.
type cache struct {
	objs    map[string]known
	dirs    map[string]map[uint64]*page
	home    map[string]home
	misses  map[string]miss      // the last misses under a folder
	scan    map[string]time.Time // last sign that the Mac lists a folder
	failed  map[string]time.Time // when a fetch for a folder last failed
	evicted map[string]time.Time // answers asked for before this are too old
	flush   time.Time            // same, for everything
	busy    map[string]int       // calls in flight that change, open or lock it
	busyAll int
	union   uint64            // every attribute the Mac asked for
	told    map[string]state  // what the Mac was told last
	access  map[string]access // by caller, mask, type, mode, owner, group
	recent  []string          // the folders the Mac touched last, newest first
	stats   stats
}

func newCache() *cache {
	c := &cache{failed: map[string]time.Time{}, evicted: map[string]time.Time{}, busy: map[string]int{}, told: map[string]state{}, stats: stats{m: map[string][]int64{}}}
	c.union = 1<<aType | 1<<aChange | 1<<aSize | 1<<aReadError | 1<<aHandle | 1<<aFileID | 1<<aMode | 1<<aOwner | 1<<aGroup
	c.forget()
	return c
}

// forget drops every answer, not what makes one too old.
func (r *cache) forget() {
	r.objs, r.dirs, r.home = map[string]known{}, map[string]map[uint64]*page{}, map[string]home{}
	r.misses, r.scan, r.access = map[string]miss{}, map[string]time.Time{}, map[string]access{}
}

// purge drops what is too old to use. No fetch takes as long as keepFor, so
// an older mark has none left to stop.
func (r *cache) purge() {
	old := func(_ string, t time.Time) bool { return !within(t, keepFor) }
	maps.DeleteFunc(r.objs, func(_ string, o known) bool { return !within(o.recv, keepFor) })
	for _, d := range r.dirs {
		maps.DeleteFunc(d, func(_ uint64, p *page) bool { return !within(p.recv, keepFor) })
	}
	maps.DeleteFunc(r.dirs, func(_ string, d map[uint64]*page) bool { return len(d) == 0 })
	maps.DeleteFunc(r.misses, func(_ string, m miss) bool { return !within(m.at, keepFor) })
	maps.DeleteFunc(r.access, func(_ string, a access) bool { return !within(a.sent, keepFor) })
	maps.DeleteFunc(r.told, func(_ string, s state) bool { return !within(s.at, macKeeps) })
	maps.DeleteFunc(r.failed, old)
	maps.DeleteFunc(r.evicted, old)
	maps.DeleteFunc(r.scan, old)
	if max(len(r.objs), len(r.home)) > maxFiles {
		r.forget()
	}
}

func within(t time.Time, d time.Duration) bool {
	wall := time.Now().Round(0).Sub(t.Round(0))
	return wall >= 0 && wall <= d && time.Since(t) <= d
}

// young is whether an answer is not yet too old.
func (o known) young() bool {
	return within(o.recv, max(ttl, min(o.recv.Sub(o.sent), slowTTL)))
}

func (r *cache) attrsOf(fh string, want uint64) *attrs {
	o, ok := r.objs[fh]
	if !ok || want&^o.asked != 0 || r.busyAll > 0 || r.busy[fh] > 0 || !o.young() || !o.sent.After(r.flush) || !o.sent.After(r.evicted[fh]) {
		return nil
	}
	return o.a
}

// store keeps the newest answer. Of two on different connections the one sent
// last may be the older: its change attribute is lower then. A lower one also
// comes from a drive put back from a backup, and counts once the kept one is
// too old. So does one of the same state: a page is long on its way, and an
// answer that overtook it is soon too old.
func (r *cache) store(fh string, k known) {
	old := r.objs[fh]
	if old.a != nil {
		had, counted := old.a.change()
		if got, ok := k.a.change(); ok && counted && (got > had || got == had && !old.young() && same(old.a, k.a)) {
			r.objs[fh] = k
			return
		} else if ok && got < had && old.young() {
			return
		}
	}
	if !old.sent.After(k.sent) {
		r.objs[fh] = k
	}
}

// same is whether two answers with one change attribute are of one state. On
// some servers it is a coarse time, which two changes can share.
func same(a, b *attrs) bool {
	return !slices.ContainsFunc([]int{aSize, aMode, aNumLinks, aOwner, aGroup, aTimeMetadata, aTimeModify}, func(i int) bool {
		return a.raw(i) == nil || !bytes.Equal(a.raw(i), b.raw(i))
	})
}

func (r *cache) pageOf(dir string, start uint64, self *attrs) *page {
	v, ok := self.change()
	if p := r.dirs[dir][start]; p != nil && ok && p.change == v && within(p.recv, namesFor) {
		return p
	}
	return nil
}

// child finds a name in what was last read of a folder, however old.
func (r *cache) child(dir, name string) string {
	for _, p := range r.dirs[dir] {
		if fh := p.byName[name]; fh != "" {
			return fh
		}
	}
	return ""
}

// draft is an answer to a call in the making.
type draft struct {
	r          *cache
	c          *call
	b          []byte
	count      uint32 // operations in it
	cur, saved string // the call's file handles
}

// eval answers c from the cache, or says what is missing.
func (r *cache) eval(c *call) ([]byte, need) {
	c.gave = nil
	b := p32(nil, c.xid)
	for _, v := range []uint32{1, 0, 0, 0, 0} {
		b = p32(b, v)
	}
	statusAt := len(b)
	b = popaque(p32(b, 0), c.tag)
	countAt := len(b)
	w := &draft{r: r, c: c, b: p32(b, 0)}
	for _, o := range c.ops {
		if len(w.b) > pageSize { // a small call can ask for a large answer
			return nil, need{}
		}
		st, miss := w.op(o)
		if miss != nil {
			return nil, *miss
		}
		if st != 0 { // the server too stops at the first that fails
			be.PutUint32(w.b[statusAt:], st)
			break
		}
	}
	be.PutUint32(w.b[countAt:], w.count)
	return w.b, need{}
}

// op answers o. It returns its status, or what is missing; an empty need is
// for what only the server can answer.
func (w *draft) op(o op) (uint32, *need) {
	switch o.code {
	case opPutfh:
		w.cur = string(o.fh)
		w.res(opPutfh, 0)
	case opSavefh:
		w.saved = w.cur
		w.res(opSavefh, 0)
	case opRestorefh:
		w.cur = w.saved
		w.res(opRestorefh, 0)
	case opGetfh:
		w.res(opGetfh, 0)
		w.b = popaque(w.b, []byte(w.cur))
	case opGetattr:
		a := w.r.attrsOf(w.cur, o.want)
		if a == nil {
			return 0, &need{kind: 'a', fh: w.cur}
		}
		w.res(opGetattr, 0)
		w.b = a.put(w.b, o.want)
		w.c.gave = append(w.c.gave, state{fh: w.cur, a: a})
	case opAccess:
		return 0, w.access(o)
	case opLookup:
		return w.lookup(o)
	case opReaddir:
		return 0, w.readdir(o)
	}
	return 0, nil
}

func (w *draft) res(code, st uint32) {
	w.b = p32(p32(w.b, code), st)
	w.count++
}

func (w *draft) access(o op) *need {
	a := w.r.attrsOf(w.cur, 1<<aType|1<<aMode|1<<aOwner|1<<aGroup)
	if a == nil {
		return &need{kind: 'a', fh: w.cur}
	}
	k := fmt.Sprintf("%x|%d|%x%x%x%x", w.c.cred, o.cookie, a.raw(aType), a.raw(aMode), a.raw(aOwner), a.raw(aGroup))
	g := w.r.access[k]
	if g.res == nil || !within(g.sent, keepFor) {
		return &need{kind: 'p', fh: w.cur, acc: k, page: o.cookie}
	}
	w.res(opAccess, 0)
	w.b = append(w.b, g.res...)
	return nil
}

func (w *draft) lookup(o op) (uint32, *need) {
	self := w.r.attrsOf(w.cur, 1<<aChange)
	if self == nil {
		return 0, &need{kind: 'a', fh: w.cur}
	}
	fh, at := "", uint64(0)
	for i := 0; ; i++ {
		if i > len(w.r.dirs[w.cur]) {
			return 0, &need{} // a bad server's cookies go in a circle
		}
		p := w.r.pageOf(w.cur, at, self)
		if p == nil {
			return 0, &need{kind: 'd', fh: w.cur, page: at}
		}
		if fh = p.byName[string(o.name)]; fh != "" || p.eof {
			break
		}
		at = p.last
	}
	if fh == "" {
		w.res(opLookup, noEnt)
		return noEnt, nil
	}
	w.res(opLookup, 0)
	w.cur = fh
	return 0, nil
}

func (w *draft) readdir(o op) *need {
	self := w.r.attrsOf(w.cur, 1<<aChange)
	if self == nil {
		return &need{kind: 'a', fh: w.cur}
	}
	at, i, ok := w.r.after(w.cur, o.cookie)
	if !ok {
		return &need{}
	}
	w.res(opReaddir, 0)
	b := p64(w.b, 0)
	start, eof := len(b), uint32(0)
pages:
	for {
		p := w.r.pageOf(w.cur, at, self)
		for ; p != nil && i < len(p.entries); i++ {
			e := p.entries[i]
			a := w.r.attrsOf(e.fh, o.want)
			if a == nil {
				p = nil
				break
			}
			more := a.put(popaque(p64(p32(b, 1), e.cookie), []byte(e.name)), o.want)
			if len(more)-start+16 > int(min(o.maxcount, pageSize)) {
				if len(b) == start {
					return &need{}
				}
				break pages
			}
			b = more
			w.c.gave = append(w.c.gave, state{fh: e.fh, a: a})
		}
		if p == nil && len(b) == start {
			if i > 0 { // one read for a listing: from inside a page the server goes on
				return &need{}
			}
			return &need{kind: 'd', fh: w.cur, page: at, list: true}
		}
		if p == nil { // send what there is; the Mac asks for the rest
			break
		}
		if p.eof {
			eof = 1
			break
		}
		at, i = p.last, 0
	}
	w.b = p32(p32(b, 0), eof)
	return nil
}

// better says what to fetch for n, which is missing for c: a folder's page if
// c is part of a listing. It is false when c should be forwarded. names are
// those c looks up.
func (r *cache) better(n need, c *call, names string) (need, bool) {
	if last := c.ops[len(c.ops)-1]; n.kind == 'a' && last.code == opReaddir && n.fh == string(c.ops[0].fh) {
		if last.cookie != 0 && r.dirs[n.fh][last.cookie] == nil {
			return need{}, false // inside a page, as in readdir
		}
		n = need{kind: 'd', fh: n.fh, page: last.cookie, list: true} // the Mac lists: a page brings the folder's attributes too
	} else if h, ok := r.home[n.fh]; n.kind == 'a' && ok {
		if r.walks(h.dir, n.fh) {
			n = need{kind: 'd', fh: h.dir, page: h.page}
		}
	} else if n.kind == 'a' && within(r.scan[n.fh], walk) && r.dirs[n.fh] != nil { // the folder itself: a page brings it too
		n = need{kind: 'd', fh: n.fh, page: r.misses[n.fh].pg}
	} else if n.kind == 'a' && !slices.Contains(r.recent, n.fh) && r.walks("", n.fh) {
		// After a relay's start the Mac still has the names and asks only
		// for the files: look for this one in the folders it touched.
		if i := slices.IndexFunc(r.recent, func(dir string) bool { return r.dirs[dir][0] == nil }); i >= 0 {
			n = need{kind: 'd', fh: r.recent[i]}
		}
	} else if n.kind == 'd' && !n.list {
		if !r.walks(n.fh, names) || len(r.dirs[n.fh]) > bigDir || within(r.evicted[n.fh], walk) {
			return need{}, false
		}
	}
	if n.kind == 'a' || within(r.failed[n.fh], keepFor) || !n.list && r.misses[n.fh].hops > 3 {
		if n.kind == 'd' {
			r.stats.note("gave up, hops", int64(r.misses[n.fh].hops)) // up to 3: a read failed
		}
		return need{}, false // a single file: the reply teaches as much
	}
	return n, true
}

// after is the page and the place in it that follow a cookie of a folder.
func (r *cache) after(dir string, cookie uint64) (at uint64, i int, ok bool) {
	if cookie == 0 || r.dirs[dir][cookie] != nil {
		return cookie, 0, true
	}
	for start, p := range r.dirs[dir] {
		if j := slices.IndexFunc(p.entries, func(e entry) bool { return e.cookie == cookie }); j >= 0 {
			return start, j + 1, true
		}
	}
	return 0, 0, false
}

// begin and settle bracket a forwarded call. m is its reply, or nil if none came.
func (r *cache) begin(c *call) {
	c.sent = time.Now()
	for _, g := range c.gone {
		if fh := r.child(g[0], g[1]); fh != "" {
			c.touch = append(c.touch, fh)
		} else {
			c.all = true
		}
	}
	if c.all {
		r.busyAll++
	}
	for _, k := range c.touch {
		r.busy[k]++
	}
}

func (r *cache) settle(c *call, m []byte) {
	now := time.Now()
	fresh := map[string]known{}
	if m != nil && !c.all {
		sent := c.sent
		if c.barrier >= 0 {
			sent = now
		}
		c.learn(m, func(fh string, want uint64, a *attrs) { fresh[fh] = known{sent, now, want, a} })
	}
	r.heard(c, fresh)
	for fh, k := range fresh {
		if t := k.a.raw(aType); t != nil && be.Uint32(t) == 2 {
			r.recent = slices.DeleteFunc(r.recent, func(d string) bool { return d == fh })
			r.recent = slices.Insert(r.recent, 0, fh)[:min(len(r.recent)+1, recents)]
		}
		if c.barrier >= 0 {
			// if another such call ended meanwhile, which of the two the server did last is unknown
			unsure := !r.evicted[fh].Before(c.sent) || !r.flush.Before(c.sent)
			r.evicted[fh] = now.Add(-1)
			if unsure {
				continue
			}
		}
		r.store(fh, k)
	}
	if c.all {
		r.busyAll--
		r.flush = now.Add(-1)
	}
	for _, k := range c.touch {
		if r.busy[k]--; r.busy[k] <= 0 {
			delete(r.busy, k)
		}
		r.evicted[k] = now.Add(-1)
	}
	if _, err := result(m); m != nil && err != nil { // what was known of its files may be wrong
		for _, o := range c.ops {
			if _, ok := fresh[string(o.fh)]; o.code == opPutfh && !ok {
				r.evicted[string(o.fh)] = now
			}
		}
	}
}

// tell notes that the Mac gets these attributes now.
func (r *cache) tell(s ...state) {
	for _, s := range s {
		s.at = time.Now()
		r.told[s.fh] = s
	}
}

// heard notes what the server's reply to c tells the Mac, and whether the
// reply has to wait: an open's says nothing to it of the file, nor does the
// confirmation of one.
func (r *cache) heard(c *call, fresh map[string]known) {
	if slices.ContainsFunc(c.ops, func(o op) bool { return o.code == opOpenConfirm }) {
		return
	}
	for fh, k := range fresh {
		s := state{fh: fh, a: k.a}
		if !c.opens || fh == string(c.ops[0].fh) {
			r.tell(s)
		} else if r.waits(s) > 0 {
			c.held = s
		}
	}
}

// waits is for how long the Mac still uses other attributes than s.
func (r *cache) waits(s state) time.Duration {
	t, ok := r.told[s.fh]
	if !ok || bytes.Equal(t.a.raw(aChange), s.a.raw(aChange)) {
		return 0
	}
	return time.Until(t.at.Add(macKeeps))
}

// scanned says whether c belongs to a listing: the folder of its first file is being listed.
func (r *cache) scanned(c *call) bool {
	if len(c.ops) == 0 || c.ops[0].code != opPutfh {
		return false
	}
	fh := string(c.ops[0].fh)
	if within(r.scan[fh], walk) {
		return true
	}
	d := r.home[fh].dir
	return d != "" && r.walks(d, fh)
}

// freeSpace says whether c asks only for a folder's attributes, the free space
// among them. The Finder does for each file it shows, of the drive's root.
func (r *cache) freeSpace(c *call) bool {
	if len(c.ops) != 2 || c.ops[0].code != opPutfh || c.ops[1].code != opGetattr || c.ops[1].want>>aSpaceFree&1 == 0 {
		return false
	}
	o := r.objs[string(c.ops[0].fh)]
	return o.a != nil && bytes.Equal(o.a.raw(aType), p32(nil, 2))
}

// walks notes that the Mac asks for something in a folder and says whether it is walking through it.
// One file asked for again and again is no walk.
func (r *cache) walks(dir, of string) bool {
	m := r.misses[dir]
	if !within(m.at, walk) {
		m.n, m.hops = 0, 0
	}
	pg := r.home[of].page
	if m.of != of {
		m.n++
		if m.hops = max(m.hops-1, 0); pg != m.pg {
			m.hops = min(m.hops+3, 8)
		}
	}
	m.at, m.of, m.pg = time.Now(), of, pg
	r.misses[dir] = m
	if m.n < steps {
		return false
	}
	r.scan[dir] = m.at
	return true
}

// addPage keeps m, the reply to the relay's read of the folder fh from start.
func (r *cache) addPage(fh string, start, asked uint64, sent time.Time, m []byte) error {
	v, err := result(m)
	if err != nil {
		return err
	}
	v.take(16) // PUTFH res, GETATTR op+status
	self := parseAttrs(v)
	v.take(16)
	ver, ok := self.change()
	if v.bad || !ok {
		return errors.New("bad folder attributes")
	}
	p := &page{recv: time.Now(), change: ver, last: start, byName: map[string]string{}}
	as := []*attrs{}
	for v.u32() == 1 && !v.bad {
		e := entry{cookie: v.u64()}
		e.name = string(v.opaque())
		a := parseAttrs(v)
		if v.bad || a.raw(aHandle) == nil {
			return errors.New("bad entry")
		}
		e.fh = a.fh()
		p.last, p.byName[e.name] = e.cookie, e.fh
		p.entries, as = append(p.entries, e), append(as, a)
	}
	if p.eof = v.u32() == 1; v.bad || !p.eof && len(as) == 0 {
		return errors.New("bad listing")
	}
	r.store(fh, known{sent, p.recv, asked, self})
	if r.dirs[fh] == nil {
		r.dirs[fh] = map[uint64]*page{}
	}
	if old := r.dirs[fh][start]; old != nil { // what left the page is no longer looked for in it
		for _, e := range old.entries {
			if r.home[e.fh] == (home{fh, start}) {
				delete(r.home, e.fh)
			}
		}
	}
	r.dirs[fh][start] = p
	for i, e := range p.entries {
		r.store(e.fh, known{sent, p.recv, asked, as[i]})
		r.home[e.fh] = home{fh, start}
	}
	return nil
}
