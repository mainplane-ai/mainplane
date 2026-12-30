package server

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// configVersion is the config's shape. A config with none is version 0, from
// v0.6: each provider had one key, or one sign-in in providers/<name>.
// Migrate brings it to 1, accounts, and goes in v1.0 with same's rule for a
// session that names no account.
const configVersion = 1

// Migrate reads a config of this version or an earlier one, brought to this
// one's, and says if it was old.
func Migrate(b []byte) (c Config, old bool, err error) {
	var v0 struct {
		Providers map[string]struct{ Key string }
	}
	err = cmp.Or(json.Unmarshal(b, &c), json.Unmarshal(b, &v0))
	if c.Version != 0 && c.Version != configVersion {
		return c, false, fmt.Errorf("the config has version %d and this mainplane-server knows up to %d: it is from a newer release, so update to that one", c.Version, configVersion)
	}
	if err != nil || c.Version == configVersion {
		return c, false, err
	}
	for name, p := range c.Providers {
		p.Shape = cmp.Or(p.Shape, name) // v0.5.3 had none
		if len(p.Accounts) == 0 {       // else written by hand for this version
			p.Accounts = []Account{{ID: accountID(name), Key: v0.Providers[name].Key}}
		}
		c.Providers[name] = p
	}
	c.Version = configVersion
	return c, true, nil
}

// accountID is the id of a v0.6 provider's one account, and of a new
// provider's first. It is of the name, not random, so a migration that stopped
// midway, or runs again on the same old config, finds what it moved. The
// OpenCode Go providers share a key, and so an id.
func accountID(name string) string {
	if strings.HasPrefix(name, "opencode-go") {
		name = "opencode-go"
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(name)))[:8]
}

// migrate brings the config at path, and the sign-ins beside it, to this
// version; LoadAgents does the agents. The old config stays as config.json.v0.
// The new one is written first, so a full disk stops it before anything moved,
// and takes its place last, so one that stopped midway runs again.
func migrate(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	c, old, err := Migrate(b)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if !old {
		return nil
	}
	next, err := json.MarshalIndent(c, "", "  ")
	if err := errors.Join(err, writeSynced(path+".v0", b), writeSynced(path+".tmp", next)); err != nil {
		return fmt.Errorf("the config is from v0.6 and cannot be brought up to date: %w", err)
	}
	dir := filepath.Dir(path)
	for name := range c.Providers {
		old, to := filepath.Join(dir, "providers", name), accountDir(dir, name, accountID(name))
		_, gone := os.Stat(old)
		_, none := os.Stat(to)
		// Nothing is ever deleted. One moved before a stop, or before a way
		// back to v0.6, stays: v0.6 may have made an empty one since.
		if errors.Is(gone, fs.ErrNotExist) || none == nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return err
		}
		if err := os.Rename(old, to); err != nil {
			return err
		}
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		return err
	}
	log.Printf("server: %s: each provider now has accounts; the config before is %s.v0", path, path)
	return nil
}
