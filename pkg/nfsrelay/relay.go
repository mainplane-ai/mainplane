// Package nfsrelay stands between the macOS NFS client and a drive's server
// and makes listings of a far server fast. The client asks for the attributes
// of each file of a folder on its own, one round trip each, once its listing
// takes longer than the second it keeps them. The relay sees such a listing,
// reads the folder whole, and answers from that. Every other call goes to the
// server byte for byte, and its reply back: opens, locks and writes are the
// server's and the client's own, and the relay holds no state of theirs. Only
// the reply to an open waits, for about a second at most times, while the
// client still has older attributes of the file.
package nfsrelay

import (
	"errors"
	"io"
	"log"
	"net"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
)

// The relay's own connections come from [LowPort, HighPort): below 1024, as
// the server demands, and below the 600 where the macOS client's begin, so
// the two are told apart.
const (
	LowPort  = 560
	HighPort = 600
	midPort  = 580 // from here up for the client's calls, below for the relay's reads
)

const (
	dialTries = 30 // a second apart
	fetchWait = 10 * time.Second
	drainWait = 5 * time.Second // for the replies on their way when the relay ends
	holdMax   = 3 * time.Second // for the reply to an open

	// Larger than any message of the client, whose reads and writes are 1 MiB.
	maxMsg   = 8 << 20
	pageSize = 1 << 20

	// Reads this large, the macOS client's usual size, go on a connection of
	// their own, or the replies to small calls would wait behind theirs.
	bulkRead = 32 << 10
)

// Relay carries NFS connections to one server and shares what it learns
// between them.
type Relay struct {
	mu      sync.Mutex
	c       *cache
	flights map[need]*flight
	fetch   upstream
	dial    func(ports []int) (net.Conn, error)

	done   chan struct{} // closed when it ends
	end    sync.Once
	broken chan struct{} // closed at a panic
	fail   sync.Once
	conns  atomic.Int64
	last   atomic.Pointer[link] // the client's newest connection
}

// New is a relay to the server that dial connects to, from the first free one
// of ports.
func New(dial func(ports []int) (net.Conn, error)) *Relay {
	r := &Relay{c: newCache(), flights: map[need]*flight{}, done: make(chan struct{}), broken: make(chan struct{}), dial: dial}
	r.fetch.r = r
	go r.safe(func() {
		for range time.Tick(10 * time.Second) {
			r.locked(r.c.purge)
			if l := r.last.Load(); l != nil {
				if c, ok := l.sv.(interface{ line(*stats) }); ok {
					c.line(&r.c.stats)
				}
				if time.Now().Second() < 10 {
					l.mu.Lock()
					for _, c := range l.pending {
						r.c.stats.call(c, " waiting", time.Since(c.sent))
					}
					l.mu.Unlock()
					r.c.stats.report(l.sv.RemoteAddr().String())
				}
			}
		}
	})
	return r
}

// dialFrom connects from the first free port in [low, high), always in the
// same order: a connection made again gets the port it had, also after the
// worker started again. The server knows a call sent twice, such as a rename,
// only from the same port.
func (r *Relay) dialFrom(low, high int) (net.Conn, error) {
	var ports []int
	for p := high - 1; p >= low; p-- {
		ports = append(ports, p)
	}
	return r.dial(ports)
}

// safe runs f. A panic in it breaks the relay and not the worker, which is
// the network of this machine.
func (r *Relay) safe(f func()) {
	defer func() {
		if e := recover(); e != nil {
			log.Printf("nfs relay: %v\n%s", e, debug.Stack())
			r.fail.Do(func() { close(r.broken) })
		}
	}()
	f()
}

// locked runs f with the cache. A panic in f does not leave it locked.
func (r *Relay) locked(f func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f()
}

// Broken is closed once the relay has panicked and is of no more use.
func (r *Relay) Broken() <-chan struct{} { return r.broken }

// Close ends every connection, each after the replies it waits for: a rename
// sent again on another connection would fail, since it was done.
func (r *Relay) Close() {
	r.end.Do(func() { close(r.done) })
	for end := time.Now().Add(drainWait + time.Second); r.conns.Load() > 0 && time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		select {
		case <-r.broken:
			return
		default:
		}
	}
}

// fly starts the fetch of n as the user of cred, unless it is on its way.
// Call with mu held.
func (r *Relay) fly(n need, cred []byte) *flight {
	n.list = false // the read is the same for a listing and a single file
	f := r.flights[n]
	if f == nil {
		f = &flight{done: make(chan struct{}), err: errors.New("panic")}
		r.flights[n] = f
		go r.safe(func() {
			defer close(f.done)
			defer r.locked(func() { delete(r.flights, n) })
			if f.err = r.get(n, cred); f.err != nil {
				log.Printf("nfs relay: fetch %c: %v", n.kind, f.err)
				r.locked(func() { r.c.failed[n.fh] = time.Now() })
			}
		})
	}
	return f
}

// get asks the server for n and keeps the answer.
func (r *Relay) get(n need, cred []byte) error {
	sent := time.Now()
	if n.kind == 'p' {
		m, err := r.fetch.call(cred, p32(p32(popaque(p32(compound(2), opPutfh), []byte(n.fh)), opAccess), uint32(n.page)))
		if err != nil {
			return err
		}
		v, err := result(m)
		if err != nil {
			return err
		}
		v.take(16)
		res := v.take(8)
		if v.bad {
			return errors.New("bad access reply")
		}
		r.locked(func() { r.c.access[n.acc] = access{sent, res} })
		return nil
	}
	var asked uint64
	r.locked(func() { asked = r.c.union })
	b := popaque(p32(compound(3), opPutfh), []byte(n.fh))
	b = pbitmap(p32(b, opGetattr), asked)
	b = append(p64(p32(b, opReaddir), n.page), make([]byte, 8)...)
	b = pbitmap(p32(p32(b, pageSize), pageSize), asked)
	m, err := r.fetch.call(cred, b)
	if err != nil {
		return err
	}
	r.c.stats.note("folder read", time.Since(sent).Milliseconds())
	r.locked(func() { err = r.c.addPage(n.fh, n.page, asked, sent, m) })
	return err
}

// answer returns the reply to c, or nil to forward it.
func (r *Relay) answer(c *call) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	k, names := r.c, "" // the names it looks up
	for _, o := range c.ops {
		k.union |= o.want &^ unread
		names += string(o.name)
	}
	tried := map[need]bool{}
	for try := 0; try < 64; try++ {
		out, n := k.eval(c)
		if out != nil {
			if n := len(c.ops); n > 0 && c.ops[n-1].code == opReaddir { // the Mac still lists
				k.scan[string(c.ops[0].fh)] = time.Now()
			}
			if !k.scanned(c) && !k.freeSpace(c) {
				return nil
			}
			k.tell(c.gave...)
			return out
		}
		if n.kind == 0 || n.fh == "" || k.busyAll > 0 || k.busy[n.fh] > 0 {
			return nil
		}
		n, ok := k.better(n, c, names)
		if !ok {
			return nil
		}
		if n.list {
			k.scan[n.fh] = time.Now()
		}
		if tried[n] { // it changed while it was read
			k.stats.note("gave up, changed", 1)
			return nil
		}
		tried[n] = true
		f := r.fly(n, c.cred)
		if n.kind == 'd' && !n.list { // the server says this one sooner than the whole folder
			return nil
		}
		r.mu.Unlock()
		<-f.done
		r.mu.Lock()
		if f.err != nil {
			return nil
		}
	}
	return nil
}

// upstream is the connection of the relay's own reads.
type upstream struct {
	r    *Relay
	mu   sync.Mutex
	c    net.Conn
	xid  uint32
	wait map[uint32]chan []byte
}

// open connects if there is no connection. Call with mu held.
func (u *upstream) open() error {
	if u.c != nil {
		return nil
	}
	c, err := u.r.dialFrom(LowPort, midPort)
	if err != nil {
		return err
	}
	wait := map[uint32]chan []byte{}
	u.c, u.wait = c, wait
	go u.r.safe(func() {
		defer func() {
			_ = c.Close()
			u.mu.Lock()
			defer u.mu.Unlock()
			for _, ch := range wait {
				close(ch)
			}
			if u.c == c {
				u.c = nil
			}
		}()
		for {
			m, err := readMsg(c)
			if err != nil {
				return
			}
			u.mu.Lock()
			if ch := wait[be.Uint32(m)]; ch != nil {
				delete(wait, be.Uint32(m))
				ch <- m
			}
			u.mu.Unlock()
		}
	})
	return nil
}

var errEnded = errors.New("connection ended")

// call sends body once more on a new connection if the one it went on ends:
// the server ends one that is idle, and a sleeping Mac sees that late.
func (u *upstream) call(cred, body []byte) ([]byte, error) {
	m, err := u.try(cred, body)
	if errors.Is(err, errEnded) {
		m, err = u.try(cred, body)
	}
	return m, err
}

func (u *upstream) try(cred, body []byte) ([]byte, error) {
	u.mu.Lock()
	if err := u.open(); err != nil {
		u.mu.Unlock()
		return nil, err
	}
	u.xid++
	c, ch, m := u.c, make(chan []byte, 1), p32(nil, u.xid)
	u.wait[u.xid] = ch
	for _, v := range []uint32{0, 2, 100003, 4, 1} {
		m = p32(m, v)
	}
	if writeMsg(c, append(p64(append(m, cred...), 0), body...)) != nil {
		_ = c.Close() // its reader closes ch
	}
	u.mu.Unlock()
	select {
	case m, ok := <-ch:
		if !ok {
			return nil, errEnded
		}
		return m, nil
	case <-time.After(fetchWait):
		_ = c.Close()
		return nil, errors.New("timeout")
	}
}

// readMsg reads one RPC message (RFC 5531 11). It is never shorter than its
// transaction id.
func readMsg(c io.Reader) ([]byte, error) {
	var m []byte
	for {
		var h [4]byte
		if _, err := io.ReadFull(c, h[:]); err != nil {
			return nil, err
		}
		n, at := be.Uint32(h[:]), len(m)
		if at+int(n&0x7fffffff) > maxMsg {
			return nil, errors.New("message too large")
		}
		m = append(m, make([]byte, n&0x7fffffff)...)
		if _, err := io.ReadFull(c, m[at:]); err != nil {
			return nil, err
		}
		if n>>31 == 1 {
			if len(m) < 4 {
				return nil, io.ErrUnexpectedEOF
			}
			return m, nil
		}
	}
}

func writeMsg(c net.Conn, m []byte) error {
	_, err := c.Write(append(p32(make([]byte, 0, len(m)+4), uint32(len(m))|1<<31), m...))
	return err
}

// link is one connection of the client and its own to the server.
type link struct {
	r        *Relay
	cl, sv   net.Conn
	smu, wmu sync.Mutex // writes to the server, writes to the client

	bmu  sync.Mutex // writes to bulk
	bulk net.Conn   // to the server for large reads, nil while there is none
	over bool       // no new bulk

	mu      sync.Mutex
	pending map[uint32]*call
	held    int  // replies that are here and not passed on yet
	ended   bool // nothing more goes to the server
}

// Serve carries one connection of the client until either side ends. When the
// server's ends it ends the client's too: the client then connects again,
// sends what has no reply once more, and checks its state with the server.
// Left unaware, it would hold on to a client id the server may have lost.
func (r *Relay) Serve(cl net.Conn) {
	r.conns.Add(1)
	defer r.conns.Add(-1)
	defer func() { _ = cl.Close() }()
	r.safe(func() {
		var sv net.Conn
		for try := 0; ; try++ {
			var err error
			if sv, err = r.dialFrom(midPort, HighPort); err == nil {
				break
			}
			log.Printf("nfs relay: %v", err)
			if try == dialTries {
				return
			}
			select {
			case <-r.done:
				return
			case <-time.After(time.Second):
			}
		}
		l := &link{r: r, cl: cl, sv: sv, pending: map[uint32]*call{}}
		r.last.Store(l)
		r.c.stats.note("connect", 1)
		over := make(chan struct{})
		defer close(over)
		go l.drain(over)
		go r.safe(func() {
			defer func() { _ = cl.Close() }()
			l.replies(sv)
		})
		defer l.stop()
		l.calls()
	})
}

// calls takes the client's calls.
func (l *link) calls() {
	for {
		m, err := readMsg(l.cl)
		if err != nil {
			return
		}
		c := parse(m)
		c.came = time.Now()
		if !c.readonly && !c.bulk {
			l.forward(c)
			continue
		}
		go l.r.safe(func() {
			if c.readonly {
				if out := l.r.answer(c); out != nil {
					l.wmu.Lock()
					defer l.wmu.Unlock()
					_ = writeMsg(l.cl, out)                      // if it fails, calls sees the end
					l.r.locked(func() { l.r.c.tell(c.gave...) }) // the write can take long
					l.r.c.stats.call(c, " here", time.Since(c.came))
					return
				}
			}
			l.forward(c)
		})
	}
}

// replies passes on the server's replies on sv until it ends.
func (l *link) replies(sv net.Conn) {
	defer func() { _ = sv.Close() }()
	for {
		m, err := readMsg(sv)
		if err != nil {
			return
		}
		l.answered(m)
	}
}

// answered passes on the server's reply m. It counts as pending or held until
// it is written, so drain does not close the link before.
func (l *link) answered(m []byte) {
	now := time.Now()
	l.wmu.Lock()
	defer l.wmu.Unlock()
	l.mu.Lock()
	c := l.pending[be.Uint32(m)]
	delete(l.pending, be.Uint32(m))
	if c != nil {
		l.held++
	}
	l.mu.Unlock()
	if c == nil {
		return
	}
	if l.r.c.stats.call(c, " passed", now.Sub(c.sent)) {
		l.r.c.stats.note("relay added", c.sent.Sub(c.came).Milliseconds())
		l.r.c.stats.note("B to server", int64(len(c.raw)))
		l.r.c.stats.note("B from server", int64(len(m)))
	}
	l.r.locked(func() { l.r.c.settle(c, m) })
	if c.held.a != nil {
		go l.r.safe(func() { l.hold(c, m) })
		return
	}
	l.pass(m)
}

// pass writes a reply that was held. The caller has wmu.
func (l *link) pass(m []byte) {
	_ = writeMsg(l.cl, m) // if the link ended the Mac asks again on the next
	l.mu.Lock()
	l.held--
	l.mu.Unlock()
}

// hold passes on m, the reply to the open c, once the Mac has no older
// attributes of the file: until then it would read what it kept of it. An
// answer from before the open can still come to it meanwhile.
func (l *link) hold(c *call, m []byte) {
	at := time.Now()
	for end := at.Add(holdMax); time.Now().Before(end); {
		var d time.Duration
		l.r.locked(func() { d = l.r.c.waits(c.held) })
		if d <= 0 {
			break
		}
		time.Sleep(min(d, time.Until(end)))
	}
	l.r.c.stats.note("held open", time.Since(at).Milliseconds())
	l.wmu.Lock()
	defer l.wmu.Unlock()
	l.pass(m)
}

func (l *link) forward(c *call) {
	l.r.locked(func() { l.r.c.begin(c) })
	l.mu.Lock()
	old := c
	if !l.ended {
		old = l.pending[c.xid]
		l.pending[c.xid] = c
	}
	l.mu.Unlock()
	if old != nil {
		l.r.locked(func() { l.r.c.settle(old, nil) })
	}
	if old == c || c.bulk && l.sendBulk(c) {
		return
	}
	l.smu.Lock()
	defer l.smu.Unlock()
	if writeMsg(l.sv, c.raw) != nil {
		_ = l.sv.Close() // replies ends the rest
	}
}

// sendBulk is whether c went on the connection for large reads. The client
// sends a call that depends on another only after that one's reply, so the
// server has done it whichever connection it came on.
func (l *link) sendBulk(c *call) bool {
	l.bmu.Lock()
	defer l.bmu.Unlock()
	if l.over {
		return true
	}
	if l.bulk == nil {
		sv, err := l.r.dialFrom(LowPort, midPort)
		if err != nil {
			return false
		}
		l.bulk = sv
		go l.r.safe(func() { l.bulkReplies(sv) })
	}
	if writeMsg(l.bulk, c.raw) != nil {
		_ = l.bulk.Close()
	}
	return true
}

// bulkReplies ends the link with the connection for large reads if one still
// waits for its reply: the client sends it again. The server ends an idle one.
func (l *link) bulkReplies(sv net.Conn) {
	l.replies(sv)
	l.bmu.Lock()
	l.bulk = nil
	l.bmu.Unlock()
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, c := range l.pending {
		if c.bulk {
			_ = l.cl.Close()
		}
	}
}

// stop takes no more calls and gives up on those without a reply.
func (l *link) stop() {
	_ = l.sv.Close()
	l.mu.Lock()
	lost := l.pending
	l.pending, l.ended = map[uint32]*call{}, true
	l.mu.Unlock()
	l.r.locked(func() {
		for _, c := range lost {
			l.r.c.stats.call(c, " without reply", time.Since(c.came))
			l.r.c.settle(c, nil)
		}
	})
	l.bmu.Lock()
	defer l.bmu.Unlock()
	if l.over = true; l.bulk != nil {
		_ = l.bulk.Close()
	}
}

// drain ends the link when the relay ends: once every reply is there, and at
// once if the relay is broken.
func (l *link) drain(over chan struct{}) {
	select {
	case <-over:
		return
	case <-l.r.broken:
	case <-l.r.done:
		l.mu.Lock()
		l.ended = true
		l.mu.Unlock()
		for end := time.Now().Add(drainWait); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			l.mu.Lock()
			n := len(l.pending) + l.held
			l.mu.Unlock()
			if n == 0 {
				break
			}
		}
	}
	// The last reply is written: answered holds wmu while it does.
	l.wmu.Lock()
	defer l.wmu.Unlock()
	_ = l.cl.Close()
	_ = l.sv.Close()
}
