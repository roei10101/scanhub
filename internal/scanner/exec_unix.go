//go:build unix

package scanner

import (
	"os/exec"
	"syscall"
)

// configureProcess runs the scanner in its own process group and kills
// the whole group on cancel. injecteval is a Python entry point that may
// spawn children; killing only the direct child would leave them behind.
func configureProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
