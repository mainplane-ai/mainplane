package nfsrelay

import (
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

// opNames are the operations a call is named for.
var opNames = map[uint32]string{
	opAccess: "access", opClose: "close", opCommit: "commit", opCreate: "create", opLock: "lock", opLocku: "unlock",
	opLookup: "lookup", opOpen: "open", opRead: "read", opReaddir: "readdir", opRemove: "remove", opRename: "rename",
	opRenew: "renew", opSetattr: "setattr", opWrite: "write",
}

// stats are for one line of the log a minute, which tells a slow line (its
// round trip) from a slow server (replies take longer than that) and from the
// relay's own waits. Nothing in it names a file.
type stats struct {
	mu sync.Mutex
	m  map[string][]int64
}

func (s *stats) note(what string, v int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[what] = append(s.m[what], v)
}

// call notes how long c took, but not of a renewal, which is no sign of use.
func (s *stats) call(c *call, how string, took time.Duration) bool {
	name := "other"
	if c.readonly {
		name = "getattr"
	}
	if i := slices.IndexFunc(c.ops, func(o op) bool { return opNames[o.code] != "" }); i >= 0 {
		name = opNames[c.ops[i].code]
	}
	if name != "renew" {
		s.note(name+how, took.Milliseconds())
	}
	return name != "renew"
}

// report logs, of each thing noted since the last one, how many there were,
// their median, 90 % and largest value, and their sum. Times are in ms.
func (s *stats) report(server string) {
	s.mu.Lock()
	m, out, used := s.m, "", false
	s.m = map[string][]int64{}
	s.mu.Unlock()
	for _, k := range slices.Sorted(maps.Keys(m)) {
		v, sum := slices.Sorted(slices.Values(m[k])), int64(0)
		for _, n := range v {
			sum += n
		}
		used = used || !strings.HasPrefix(k, "line")
		out += fmt.Sprintf(", %s %d: %d/%d/%d =%d", k, len(v), v[len(v)/2], v[len(v)*9/10], v[len(v)-1], sum)
	}
	if used {
		log.Printf("nfs relay %s%s", server, out)
	}
}
