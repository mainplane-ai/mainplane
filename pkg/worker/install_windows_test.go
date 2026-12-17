package worker

import (
	"errors"
	"os"
	"slices"
	"testing"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc/mgr"
)

// The service restarts at once after its first end and 2 s after each later
// one, and a worker installed with older actions gets these.
func TestSetRecovery(t *testing.T) {
	m, err := mgr.Connect()
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Skip("needs an elevated token")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Disconnect() }()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s, err := m.CreateService("mainplaned-test-recovery", exe, mgr.Config{StartType: mgr.StartManual})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Delete(); _ = s.Close() }()
	old := []mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: restartDelay}}
	if err := s.SetRecoveryActions(old, 0); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := setRecovery(s); err != nil {
			t.Fatal(err)
		}
		as, err := s.RecoveryActions()
		if err != nil {
			t.Fatal(err)
		}
		p, err := s.ResetPeriod()
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(as, recovery) || p != restartReset || as[0].Delay != 0 {
			t.Fatalf("actions %v reset %d", as, p)
		}
	}
}
