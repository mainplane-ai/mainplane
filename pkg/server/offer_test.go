package server

import "testing"

func TestOffer(t *testing.T) {
	for _, c := range [][3]string{ // the latest release, this one, the one to offer
		{"v0.6.16", "v0.7.0-rc.2", "v0.7.0-rc.2"},
		{"v0.7.0", "v0.7.0-rc.2", "v0.7.0"},
		{"v0.7.0", "v0.7.0", "v0.7.0"},
		{"v0.7.0", "dev", "dev"},
		{"", "v0.7.0", ""},
	} {
		if got := offer(c[0], c[1]); got != c[2] {
			t.Errorf("offer(%q, %q) = %q, not %q", c[0], c[1], got, c[2])
		}
	}
}
