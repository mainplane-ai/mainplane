//go:build !darwin

package mesh

import "tailscale.com/net/tstun"

// catching is for the macOS relay alone.
type catching struct{}

func (*catching) hook(*tstun.Wrapper) {}
