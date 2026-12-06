// Package audio reads and sets the TV's output volume: through the Windows
// Core Audio API on Windows, through pactl (PulseAudio or PipeWire)
// elsewhere.
package audio

import "fmt"

// State is the volume part of the remote's state.
type State struct {
	Available bool   `json:"available"`
	Percent   int    `json:"percent"`
	Muted     bool   `json:"muted"`
	Error     string `json:"error,omitempty"`
}

// Controller changes the default output device's volume.
type Controller interface {
	Status() State
	SetVolume(percent int) error
	ToggleMute() error
	// Check describes the volume backend, or why it does not work.
	Check() (string, error)
}

// ValidPercent reports whether p is a volume from 0 to 100.
func ValidPercent(p int) bool { return p >= 0 && p <= 100 }

func errPercent(p int) error { return fmt.Errorf("volume %d is outside 0 to 100", p) }

func unavailable(err error) State { return State{Error: err.Error()} }
