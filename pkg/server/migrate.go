package server

import (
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

// Migrate is a config of an earlier version, brought to this one's, and the
// id each provider's one account got. It is b itself, with no ids, when it is
// of this version.
func Migrate(b []byte) ([]byte, map[string]string, error) {
	var c map[string]json.RawMessage
	var version int
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, nil, err
	}
	if v, ok := c["version"]; ok {
		if err := json.Unmarshal(v, &version); err != nil {
			return nil, nil, fmt.Errorf("version: %w", err)
		}
	}
	if version == configVersion {
		return b, nil, nil
	}
	if version != 0 {
		return nil, nil, fmt.Errorf("the config has version %d and this mainplane-server knows up to %d: it is from a newer release, so update to that one", version, configVersion)
	}
	var ps map[string]map[string]any
	if raw, ok := c["providers"]; ok {
		if err := json.Unmarshal(raw, &ps); err != nil {
			return nil, nil, fmt.Errorf("providers: %w", err)
		}
	}
	ids := map[string]string{}
	for name, p := range ps {
		if p == nil {
			p = map[string]any{}
			ps[name] = p
		}
		if _, ok := p["accounts"]; ok { // written by hand for this version
			continue
		}
		if shape, _ := p["shape"].(string); shape == "" { // v0.5.3 had none
			p["shape"] = name
		}
		ids[name] = accountID(name)
		account := map[string]any{"id": ids[name]}
		if key, ok := p["key"]; ok {
			account["key"] = key
			delete(p, "key")
		}
		p["accounts"] = []any{account}
	}
	var err error
	if c["providers"], err = json.Marshal(ps); err != nil {
		return nil, nil, err
	}
	c["version"] = json.RawMessage(fmt.Sprint(configVersion))
	b, err = json.MarshalIndent(c, "", "  ")
	return b, ids, err
}

// accountID is the id Migrate gives the one account of a v0.6 provider. It is
// of the name, not random, so a migration that stopped midway, or runs again
// on the same old config, finds what it moved. The OpenCode Go providers
// share a key, and so an id.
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
	next, ids, err := Migrate(b)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if ids == nil {
		return nil
	}
	if err := errors.Join(writeSynced(path+".v0", b), writeSynced(path+".tmp", next)); err != nil {
		return fmt.Errorf("the config is from v0.6 and cannot be brought up to date: %w", err)
	}
	dir := filepath.Dir(path)
	for name, id := range ids {
		old, to := filepath.Join(dir, "providers", name), accountDir(dir, name, id)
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
