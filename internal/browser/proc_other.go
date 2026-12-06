//go:build !windows

package browser

import "os/exec"

func prepareCommand(cmd *exec.Cmd) {}
