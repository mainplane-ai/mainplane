package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"github.com/mainplane-ai/mainplane/pkg/api"
	"github.com/mainplane-ai/mainplane/pkg/auth"
	"github.com/mainplane-ai/mainplane/pkg/release"
)

// announceKey begins the name of the api key this command adds to its
// harness's store for the one call that announces an update, and revokes
// after. A random end keeps it from any key a user named.
const announceKey = "mainplane-server-update-"

// A harness that does not answer the announcement in this long is down or
// stuck: the update goes on without it.
const announceTime = 10 * time.Second

// Update makes the installed harness release v, the newest stable release
// when v is empty, prints what the changelog says changed, and restarts it.
// Workers follow at their next hello, so one command updates the fleet.
func Update(v string) error {
	out, err := exec.Command(bin, "version").Output()
	if err != nil {
		return fmt.Errorf("no installed harness at %s: %w", bin, err)
	}
	cur := string(bytes.TrimSpace(out))
	if v == "" {
		if v, err = release.Latest(); err != nil {
			return err
		}
	}
	if v == cur {
		fmt.Printf("mainplane-server is %s\n", v)
		return nil
	}
	log, err := release.Get(v, "CHANGELOG.md")
	if err != nil {
		return err
	}
	// A failure takes the notice back whether or not it got there: a call
	// that timed out may still have made it.
	announce(v)
	if err := release.Install(bin, "mainplane-server", v); err != nil {
		announce("")
		return err
	}
	fmt.Printf("mainplane-server %s -> %s\n\n%s", cur, v, notes(string(log), cur))
	if err := restart(); err != nil {
		announce("")
		return err
	}
	return nil
}

// announce has the running harness tell its connectors and workers that it
// restarts to become v, or with v empty that it does not, and reports whether
// it did, so the update goes on either way. The call takes a key of the harness's store, as every call does:
// this command, as root, adds one for it and revokes it after. A harness that
// is not running, or does not answer, is no reason to stop the update: its
// clients then see the restart as they always did.
func announce(v string) {
	err := func() error {
		c, err := Load(Conf)
		if err != nil {
			return err
		}
		store, name, secret := Auth(Dir), announceKey+strings.ToLower(rand.Text()[:8]), rand.Text()
		if err := store.Add(auth.Key, name, secret); err != nil {
			return err
		}
		defer func() {
			if err := store.Revoke(auth.Key, name); err != nil {
				fmt.Printf("revoke the api key %s by hand, with mainplane-server key revoke %s: %v\n", name, name, err)
			}
		}()
		b, err := json.Marshal(map[string]string{"announce": v})
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), announceTime)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+c.HTTP+api.SettingsPath, bytes.NewReader(b))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+secret)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNoContent {
			return fmt.Errorf("POST %s: %s", api.SettingsPath, resp.Status)
		}
		return nil
	}()
	if err != nil {
		fmt.Printf("the running harness was not told of the update: %v\n", err)
	}
}

// notes is the changelog's sections above release cur's, and cur's own when
// cur is a candidate for it. A changelog without cur's section, from an older
// release or against a local build, gives none.
func notes(log, cur string) string {
	base, _, rc := strings.Cut(cur, "-")
	end := strings.Index(log, "\n## "+base+"\n") + 1
	if end == 0 {
		return ""
	}
	if rc {
		if j := strings.Index(log[end:], "\n## "); j >= 0 {
			end += j + 1
		} else {
			end = len(log)
		}
	}
	return log[strings.Index(log, "\n## ")+1 : end]
}
