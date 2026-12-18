package tunnel

import (
	"os/exec"
	"syscall"
)

// start starts cmd, which the kernel kills if the harness dies first.
func start(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	return cmd.Start()
}
