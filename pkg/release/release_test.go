package release

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

// dl serves files in place of dl.mainplane.ai and counts each fetch.
type dl struct {
	files map[string][]byte
	n     map[string]int
}

func (d dl) RoundTrip(r *http.Request) (*http.Response, error) {
	path := strings.TrimPrefix(r.URL.String(), DL)
	d.n[path]++
	b, ok := d.files[path]
	if !ok {
		return &http.Response{StatusCode: http.StatusNotFound, Status: "404 Not Found", Body: http.NoBody, Request: r}, nil
	}
	return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Body: io.NopCloser(bytes.NewReader(b)), Request: r}, nil
}

// serve makes fetch read release v0.6.10's real signed files from testdata,
// and v0.6.10-bad the same files with one byte of SHA256SUMS changed.
func serve(t *testing.T) dl {
	d := dl{map[string][]byte{}, map[string]int{}}
	for _, f := range []string{"SHA256SUMS", "SHA256SUMS.mldsa.sig", "install.sh"} {
		b, err := os.ReadFile("testdata/v0.6.10/" + f)
		if err != nil {
			t.Fatal(err)
		}
		d.files["v0.6.10/"+f] = b
		d.files["v0.6.10-bad/"+f] = bytes.Clone(b)
	}
	d.files["v0.6.10-bad/SHA256SUMS"][0] ^= 1
	old := http.DefaultClient.Transport
	http.DefaultClient.Transport = d
	t.Cleanup(func() { http.DefaultClient.Transport = old; sums.Clear() })
	return d
}

func TestGetFetchesSumsOnce(t *testing.T) {
	d := serve(t)
	for range 2 {
		if b, err := Get("v0.6.10", "install.sh"); err != nil || !bytes.Equal(b, d.files["v0.6.10/install.sh"]) {
			t.Fatalf("Get = %d bytes, %v", len(b), err)
		}
	}
	if _, err := Get("v0.6.10", "nope"); err == nil || !strings.Contains(err.Error(), "has no nope") {
		t.Fatalf("Get of a file not in SHA256SUMS: %v", err)
	}
	if d.n["v0.6.10/SHA256SUMS"] != 1 || d.n["v0.6.10/SHA256SUMS.mldsa.sig"] != 1 || d.n["v0.6.10/install.sh"] != 2 {
		t.Fatalf("fetches %v", d.n)
	}
}

func TestGetRefusesUnsignedSums(t *testing.T) {
	d := serve(t)
	for range 2 {
		if _, err := Get("v0.6.10-bad", "install.sh"); err == nil || !strings.Contains(err.Error(), "not signed") {
			t.Fatalf("Get with a changed SHA256SUMS: %v", err)
		}
	}
	if d.n["v0.6.10-bad/SHA256SUMS"] != 2 || d.n["v0.6.10-bad/install.sh"] != 0 {
		t.Fatalf("a SHA256SUMS that failed its check was kept: fetches %v", d.n)
	}
}
