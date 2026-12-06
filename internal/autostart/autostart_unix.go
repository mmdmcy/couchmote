//go:build !windows

package autostart

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func desktopPath() (string, error) {
	base := os.Getenv("XDG_CONFIG_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "autostart", "couchmote.desktop"), nil
}

// PlanFor describes the entry Install would write.
func PlanFor(exe string) (Plan, error) {
	path, err := desktopPath()
	if err != nil {
		return Plan{}, err
	}
	if _, err := DesktopEntry(exe); err != nil {
		return Plan{}, err
	}
	return Plan{
		Mechanism: "XDG autostart desktop entry",
		Location:  path,
		Command:   fmt.Sprintf("%q serve --background", exe),
	}, nil
}

// Install writes the desktop entry.
func Install(exe string) error {
	path, err := desktopPath()
	if err != nil {
		return err
	}
	entry, err := DesktopEntry(exe)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(entry), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Uninstall removes the desktop entry; a missing entry is fine.
func Uninstall() error {
	path, err := desktopPath()
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Installed returns the Exec line of the current entry, if any.
func Installed() (string, bool) {
	path, err := desktopPath()
	if err != nil {
		return "", false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(data), "\n") {
		if exec, ok := strings.CutPrefix(line, "Exec="); ok {
			return exec, true
		}
	}
	return "", true
}
