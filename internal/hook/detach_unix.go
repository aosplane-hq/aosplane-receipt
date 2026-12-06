//go:build unix

package hook

import (
	"os/exec"
	"syscall"
)

// command returns a Cmd that runs in its own session, so it outlives the
// hook and the harness's process group.
func command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd
}
