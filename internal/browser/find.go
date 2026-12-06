package browser

import (
	"errors"
	"fmt"
	"strings"
)

// Finder looks up browser executables. Its fields are the operating
// system's lookups, so tests can supply fakes.
type Finder struct {
	GOOS     string
	Getenv   func(string) string
	Exists   func(path string) bool
	LookPath func(name string) (string, error)
}

// Names lists the browsers CouchMote knows, in "auto" order per system.
func Names(goos string) []string {
	if goos == "windows" {
		return []string{"edge", "chrome", "brave", "firefox", "chromium"}
	}
	return []string{"firefox", "chromium", "chrome", "brave", "edge"}
}

func (f Finder) windowsCandidates(name string) []string {
	pf := f.Getenv("ProgramFiles")
	pf86 := f.Getenv("ProgramFiles(x86)")
	local := f.Getenv("LOCALAPPDATA")
	join := func(base string, parts ...string) string {
		if base == "" {
			return ""
		}
		return strings.TrimRight(base, `\`) + `\` + strings.Join(parts, `\`)
	}
	switch name {
	case "edge":
		return []string{
			join(pf86, "Microsoft", "Edge", "Application", "msedge.exe"),
			join(pf, "Microsoft", "Edge", "Application", "msedge.exe"),
		}
	case "chrome":
		return []string{
			join(pf, "Google", "Chrome", "Application", "chrome.exe"),
			join(pf86, "Google", "Chrome", "Application", "chrome.exe"),
			join(local, "Google", "Chrome", "Application", "chrome.exe"),
		}
	case "brave":
		return []string{
			join(pf, "BraveSoftware", "Brave-Browser", "Application", "brave.exe"),
			join(pf86, "BraveSoftware", "Brave-Browser", "Application", "brave.exe"),
			join(local, "BraveSoftware", "Brave-Browser", "Application", "brave.exe"),
		}
	case "firefox":
		return []string{
			join(pf, "Mozilla Firefox", "firefox.exe"),
			join(pf86, "Mozilla Firefox", "firefox.exe"),
		}
	case "chromium":
		return []string{join(local, "Chromium", "Application", "chrome.exe")}
	}
	return nil
}

var unixNames = map[string][]string{
	"firefox":  {"firefox"},
	"chromium": {"chromium", "chromium-browser"},
	"chrome":   {"google-chrome", "google-chrome-stable"},
	"brave":    {"brave-browser", "brave"},
	"edge":     {"microsoft-edge", "microsoft-edge-stable"},
}

// Find resolves a browser setting: "auto", a known name (edge, chrome,
// brave, firefox, chromium) or a path or command name of an executable.
func (f Finder) Find(setting string) (string, Kind, error) {
	setting = strings.TrimSpace(setting)
	if setting == "" || setting == "auto" {
		for _, name := range Names(f.GOOS) {
			if path, err := f.findNamed(name); err == nil {
				return path, kindOfName(name), nil
			}
		}
		return "", Chromium, errors.New("no supported browser found; install Edge, Chrome, Brave or Firefox, or set COUCHMOTE_BROWSER")
	}
	name := strings.ToLower(setting)
	if _, known := unixNames[name]; known {
		path, err := f.findNamed(name)
		return path, kindOfName(name), err
	}
	if strings.ContainsAny(setting, `/\`) {
		if f.Exists(setting) {
			return setting, KindOf(setting), nil
		}
		return "", Chromium, fmt.Errorf("browser %s does not exist", setting)
	}
	path, err := f.LookPath(setting)
	if err != nil {
		return "", Chromium, fmt.Errorf("browser %q not found", setting)
	}
	return path, KindOf(path), nil
}

func (f Finder) findNamed(name string) (string, error) {
	if f.GOOS == "windows" {
		for _, candidate := range f.windowsCandidates(name) {
			if candidate != "" && f.Exists(candidate) {
				return candidate, nil
			}
		}
		return "", fmt.Errorf("%s is not installed", name)
	}
	for _, command := range unixNames[name] {
		if path, err := f.LookPath(command); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("%s is not installed", name)
}

func kindOfName(name string) Kind {
	if name == "firefox" {
		return Firefox
	}
	return Chromium
}
