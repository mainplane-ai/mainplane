//go:build !linux && !windows

package tunnel

import "os/exec"

func start(cmd *exec.Cmd) error { return cmd.Start() }
