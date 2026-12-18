package tunnel

import (
	"os/exec"
	"syscall"
)

// start starts cmd, which the kernel kills when the calling thread ends, as
// when the harness dies: the caller keeps its OS thread locked until cmd exits.
func start(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	return cmd.Start()
}
