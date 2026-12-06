//go:build !windows

package audio

// New returns the controller for this system.
func New() Controller { return NewPactl() }
