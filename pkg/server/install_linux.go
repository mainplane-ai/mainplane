package server

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"regexp"
)

const (
	unitPath = "/etc/systemd/system/mainplane-server.service"
	logs     = "journalctl -u mainplane-server"
)

// KillMode=mixed: a stop signals the harness alone, which ends its steps as
// cut by the shutdown and then its children. Signaled together, a child such
// as claude could die first and fail its session's step.
const unit = `[Unit]
Description=mainplane server
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=%s up %s
User=%s
Restart=always
RestartSec=2
KillMode=mixed

[Install]
WantedBy=multi-user.target
`

// start runs the harness at every boot: a systemd unit, as the operator. Logs
// are in journalctl -u mainplane-server.
func start() error {
	u, err := operator()
	if err != nil {
		return err
	}
	if err := os.WriteFile(unitPath, fmt.Appendf(nil, unit, bin, Conf, u.Username), 0o644); err != nil {
		return err
	}
	if err := run("systemctl", "daemon-reload"); err != nil {
		return err
	}
	if err := run("systemctl", "enable", "mainplane-server"); err != nil {
		return err
	}
	if err := stop(); err != nil {
		return err
	}
	if err := own(u, Dir); err != nil {
		return err
	}
	return restart()
}

// rewrite brings an installed unit to this release's, as the same user, for
// update, and reloads it even when unchanged: a reload that failed before is
// tried again. Drop-ins in mainplane-server.service.d stay as they are.
func rewrite() error {
	old, err := os.ReadFile(unitPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	m := regexp.MustCompile(`(?m)^User=(.+)$`).FindSubmatch(old)
	if m == nil {
		return fmt.Errorf("%s has no User=", unitPath)
	}
	if err := os.WriteFile(unitPath, fmt.Appendf(nil, unit, bin, Conf, m[1]), 0o644); err != nil {
		return err
	}
	return run("systemctl", "daemon-reload")
}

// stop stops the harness; none installed is fine.
func stop() error {
	if _, err := os.Stat(unitPath); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return run("systemctl", "stop", "mainplane-server")
}

func restart() error { return run("systemctl", "restart", "mainplane-server") }

// unregister stops the harness and removes its unit; none installed is fine.
// A stop that fails is an error, since the harness would run on.
func unregister() error {
	if _, err := os.Stat(unitPath); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err := run("systemctl", "disable", "--now", "mainplane-server"); err != nil {
		return err
	}
	if err := os.Remove(unitPath); err != nil {
		return err
	}
	return run("systemctl", "daemon-reload")
}
