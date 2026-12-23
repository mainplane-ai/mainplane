package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/api"
	"github.com/mainplane-ai/mainplane/pkg/statefile"
)

// The restart cache, sessions.cache next to sessions/, keeps what a start
// reads of each session's file and each agent's file, so a start reads only
// the files that changed. It is never the truth: an entry is used only while
// its file has the stamp it was read at.

// cacheV is the cache's format. Bump it when what infoOf, Derive, LastStep or
// lost make of a file changes: a cache of another format is not used. Info.Long
// came without a bump, which costs a read of every file: an entry from before it
// is priced at the base rates until its session is read again.
const cacheV = 3

// cacheEvery is how often a running harness saves the cache, so a start
// after a crash reads only the files changed since.
const cacheEvery = 5 * time.Minute

// entry is what a start needs of one session's file, read at Stamp.
type entry struct {
	Stamp   stamp
	Info    api.Info           // with the file's status, Derive's
	Harness string             // the version of the harness that made the last step
	Jobs    []statefile.Record // lost
	Restart string             // restart's
}

// agentFile is the bytes of one agent's file, read at Stamp. LoadAgents
// parses them as it would parse the file.
type agentFile struct {
	Stamp stamp
	File  []byte
}

// stamp is a file's size and change marks from one stat. The harness only
// appends, so its writes grow the size. The times and inode catch an edit,
// copy or restore from outside.
type stamp struct {
	Size, Mtime, Ctime int64
	Ino                uint64
}

type cacheFile struct {
	V       int
	Entries map[string]entry
	Agents  map[string]agentFile
}

func (h *Harness) cachePath() string {
	return filepath.Join(filepath.Dir(h.Sessions.Dir), "sessions.cache")
}

// loadCache reads the cache. None is a first start. One that does not read is
// damage or a bug, and is logged as one.
func (h *Harness) loadCache() cacheFile {
	b, err := os.ReadFile(h.cachePath())
	if errors.Is(err, fs.ErrNotExist) {
		log.Printf("restart cache: none, reading every session file")
		return cacheFile{}
	}
	var c cacheFile
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	if err == nil && c.V != cacheV {
		err = fmt.Errorf("format %d, this harness reads %d", c.V, cacheV)
	}
	if err != nil {
		log.Printf("restart cache: BAD CACHE, reading every session file: %s: %v", h.cachePath(), err)
		return cacheFile{}
	}
	for id, e := range c.Entries {
		if e.Info.ID != id {
			log.Printf("restart cache: BAD ENTRY %s holds session %q, reading its file", id, e.Info.ID)
			delete(c.Entries, id)
		}
	}
	for id, f := range c.Agents {
		var a api.Agent
		if err := json.Unmarshal(f.File, &a); err != nil || a.ID != id {
			log.Printf("restart cache: BAD ENTRY agent %s holds agent %q, reading its file: %v", id, a.ID, err)
			delete(c.Agents, id)
		}
	}
	return c
}

// SaveCache reads the files changed since the last save and writes the cache.
func (h *Harness) SaveCache() {
	h.cmu.Lock()
	defer h.cmu.Unlock()
	if _, err := h.refresh(h.entries); err != nil {
		log.Printf("restart cache: %v", err)
	}
}

// refresh sets h.entries to an entry for every session file: old's while the
// file has its stamp, else a read of the file. A file that does not read is
// logged and left out. It does the same for the agents' files. Then it writes
// the cache, to a temporary file renamed over it. The caller holds cmu, so
// there is one writer.
func (h *Harness) refresh(old map[string]entry) ([]string, error) {
	ids, err := h.Sessions.List()
	if err != nil {
		return nil, err
	}
	h.entries = make(map[string]entry, len(ids))
	read := 0
	for _, id := range ids {
		e, err := h.entry(id, old[id])
		if err != nil {
			log.Printf("session %s: %v", id, err)
			continue
		}
		if e.Stamp != old[id].Stamp {
			read++
		}
		h.entries[id] = e
	}
	log.Printf("restart cache: %d sessions, %d read from their files", len(ids), read)
	if err := h.readAgents(h.agentFiles); err != nil {
		return nil, err
	}
	path := h.cachePath()
	b, err := json.Marshal(cacheFile{V: cacheV, Entries: h.entries, Agents: h.agentFiles})
	if err == nil {
		err = os.WriteFile(path+".tmp", b, 0o600)
	}
	if err == nil {
		err = os.Rename(path+".tmp", path)
	}
	if err != nil {
		log.Printf("restart cache: not saved: %v", err)
	}
	return ids, nil
}

// entry is old while the file has old's stamp, else a read of the file up to
// the size of a stamp taken first.
func (h *Harness) entry(id string, old entry) (entry, error) {
	f, err := os.Open(h.Sessions.Path(id))
	if err != nil {
		return entry{}, err
	}
	defer func() { _ = f.Close() }()
	st, err := stampOf(f)
	if err != nil || old.Info.ID == id && old.Stamp == st {
		return old, err
	}
	chain, err := statefile.ReadN(f, st.Size)
	if err == nil && len(chain) == 0 {
		err = fmt.Errorf("session %s has no records", id)
	}
	if err != nil {
		return entry{}, err
	}
	info, err := infoOf(id, statefile.Derive(chain), chain)
	e := entry{Stamp: st, Info: info, Jobs: lost(chain), Restart: restart(chain)}
	if last := statefile.LastStep(chain); last != nil {
		e.Harness = last.Harness
	}
	return e, err
}

// readAgents sets h.agentFiles to every agent's file: old's while the file has
// its stamp, else a read of the file. A file that does not read is logged and
// left out. The caller holds cmu.
func (h *Harness) readAgents(old map[string]agentFile) error {
	names, err := os.ReadDir(h.Agents)
	if err != nil {
		return err
	}
	h.agentFiles = make(map[string]agentFile, len(names))
	read := 0
	for _, n := range names {
		id, ok := strings.CutSuffix(n.Name(), ".json")
		if !ok {
			continue
		}
		a, err := h.agentFile(id, old[id])
		if err != nil {
			log.Printf("agent %s: not read: %v", id, err)
			continue
		}
		if a.Stamp != old[id].Stamp {
			read++
		}
		h.agentFiles[id] = a
	}
	log.Printf("restart cache: %d agents, %d read from their files", len(h.agentFiles), read)
	return nil
}

// agentFile is old while the file has old's stamp, else a read of the file.
// The harness replaces an agent's file whole, by a rename, so what is read
// through the stamped handle is the file at the stamp.
func (h *Harness) agentFile(id string, old agentFile) (agentFile, error) {
	f, err := os.Open(filepath.Join(h.Agents, id+".json"))
	if err != nil {
		return agentFile{}, err
	}
	defer func() { _ = f.Close() }()
	st, err := stampOf(f)
	if err != nil || old.File != nil && old.Stamp == st {
		return old, err
	}
	b, err := io.ReadAll(f)
	return agentFile{Stamp: st, File: b}, err
}
