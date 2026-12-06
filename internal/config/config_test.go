package config

import (
	"path/filepath"
	"testing"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestLoadDefaults(t *testing.T) {
	c, err := load(env(map[string]string{"HOME": "/home/tv"}), "linux")
	if err != nil {
		t.Fatal(err)
	}
	if c.Port != DefaultPort || c.Listen != Tailnet || c.Browser != "auto" {
		t.Fatalf("defaults %+v", c)
	}
	if c.StateDir != filepath.Join("/home/tv", ".local", "state", "couchmote") {
		t.Fatalf("state dir %s", c.StateDir)
	}
	c, _ = load(env(map[string]string{"HOME": "/h", "XDG_RUNTIME_DIR": "/run/user/1000"}), "linux")
	if c.Socket != filepath.Join("/run/user/1000", "couchmote.sock") {
		t.Fatalf("socket %s", c.Socket)
	}
	c, err = load(env(map[string]string{"LOCALAPPDATA": `C:\Users\tv\AppData\Local`, "XDG_RUNTIME_DIR": "/ignored"}), "windows")
	if err != nil {
		t.Fatal(err)
	}
	if c.StateDir != filepath.Join(`C:\Users\tv\AppData\Local`, "CouchMote") || c.Socket != filepath.Join(c.StateDir, "couchmote.sock") {
		t.Fatalf("windows dirs %+v", c)
	}
	if _, err := load(env(map[string]string{}), "windows"); err == nil {
		t.Fatal("windows without LOCALAPPDATA accepted")
	}
}

func TestLoadOverridesAndErrors(t *testing.T) {
	c, err := load(env(map[string]string{
		"HOME": "/h", "COUCHMOTE_PORT": "9000", "COUCHMOTE_LISTEN": "local",
		"COUCHMOTE_BROWSER": "edge", "COUCHMOTE_STATE_DIR": "/s", "COUCHMOTE_HEADLESS": "1",
	}), "linux")
	if err != nil {
		t.Fatal(err)
	}
	if c.Port != 9000 || c.Listen != Loopback || c.Browser != "edge" || c.StateDir != "/s" || !c.Headless {
		t.Fatalf("overrides %+v", c)
	}
	for _, bad := range []map[string]string{
		{"HOME": "/h", "COUCHMOTE_PORT": "0"},
		{"HOME": "/h", "COUCHMOTE_PORT": "70000"},
		{"HOME": "/h", "COUCHMOTE_PORT": "80x"},
		{"HOME": "/h", "COUCHMOTE_LISTEN": "public"},
	} {
		if _, err := load(env(bad), "linux"); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestSetupMarker(t *testing.T) {
	c := Config{StateDir: filepath.Join(t.TempDir(), "state")}
	if c.SetupComplete() {
		t.Fatal("fresh state reports setup complete")
	}
	if err := c.MarkSetupComplete(); err != nil {
		t.Fatal(err)
	}
	if !c.SetupComplete() {
		t.Fatal("marker not seen")
	}
}
