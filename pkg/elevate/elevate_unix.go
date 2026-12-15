//go:build !windows

package elevate

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
)

// ran, then a file the child removes as it starts, lead the elevated child's
// args. sudo exits 1 both when it refuses and when the child does, and the
// file left behind tells a sudo that never ran the child.
const ran = "--ran"

func init() {
	if len(os.Args) > 2 && os.Args[1] == ran {
		_ = os.Remove(os.Args[2])
		os.Args = append(os.Args[:1], os.Args[3:]...)
	}
}

// Is says whether this process is root.
func Is() bool { return os.Geteuid() == 0 }

// Run runs this binary with args under sudo, which asks for the password in
// this terminal, and returns its exit code. A sudo that never ran the child is
// 1, with a line that says so, and returns, so the caller's cleanup runs.
func Run(args ...string) int {
	exe, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	f, err := os.CreateTemp("", "mainplane-elevate-*")
	if err != nil {
		log.Fatal(err)
	}
	_ = f.Close()
	defer func() { _ = os.Remove(f.Name()) }()
	cmd := exec.Command("sudo", append([]string{exe, ran, f.Name()}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if _, err := os.Stat(f.Name()); err == nil {
			fmt.Fprintf(os.Stderr, "%s needs root, and sudo did not run it.\n", name(args))
		}
		return exit.ExitCode()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s needs root: %v\n", name(args), err)
		return 1
	}
	return 0
}
