package mesh

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"tailscale.com/tailcfg"
	"tailscale.com/types/netmap"
)

// Names come from a block in the hosts file, which every OS reads before
// DNS, so no resolver is touched. Other tools' lines stay as they are.
const (
	begin = "# mainplane begin"
	end   = "# mainplane end"
	// Every long name is one label under it: one wildcard covers them all.
	Domain = "mainplane.net"
	// A rename Windows refuses for a moment is tried again for up to a
	// second; Tailscale's own hosts writer retries for the same reason.
	renameTries = 20
	renameWait  = 50 * time.Millisecond
)

// blockLines finds the block from its begin line to its end line. Tailscale
// on Windows writes every line of the hosts file outside its own section
// again with CRLF, the block's too.
var blockLines = regexp.MustCompile("(?ms)^" + begin + "\r?\n.*?^" + end + "\r?(?:\n|\\z)")

func hostsPath() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(os.Getenv("SystemRoot"), "System32", "drivers", "etc", "hosts")
	}
	return "/etc/hosts"
}

// Long is the long name of the node name in project.
func Long(name, project string) string { return name + "--" + project + "." + Domain }

// block is a line for every node in nm, this one too: its address, its
// long name, and its name unless used has it. The long name comes first: the
// first name is the canonical one, and macOS 26.6 resolves a name through its
// canonical one, so a short name that DNS also knows, such as a Tailscale
// MagicDNS name, would give the long name that address too.
func block(nm *netmap.NetworkMap, used map[string]bool) string {
	if nm == nil {
		return ""
	}
	var b strings.Builder
	for _, n := range append([]tailcfg.NodeView{nm.SelfNode}, nm.Peers...) {
		if n.Valid() && n.Addresses().Len() > 0 {
			fmt.Fprintf(&b, "%s %s", n.Addresses().At(0).Addr(), Long(n.Name(), nm.Domain))
			if !used[strings.ToLower(n.Name())] {
				fmt.Fprintf(&b, " %s", n.Name())
			}
			b.WriteString("\n")
		}
	}
	return begin + "\n" + b.String() + end + "\n"
}

// used is, in lower case, the short form of host and every name in rest,
// the hosts file outside the block. A short name in the block must not give
// one of them a second address: a resolver can put the mesh address first,
// and a service that resolves its own host name then uses it (#471).
func used(rest, host string) map[string]bool {
	t := map[string]bool{}
	if h, _, _ := strings.Cut(host, "."); h != "" {
		t[strings.ToLower(h)] = true
	}
	for _, l := range strings.Split(rest, "\n") {
		l, _, _ = strings.Cut(l, "#")
		if f := strings.Fields(l); len(f) > 1 {
			for _, n := range f[1:] {
				t[strings.ToLower(n)] = true
			}
		}
	}
	return t
}

// hosts puts the block of nm in the hosts file in place of the block there,
// or removes the block when nm is nil. The new file replaces the old in one
// rename, so no reader sees it half written.
func hosts(nm *netmap.NetworkMap) error {
	f := hostsPath()
	fi, err := os.Stat(f)
	if err != nil {
		return err
	}
	old, err := os.ReadFile(f)
	if err != nil {
		return err
	}
	s := blockLines.ReplaceAllString(string(old), "")
	// Leaving needs no host name: a failed lookup must not keep the block.
	blk := ""
	if nm != nil {
		host, err := os.Hostname()
		if err != nil {
			return err
		}
		blk = block(nm, used(s, host))
	}
	if blk != "" && s != "" && !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	if s += blk; s == string(old) {
		return nil
	}
	// The new file takes the old one's mode and owner: the umask narrows
	// WriteFile's mode, and a worker started under umask 077 made the hosts
	// file 0600, which no user process could read.
	if err := os.WriteFile(f+".mainplane", []byte(s), 0o644); err != nil {
		return err
	}
	if err := chown(f+".mainplane", fi); err != nil {
		return err
	}
	if err := os.Chmod(f+".mainplane", fi.Mode()); err != nil {
		return err
	}
	// Windows refuses the rename while another process has the file open,
	// as its DNS client and antivirus do for a moment after each change.
	for range renameTries - 1 {
		if os.Rename(f+".mainplane", f) == nil {
			return nil
		}
		time.Sleep(renameWait)
	}
	return os.Rename(f+".mainplane", f)
}
