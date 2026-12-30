package coordinator

import (
	"encoding/json"
	"slices"
	"testing"

	"go4.org/netipx"
	"tailscale.com/tailcfg"
	"tailscale.com/types/ipproto"
	"tailscale.com/wgengine/filter"

	"github.com/mainplane-ai/mainplane/pkg/mesh"
	"github.com/mainplane-ai/mainplane/pkg/worker"
)

// testNodes is a mesh of a harness, an admin and workers, named by what they are.
func testNodes() *Coordinator {
	c := &Coordinator{}
	for i, n := range []struct{ name, os string }{{worker.Harness, "linux"}, {worker.Admin, "linux"}, {"srv", "linux"}, {"lin", "linux"}, {"mac", "macOS"}, {"win", "windows"}, {"eph", "linux"}} {
		c.st.Nodes = append(c.st.Nodes, &node{ID: tailcfg.NodeID(i + 1), Name: n.name, Ephemeral: n.name == "eph", Hostinfo: &tailcfg.Hostinfo{OS: n.os}})
	}
	return c
}

// opens is which of ports a may open on b, as b's own engine decides from
// the rules b is sent: all of them, or none when the two are not in each
// other's map.
func opens(t *testing.T, c *Coordinator, a, b string, ports ...uint16) []uint16 {
	t.Helper()
	from, to := c.byName(a), c.byName(b)
	peers, rules := c.access(to)
	back, _ := c.access(from)
	if slices.Contains(peers, from) != slices.Contains(back, to) {
		t.Errorf("%s and %s: only one has the other in its map", a, b)
	}
	if !slices.Contains(peers, from) {
		return nil
	}
	ms, err := filter.MatchesFromFilterRules(rules)
	if err != nil {
		t.Fatal(err)
	}
	var local netipx.IPSetBuilder
	local.AddPrefix(mesh.Prefix)
	all, _ := local.IPSet()
	f := filter.New(ms, nil, all, all, nil, t.Logf)
	var out []uint16
	for _, p := range ports {
		if f.Check(address(from.ID), address(to.ID), p, ipproto.TCP) == filter.Accept {
			out = append(out, p)
		}
	}
	return out
}

func TestAccess(t *testing.T) {
	every := []uint16{22, 445, 2049, 7000, 8080, 9001}
	nfs, smb := []uint16{2049}, []uint16{445}
	drive := func(server string, workers ...string) map[string]Drive {
		return map[string]Drive{"d": {Server: server, Workers: workers}}
	}
	type want struct {
		from, to string
		ports    []uint16
	}
	for _, tc := range []struct {
		name   string
		links  [][2]string
		drives map[string]Drive
		want   []want
	}{
		{"nothing set", nil, nil, []want{
			{"lin", worker.Harness, every}, {worker.Harness, "lin", every}, {"lin", "srv", nil}, {"lin", worker.Admin, nil},
		}},
		{"a drive", nil, drive("srv", "lin", "mac", "win"), []want{
			{"lin", "srv", nfs},
			{"mac", "srv", nfs},
			{"win", "srv", smb},
			{"srv", "lin", nil},
			{"srv", "mac", nil},
			{"srv", "win", nil},
			{"lin", "mac", nil},
			{"eph", "srv", nil},
			{worker.Admin, "srv", nil},
			{"lin", worker.Harness, every},
		}},
		{"a drive for every worker", nil, drive("srv", "*"), []want{
			{"lin", "srv", nfs}, {"win", "srv", smb}, {worker.Admin, "srv", nfs}, {"eph", "srv", nil}, {"lin", "win", nil},
		}},
		{"an ephemeral worker named", nil, drive("srv", "eph"), []want{{"eph", "srv", nfs}, {"srv", "eph", nil}}},
		{"the sessions drive", nil, map[string]Drive{worker.Sessions: {Workers: []string{"mac"}}}, []want{
			{"mac", worker.Admin, nfs}, {worker.Admin, "mac", nil},
		}},
		{"a drive that is refused", nil, drive("mac", "lin"), []want{{"lin", "mac", nil}}},
		{"two drives, one each way", nil, map[string]Drive{"a": {Server: "srv", Workers: []string{"lin"}}, "b": {Server: "lin", Workers: []string{"srv"}}}, []want{
			{"lin", "srv", nfs}, {"srv", "lin", nfs},
		}},
		{"a link", [][2]string{{"lin", "srv"}}, nil, []want{{"lin", "srv", every}, {"srv", "lin", every}, {"mac", "srv", nil}}},
		{"a link beside a drive", [][2]string{{"srv", "lin"}}, drive("srv", "lin", "win"), []want{
			{"lin", "srv", every}, {"srv", "lin", every}, {"win", "srv", smb}, {"srv", "win", nil},
		}},
		{"a link to every worker", [][2]string{{"*", "srv"}}, nil, []want{
			{"mac", "srv", every}, {"srv", "mac", every}, {"eph", "srv", nil}, {"mac", "lin", nil},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testNodes()
			c.Link(tc.links)
			c.SetDrives(tc.drives)
			for _, w := range tc.want {
				if got := opens(t, c, w.from, w.to, every...); !slices.Equal(got, w.ports) {
					t.Errorf("%s opens %v on %s, want %v", w.from, got, w.to, w.ports)
				}
			}
		})
	}
}

// TestFilterSentAgain checks that a node with an open poll gets its packet
// filter when a drive or a node changes it, only then, and that an empty one
// survives the wire.
func TestFilterSentAgain(t *testing.T) {
	c := testNodes()
	srv, sent, host := c.byName("srv"), map[tailcfg.NodeID]uint64{}, ""
	var rules []tailcfg.FilterRule
	step := func(what string, full, want bool) *tailcfg.MapResponse {
		t.Helper()
		r, ok := c.delta(srv, sent, &host, &rules, full)
		if !ok || (r != nil && r.PacketFilters != nil) != want {
			t.Errorf("%s: filter sent %v, want %v", what, !want, want)
		}
		return r
	}
	step("the full map", true, true)
	step("no change", false, false)
	c.SetDrives(map[string]Drive{"d": {Server: "srv", Workers: []string{"lin", "*"}}})
	step("a drive", false, true)
	step("no change", false, false)
	c.byName("win").Removed = true
	step("a client removed", false, true)
	c.SetDrives(nil)
	if r := step("no drive", false, true); len(r.PeersRemoved) != 3 { // admin, lin, mac
		t.Errorf("peers removed with the drive: %v, want 3", r.PeersRemoved)
	}
	c.byName(worker.Harness).Removed = true
	b, err := json.Marshal(step("no peer left", false, true))
	if err != nil {
		t.Fatal(err)
	}
	var got tailcfg.MapResponse
	if err := json.Unmarshal(b, &got); err != nil || got.PacketFilters["base"] == nil {
		t.Errorf("an empty filter is lost on the wire: %s, %v", b, err)
	}
}
