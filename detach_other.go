//go:build !windows

package main

// detach does nothing outside Windows: a desktop autostart entry already
// runs without a terminal.
func detach(background bool) (bool, error) { return false, nil }
