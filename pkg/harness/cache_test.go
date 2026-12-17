package harness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/mainplane-ai/mainplane/pkg/api"
	"github.com/mainplane-ai/mainplane/pkg/statefile"
)

// A start takes an agent from the restart cache while its file has the stamp
// it was read at, and reads the file when it changed, is new, or its entry is
// bad. What it takes is what a read of the file gives.
func TestAgentCache(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sessions"), 0o755); err != nil {
		t.Fatal(err)
	}
	start := func() *Harness {
		h := &Harness{Sessions: statefile.Sessions{Dir: filepath.Join(dir, "sessions")}, Agents: filepath.Join(dir, "agents")}
		if err := h.LoadAgents(); err != nil {
			t.Fatal(err)
		}
		return h
	}
	agent := func(id, live string) api.Agent {
		return api.Agent{ID: id, Sessions: []string{live}, Config: api.AgentConfig{Conf: statefile.Conf{Model: "m", Params: map[string]json.RawMessage{"p": json.RawMessage(`{"a": [1, 2]}`)}}}}
	}
	save := func(h *Harness, a api.Agent) {
		if err := h.save(a); err != nil {
			t.Fatal(err)
		}
	}
	live := func(h *Harness, id string) string {
		a, err := h.Agent(id)
		if err != nil {
			return "none"
		}
		return a.Live()
	}

	h := start()
	for _, id := range []string{"a", "b", "c", "d"} {
		save(h, agent(id, id+"1"))
	}
	h.SaveCache()
	h = start()
	if len(h.agents) != 4 {
		t.Fatalf("%d agents from the cache", len(h.agents))
	}
	for id, a := range h.agents {
		b, err := os.ReadFile(filepath.Join(h.Agents, id+".json"))
		var f api.Agent
		if err == nil {
			err = json.Unmarshal(b, &f)
		}
		if err != nil || !reflect.DeepEqual(a, f) {
			t.Fatalf("agent %s from the cache %+v, from its file %+v: %v", id, a, f, err)
		}
	}

	b, err := os.ReadFile(h.cachePath())
	var c cacheFile
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	if err != nil {
		t.Fatal(err)
	}
	tamper := func(id string, a api.Agent) {
		f := c.Agents[id]
		if f.File, err = json.Marshal(a); err != nil {
			t.Fatal(err)
		}
		c.Agents[id] = f
	}
	tamper("a", agent("a", "cached")) // its stamp holds: a start that says "cached" did not read the file
	tamper("c", agent("x", "cached")) // a bad entry: the start reads the file
	if b, err = json.Marshal(c); err == nil {
		err = os.WriteFile(h.cachePath(), b, 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	save(h, agent("b", "b2"))
	save(h, agent("e", "e1"))
	if err := os.Remove(filepath.Join(h.Agents, "d.json")); err != nil {
		t.Fatal(err)
	}
	h = start()
	for id, want := range map[string]string{"a": "cached", "b": "b2", "c": "c1", "d": "none", "e": "e1"} {
		if got := live(h, id); got != want {
			t.Fatalf("agent %s live in %s, want %s", id, got, want)
		}
	}
	if len(h.agentFiles) != 4 || h.agentFiles["d"].File != nil {
		t.Fatalf("cache of agents: %d", len(h.agentFiles))
	}
}
