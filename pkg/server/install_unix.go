//go:build !windows

package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"

	"github.com/mainplane-ai/mainplane/pkg/release"
	"github.com/mainplane-ai/mainplane/pkg/worker"
)

const bin = "/usr/local/bin/mainplane-server"

// Up runs the harness until SIGINT or SIGTERM, which systemd and launchd
// send to stop it.
func Up(path string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return Harness(ctx, path)
}

// Uninstall stops the harness and removes its service and binary, and the
// worker admin. Dir stays: it holds the sessions.
func Uninstall() error {
	if err := unregister(); err != nil {
		return err
	}
	if err := uninstallAdmin(); err != nil {
		return err
	}
	// worker.Bin, its .new and asides too: the worker uninstalls itself with its own code, which a
	// release before Aside's names, one still following the harness, or an install cut short leaves.
	for _, f := range slices.Concat([]string{bin, bin + ".new", worker.Bin, worker.Bin + ".new"}, release.Asides(bin), release.Asides(worker.Bin)) {
		if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// prepare makes Dir, which only root and the operator may read: the config
// in it holds the provider keys. Root writes in it next, so until start gives
// it back Dir is root's, and a link in it, which only the operator could have
// made, is refused: root would write through it.
func prepare() error {
	if err := os.MkdirAll(Dir, 0o700); err != nil {
		return err
	}
	if err := os.Lchown(Dir, 0, 0); err != nil {
		return err
	}
	if err := os.Chmod(Dir, 0o700); err != nil {
		return err
	}
	return filepath.WalkDir(Dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s is a link, which the server never makes; remove it", p)
		}
		return err
	})
}

// handBack gives Dir back to the operator after an install that failed.
func handBack() error {
	u, err := operator()
	if err != nil {
		return err
	}
	return own(u, Dir)
}

// operator is the user who ran sudo, or root in a root shell with no sudo.
// The harness runs as them, since it needs no root, and Dir is theirs: so
// every file the harness makes is theirs too, and admin, whose code runs as
// them, reads and edits the config and keys without sudo.
func operator() (*user.User, error) {
	return user.Lookup(cmp.Or(os.Getenv("SUDO_USER"), "root"))
}

// agents writes admin's AGENTS.md in the operator's scratch, as theirs, so
// admin edits it.
func agents() error {
	u, err := operator()
	if err != nil {
		return err
	}
	p := filepath.Join(u.HomeDir, ".mainplane", "AGENTS.md")
	wrote, err := writeAgents(p)
	if err != nil || !wrote {
		return err
	}
	return own(u, p)
}

// own gives path and all in it to u. The harness is stopped, so it writes
// nothing as root behind.
func own(u *user.User, path string) error {
	uid, _ := strconv.Atoi(u.Uid)
	gid, _ := strconv.Atoi(u.Gid)
	return filepath.WalkDir(path, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(p, uid, gid)
	})
}
