package mesh

import (
	"net/netip"
	"testing"

	"tailscale.com/tailcfg"
	"tailscale.com/types/netmap"
)

func TestBlockShortNames(t *testing.T) {
	node := func(name, ip string) tailcfg.NodeView {
		return (&tailcfg.Node{Name: name, Addresses: []netip.Prefix{netip.MustParsePrefix(ip + "/128")}}).View()
	}
	nm := &netmap.NetworkMap{
		SelfNode: node("pve-node1", "fd00::10"),
		Peers:    []tailcfg.NodeView{node("PVE-Node2", "fd00::11"), node("admin", "fd00::12")},
		Domain:   "home",
	}
	rest := "127.0.0.1 localhost\n192.0.2.11 pve-node2.example.org pve-node2 # LAN\n# 192.0.2.12 admin\n"
	got := block(nm, used(rest, "PVE-NODE1.example.org"))
	want := begin + "\n" +
		"fd00::10 pve-node1--home.mainplane.net\n" + // own host name
		"fd00::11 PVE-Node2--home.mainplane.net\n" + // a line outside the block has it
		"fd00::12 admin--home.mainplane.net admin\n" + // no conflict: a comment is no line
		end + "\n"
	if got != want {
		t.Errorf("block:\n%s\nwant:\n%s", got, want)
	}
}
