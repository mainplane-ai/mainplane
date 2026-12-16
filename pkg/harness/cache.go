package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/api"
	"github.com/mainplane-ai/mainplane/pkg/statefile"
)

// The restart cache, sessions.cache next to sessions/, keeps what a start
// reads of each session's file, so a start reads only the files that changed.
// It is never the truth: an entry is used only while its file has the stamp
// it was read at.

// cacheV is the cache's format. Bump it when what infoOf, Derive, LastStep or
// lost make of a file changes: a cache of another format is not used.
const cacheV = 2

// cacheEvery is how often a running harness saves the cache, so a start
// after a crash reads only the files changed since.
const cacheEvery = 5 * time.Minute

// entry is what a start needs of one session's file, read at Stamp.
type entry struct {
	Stamp   stamp
	Info    api.Info           // with the file's status, Derive's
	Harness string             // the version of the harness that made the last step
	Jobs    []statefile.Record // lost
	// Restarted is whether the newest record is a restart note, which no
	// step has seen yet: Resume adds no other.
	Restarted bool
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
}

func (h *Harness) cachePath() string {
	return filepath.Join(filepath.Dir(h.Sessions.Dir), "sessions.cache")
}

// loadCache reads the cache. None is a first start. One that does not read is
// damage or a bug, and is logged as one.
func (h *Harness) loadCache() map[string]entry {
	b, err := os.ReadFile(h.cachePath())
	if errors.Is(err, fs.ErrNotExist) {
		log.Printf("restart cache: none, reading every session file")
		return nil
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
		return nil
	}
	for id, e := range c.Entries {
		if e.Info.ID != id {
			log.Printf("restart cache: BAD ENTRY %s holds session %q, reading its file", id, e.Info.ID)
			delete(c.Entries, id)
		}
	}
	return c.Entries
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
// logged and left out. Then it writes the cache, to a temporary file renamed
// over it. The caller holds cmu, so there is one writer.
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
	path := h.cachePath()
	b, err := json.Marshal(cacheFile{V: cacheV, Entries: h.entries})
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
	newest := chain[len(chain)-1]
	e := entry{Stamp: st, Info: info, Jobs: lost(chain), Restarted: newest.Kind == statefile.System && newest.Source == "harness" && bytes.HasPrefix(newest.Body, []byte(restarted))}
	if last := statefile.LastStep(chain); last != nil {
		e.Harness = last.Harness
	}
	return e, err
}
