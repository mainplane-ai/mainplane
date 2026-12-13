// Package pointer is how a worker or connector finds its harness from the
// key its token carries, or the network name a person types. pointer.mainplane.ai
// maps the key to the harness's current URL, signed by the key, and a name to
// the key that claimed it. Neither the pointer nor the URL is trusted: the
// harness at the URL proves the key before any secret goes there, and a name
// leads only to a device code exchange that a wrong key cannot finish.
//
//	PUT pointer.mainplane.ai/<key>         {url, seq, sig}  sig over "<key> <url> <seq>"
//	PUT pointer.mainplane.ai/name/<name>   {key, seq, sig}  sig over "name <name> <key> <seq>"
//	GET <url>/id?nonce=<n>                 {url, sig,       sig over "id <url> <n>"
//	                                        noise}          noise over "noise <coordinator's Noise key>"
package pointer

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"time"
)

const api = "https://pointer.mainplane.ai/"

// The pointer and a harness answer in well under this; one that has not is
// down, and a worker should try again rather than hang.
var client = http.Client{Timeout: 10 * time.Second}

// A claim touches two to four storage objects on the pointer, one after the
// other. Starting one now and then takes seconds, so a claim can pass the
// timeout and still land, and a harness install fails on a failed claim: a
// claim tries again after a timeout, with a new seq.
const claimTries = 3

type record struct {
	URL   string `json:"url"`
	Seq   int64  `json:"seq,omitempty"` // a proof has none
	Sig   string `json:"sig"`
	Noise string `json:"noise,omitempty"` // only a proof has one
}

// Key is the harness key kept in file, made there the first time. Only its
// owner may read it: whoever has it can move the harness's workers.
func Key(file string) (ed25519.PrivateKey, error) {
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		_, k, err := ed25519.GenerateKey(nil)
		if err != nil {
			return nil, err
		}
		return k, os.WriteFile(file, k.Seed(), 0o600)
	}
	if err != nil {
		return nil, err
	}
	if len(b) != ed25519.SeedSize {
		return nil, fmt.Errorf("%s is not a harness key", file)
	}
	return ed25519.NewKeyFromSeed(b), nil
}

// Encode is k's public half as tokens and the pointer carry it.
func Encode(k ed25519.PrivateKey) string {
	return base64.RawURLEncoding.EncodeToString(k.Public().(ed25519.PublicKey))
}

func sign(k ed25519.PrivateKey, msg string) string {
	return base64.RawURLEncoding.EncodeToString(ed25519.Sign(k, []byte(msg)))
}

func decode(key string) (ed25519.PublicKey, error) {
	pub, err := base64.RawURLEncoding.DecodeString(key)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("%q is not a harness key", key)
	}
	return pub, nil
}

func verify(key, msg, sig string) error {
	pub, err := decode(key)
	if err != nil {
		return err
	}
	s, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || !ed25519.Verify(pub, []byte(msg), s) {
		return errors.New("the signature does not verify against the harness key")
	}
	return nil
}

func recordMsg(key, url string, seq int64) string { return fmt.Sprintf("%s %s %d", key, url, seq) }

// idMsg is what a harness signs to prove its key. The prefix keeps a proof
// from ever reading as a record, which starts with the key.
func idMsg(url, nonce string) string { return "id " + url + " " + nonce }

// noiseMsg is what a harness signs to vouch for its coordinator's Noise key.
// It needs no nonce or URL: only the holder of the Noise key's private half
// can finish a Noise handshake, so a replayed signature gains nothing.
func noiseMsg(noise string) string { return "noise " + noise }

var (
	ErrTaken    = errors.New("network name is taken") // another harness holds it
	errNotFound = errors.New("404 Not Found")
)

// Publish puts url on the pointer as the URL of k's harness. seq is the time,
// so the harness keeps no counter.
func Publish(ctx context.Context, k ed25519.PrivateKey, url string) error {
	key, seq := Encode(k), time.Now().UnixMilli()
	return put(ctx, api+key, record{URL: url, Seq: seq, Sig: sign(k, recordMsg(key, url, seq))})
}

// Claim makes name the network name of k's harness, in place of the one it
// had, which is then free. A name another harness holds is ErrTaken.
func Claim(ctx context.Context, k ed25519.PrivateKey, name string) error {
	var err error
	for range claimTries {
		key, seq := Encode(k), time.Now().UnixMilli()
		msg := fmt.Sprintf("name %s %s %d", name, key, seq)
		err = put(ctx, api+"name/"+name, map[string]any{"key": key, "seq": seq, "sig": sign(k, msg)})
		if ne := net.Error(nil); !errors.As(err, &ne) || !ne.Timeout() {
			return err
		}
	}
	return err
}

// Named is the key of the harness that holds network name. It is a hint, as
// the URL is: a device code exchange with a harness that holds another key
// fails.
func Named(ctx context.Context, name string) (string, error) {
	var r struct{ Key string }
	err := get(ctx, api+"name/"+name, &r)
	if errors.Is(err, errNotFound) {
		return "", fmt.Errorf("no network named %s", name)
	}
	return r.Key, err
}

func put(ctx context.Context, url string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, bytes.NewReader(b))
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ = io.ReadAll(resp.Body)
	switch {
	case resp.StatusCode == http.StatusConflict && bytes.Contains(b, []byte("is taken")):
		return ErrTaken
	case resp.StatusCode == http.StatusBadRequest: // a name it refuses, and why
		return errors.New(string(bytes.TrimSpace(b)))
	case resp.StatusCode != http.StatusNoContent:
		return fmt.Errorf("PUT %s: %s: %s", url, resp.Status, b)
	}
	return nil
}

// Find is where the harness with key is: cached, when it proves the key
// there, else the URL on the pointer, once it proves the key there.
func Find(ctx context.Context, key, cached string) (string, error) {
	if _, err := decode(key); err != nil {
		return "", err
	}
	if cached != "" && Prove(ctx, key, cached) == nil {
		return cached, nil
	}
	var r record
	if err := get(ctx, api+key, &r); errors.Is(err, errNotFound) {
		return "", errors.New("the pointer has no URL for this harness: it is gone, or has been down for 30 days")
	} else if err != nil {
		return "", err
	}
	if err := verify(key, recordMsg(key, r.URL, r.Seq), r.Sig); err != nil {
		return "", fmt.Errorf("the pointer's record: %w", err)
	}
	return r.URL, why(Prove(ctx, key, r.URL))
}

// why names what most likely failed at the harness URL the pointer gave. The
// pointer answered, so this machine is online.
func why(err error) error {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var st Status
	var op *net.OpError
	var ne net.Error
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err // slow, which says nothing of the URL
	case errors.As(err, &dns):
		return fmt.Errorf("this machine cannot resolve the harness URL: its tunnel is gone, or this machine's DNS does not know the name, which every device needs: %w", err)
	case errors.As(err, &cert):
		return fmt.Errorf("the harness URL's certificate is not trusted here; it needs one every device trusts, such as Let's Encrypt's: %w", err)
	case errors.As(err, &st) && st == 530:
		return fmt.Errorf("the harness's Cloudflare tunnel is not connected: the harness is down, or its cloudflared cannot reach Cloudflare: %w", err)
	case errors.As(err, &st) && st >= 500:
		return fmt.Errorf("the proxy or tunnel at the harness URL cannot reach the harness on its loopback port: %w", err)
	case errors.As(err, &op), errors.As(err, &ne) && ne.Timeout():
		return fmt.Errorf("nothing answers at the harness URL; is the harness, or its proxy or tunnel, running? %w", err)
	}
	return err
}

// Prove is nil when the harness at url holds key. It signs a fresh nonce with
// the URL it knows itself by, which must be url: a host that relays another
// harness's answer fails. On loopback the harness is on this machine and
// knows itself by its tunnel's URL, or by none before the tunnel is up.
func Prove(ctx context.Context, key, url string) error {
	_, err := prove(ctx, key, url)
	return err
}

// ProveNoise is nil when the harness at url holds key and vouches for noise
// as its coordinator's Noise key.
func ProveNoise(ctx context.Context, key, url, noise string) error {
	r, err := prove(ctx, key, url)
	if err != nil {
		return err
	}
	if err := verify(key, noiseMsg(noise), r.Noise); err != nil {
		return fmt.Errorf("%s: Noise key %s: %w", url, noise, err)
	}
	return nil
}

func prove(ctx context.Context, key, url string) (record, error) {
	nonce := rand.Text()
	var r record
	if err := get(ctx, url+"/id?nonce="+nonce, &r); err != nil {
		return r, err
	}
	if r.URL != url && !loopback(url) {
		return r, fmt.Errorf("%s says it is %s", url, r.URL)
	}
	if err := verify(key, idMsg(r.URL, nonce), r.Sig); err != nil {
		return r, fmt.Errorf("%s: %w", url, err)
	}
	return r, nil
}

// ID answers a proof for the harness with k, now reached at url(), whose
// coordinator has the Noise key noise.
func ID(k ed25519.PrivateKey, url func() string, noise string) http.Handler {
	ns := sign(k, noiseMsg(noise))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := url()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(record{URL: u, Sig: sign(k, idMsg(u, r.URL.Query().Get("nonce"))), Noise: ns})
	})
}

func get(ctx context.Context, url string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("GET %s: %w", url, errNotFound)
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("GET %s: %w: %s", url, Status(resp.StatusCode), bytes.TrimSpace(b))
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

// Status is an HTTP status a GET got in place of 200.
type Status int

func (s Status) Error() string { return fmt.Sprintf("%d %s", s, http.StatusText(int(s))) }
