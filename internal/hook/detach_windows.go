//go:build windows

package hook

import (
	"os/exec"
	"syscall"
)

// detachedProcess is DETACHED_PROCESS, which package syscall does not export.
const detachedProcess = 0x00000008

// command returns a Cmd with no console in a new process group, so it
// outlives the hook and is not killed with the harness's console.
func command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | detachedProcess,
	}
	return cmd
}
