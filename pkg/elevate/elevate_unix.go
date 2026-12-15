//go:build !windows

package elevate

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ran, then a file the child removes as it starts, end the elevated child's
// args, so a sudoers rule on the leading args still matches. sudo exits 1
// both when it refuses and when the child does, and the file left behind
// tells a sudo that never ran the child.
const (
	ran    = "--ran"
	marker = "mainplane-elevate-"
)

func init() {
	if n := len(os.Args); n > 2 && os.Args[n-2] == ran && strings.HasPrefix(filepath.Base(os.Args[n-1]), marker) {
		_ = os.Remove(os.Args[n-1])
		os.Args = os.Args[:n-2]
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
	f, err := os.CreateTemp("", marker+"*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s needs root: %v\n", name(args), err)
		return 1
	}
	_ = f.Close()
	defer func() { _ = os.Remove(f.Name()) }()
	cmd := exec.Command("sudo", append(append([]string{exe}, args...), ran, f.Name())...)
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
