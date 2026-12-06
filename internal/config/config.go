// Package config reads CouchMote's settings from the environment and
// decides where its state lives on each system.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const DefaultPort = 8791

// ListenMode says which addresses the remote listens on.
type ListenMode string

const (
	Tailnet  ListenMode = "tailnet"  // loopback and the Tailscale addresses
	Loopback ListenMode = "loopback" // loopback only
)

// ParseListenMode accepts tailnet (tailscale, private) or loopback (local).
func ParseListenMode(value string) (ListenMode, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "tailnet", "tailscale", "private":
		return Tailnet, nil
	case "loopback", "local":
		return Loopback, nil
	}
	return "", fmt.Errorf("invalid listen mode %q; use tailnet or loopback", value)
}

// Config is CouchMote's configuration.
type Config struct {
	Port       int
	Listen     ListenMode
	Browser    string // auto, edge, chrome, brave, firefox, chromium, or a path
	StateDir   string
	ProfileDir string // empty: <state>/profile-<browser kind>
	Socket     string
	Headless   bool // run the browser headless, for tests only
}

// Load reads the COUCHMOTE_* environment variables.
func Load(getenv func(string) string) (Config, error) {
	return load(getenv, runtime.GOOS)
}

func load(getenv func(string) string, goos string) (Config, error) {
	c := Config{
		Port:       DefaultPort,
		Browser:    strings.TrimSpace(getenv("COUCHMOTE_BROWSER")),
		StateDir:   getenv("COUCHMOTE_STATE_DIR"),
		ProfileDir: getenv("COUCHMOTE_PROFILE_DIR"),
		Socket:     getenv("COUCHMOTE_SOCKET"),
		Headless:   getenv("COUCHMOTE_HEADLESS") == "1",
	}
	if c.Browser == "" {
		c.Browser = "auto"
	}
	if raw := strings.TrimSpace(getenv("COUCHMOTE_PORT")); raw != "" {
		port, err := ParsePort(raw)
		if err != nil {
			return c, err
		}
		c.Port = port
	}
	mode, err := ParseListenMode(getenv("COUCHMOTE_LISTEN"))
	if err != nil {
		return c, err
	}
	c.Listen = mode
	if c.StateDir == "" {
		dir, err := defaultStateDir(getenv, goos)
		if err != nil {
			return c, err
		}
		c.StateDir = dir
	}
	if c.Socket == "" {
		c.Socket = filepath.Join(c.StateDir, "couchmote.sock")
		if runtime := getenv("XDG_RUNTIME_DIR"); runtime != "" && goos != "windows" {
			c.Socket = filepath.Join(runtime, "couchmote.sock")
		}
	}
	return c, nil
}

// ParsePort accepts a TCP port from 1 to 65535.
func ParsePort(raw string) (int, error) {
	port, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("invalid port %q; use 1 to 65535", raw)
	}
	return port, nil
}

func defaultStateDir(getenv func(string) string, goos string) (string, error) {
	if goos == "windows" {
		if local := getenv("LOCALAPPDATA"); local != "" {
			return filepath.Join(local, "CouchMote"), nil
		}
		return "", errors.New("LOCALAPPDATA is not set; set COUCHMOTE_STATE_DIR")
	}
	if state := getenv("XDG_STATE_HOME"); state != "" {
		return filepath.Join(state, "couchmote"), nil
	}
	if home := getenv("HOME"); home != "" {
		return filepath.Join(home, ".local", "state", "couchmote"), nil
	}
	return "", errors.New("HOME is not set; set COUCHMOTE_STATE_DIR")
}

// EnsureDirs creates the state directory, readable by this user only.
func (c Config) EnsureDirs() error {
	if err := os.MkdirAll(c.StateDir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", c.StateDir, err)
	}
	return os.Chmod(c.StateDir, 0o700)
}

func (c Config) SessionsPath() string { return filepath.Join(c.StateDir, "sessions.json") }
func (c Config) LogPath() string      { return filepath.Join(c.StateDir, "couchmote.log") }
func (c Config) setupPath() string    { return filepath.Join(c.StateDir, "setup-complete") }

// SetupComplete reports whether the first-run setup was finished.
func (c Config) SetupComplete() bool {
	info, err := os.Stat(c.setupPath())
	return err == nil && info.Mode().IsRegular()
}

// MarkSetupComplete records that the first-run setup was finished.
func (c Config) MarkSetupComplete() error {
	if err := c.EnsureDirs(); err != nil {
		return err
	}
	return os.WriteFile(c.setupPath(), []byte("CouchMote setup completed.\n"), 0o600)
}
