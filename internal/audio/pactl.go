package audio

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// Pactl controls the default sink through the pactl command.
type Pactl struct {
	// Run executes pactl; tests replace it.
	Run func(args ...string) ([]byte, error)
}

// NewPactl returns a controller that runs the real pactl.
func NewPactl() *Pactl {
	return &Pactl{Run: func(args ...string) ([]byte, error) {
		cmd := exec.Command("pactl", args...)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			if msg := strings.TrimSpace(stderr.String()); msg != "" {
				return nil, fmt.Errorf("pactl: %s", msg)
			}
			return nil, fmt.Errorf("pactl: %w", err)
		}
		return out, nil
	}}
}

func (p *Pactl) Status() State {
	volume, err := p.Run("get-sink-volume", "@DEFAULT_SINK@")
	if err != nil {
		return unavailable(err)
	}
	mute, err := p.Run("get-sink-mute", "@DEFAULT_SINK@")
	if err != nil {
		return unavailable(err)
	}
	percent, ok1 := ParsePactlPercent(string(volume))
	muted, ok2 := ParsePactlMute(string(mute))
	if !ok1 || !ok2 {
		return unavailable(errors.New("pactl returned an unrecognized sink status"))
	}
	return State{Available: true, Percent: percent, Muted: muted}
}

func (p *Pactl) SetVolume(percent int) error {
	if !ValidPercent(percent) {
		return errPercent(percent)
	}
	_, err := p.Run("set-sink-volume", "@DEFAULT_SINK@", strconv.Itoa(percent)+"%")
	return err
}

func (p *Pactl) ToggleMute() error {
	_, err := p.Run("set-sink-mute", "@DEFAULT_SINK@", "toggle")
	return err
}

func (p *Pactl) Check() (string, error) {
	out, err := p.Run("--version")
	if err != nil {
		return "", err
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	return line, nil
}

// ParsePactlPercent finds the first "NN%" in pactl get-sink-volume output.
func ParsePactlPercent(out string) (int, bool) {
	for _, field := range strings.Fields(out) {
		if n, ok := strings.CutSuffix(field, "%"); ok {
			if v, err := strconv.Atoi(n); err == nil && v >= 0 {
				return min(v, 100), true
			}
		}
	}
	return 0, false
}

// ParsePactlMute reads pactl get-sink-mute output.
func ParsePactlMute(out string) (bool, bool) {
	lower := strings.ToLower(out)
	switch {
	case strings.Contains(lower, "mute: yes"):
		return true, true
	case strings.Contains(lower, "mute: no"):
		return false, true
	}
	return false, false
}
