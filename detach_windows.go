package main

import (
	"os"
	"os/exec"
	"syscall"
)

const detachedEnv = "COUCHMOTE_DETACHED"

// detach restarts CouchMote without a console window when it was started
// at login with --background. The first process exits at once, so its
// console window only flashes; the second has no window at all.
func detach(background bool) (bool, error) {
	if !background || os.Getenv(detachedEnv) == "1" {
		return false, nil
	}
	exe, err := executable()
	if err != nil {
		return false, err
	}
	const createNoWindow = 0x08000000
	const createNewProcessGroup = 0x00000200
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Env = append(os.Environ(), detachedEnv+"=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow | createNewProcessGroup}
	if err := cmd.Start(); err != nil {
		return false, err
	}
	return true, cmd.Process.Release()
}
