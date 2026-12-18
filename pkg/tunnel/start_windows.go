package tunnel

import (
	"cmp"
	"fmt"
	"os/exec"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// job holds every cloudflared and kills them when its handle closes, which
// it does only when the harness process ends.
var job = sync.OnceValues(func() (windows.Handle, error) {
	j, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE}}
	if _, err := windows.SetInformationJobObject(j, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		_ = windows.CloseHandle(j)
		return 0, err
	}
	return j, nil
})

// start starts cmd in job, so it dies with the harness.
func start(cmd *exec.Cmd) error {
	j, err := job()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	if herr := cmd.Process.WithHandle(func(h uintptr) { err = windows.AssignProcessToJobObject(j, windows.Handle(h)) }); herr != nil || err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("cloudflared did not join its job: %w", cmp.Or(herr, err))
	}
	return nil
}
