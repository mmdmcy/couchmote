package browser

import (
	"os/exec"
	"syscall"
)

// prepareCommand keeps the browser from inheriting a console window.
func prepareCommand(cmd *exec.Cmd) {
	const createNoWindow = 0x08000000
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
}
