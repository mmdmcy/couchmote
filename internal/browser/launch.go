package browser

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Kind is the protocol family of a browser.
type Kind int

const (
	Chromium Kind = iota // Edge, Chrome, Brave, Chromium: CDP
	Firefox              // WebDriver BiDi
)

func (k Kind) String() string {
	if k == Firefox {
		return "firefox"
	}
	return "chromium"
}

const (
	chromiumEndpointFile = "DevToolsActivePort"
	firefoxEndpointFile  = "WebDriverBiDiServer.json"
	startupTimeout       = 30 * time.Second
	callTimeout          = 20 * time.Second
)

// Spec says which browser to start and how.
type Spec struct {
	Binary     string
	Kind       Kind
	ProfileDir string
	Headless   bool // for tests on a machine without a TV
}

// KindOf guesses the protocol family from the executable name.
func KindOf(binary string) Kind {
	if strings.Contains(strings.ToLower(filepath.Base(binary)), "firefox") {
		return Firefox
	}
	return Chromium
}

// Args returns the command-line arguments for starting the browser.
// The debugging port is 0, so the browser picks a free port and writes it
// into the profile; Chromium and Firefox both bind it to 127.0.0.1.
func Args(spec Spec, startURL string) []string {
	if spec.Kind == Firefox {
		args := []string{"--no-remote", "--new-instance", "--profile", spec.ProfileDir, "--remote-debugging-port=0"}
		if spec.Headless {
			args = append(args, "--headless")
		} else {
			args = append(args, "--kiosk")
		}
		return append(args, startURL)
	}
	args := []string{
		"--user-data-dir=" + spec.ProfileDir,
		"--remote-debugging-port=0",
		"--no-first-run",
		"--no-default-browser-check",
		"--autoplay-policy=no-user-gesture-required",
	}
	if spec.Headless {
		args = append(args, "--headless=new")
	} else {
		args = append(args, "--start-fullscreen")
	}
	return append(args, startURL)
}

// ParseDevToolsActivePort reads Chromium's DevToolsActivePort file: the
// port on the first line, the browser target path on the second.
func ParseDevToolsActivePort(data string) (string, error) {
	lines := strings.Split(strings.ReplaceAll(strings.TrimSpace(data), "\r\n", "\n"), "\n")
	if len(lines) < 2 {
		return "", errors.New("DevToolsActivePort is incomplete")
	}
	port, err := strconv.Atoi(strings.TrimSpace(lines[0]))
	if err != nil || port < 1 || port > 65535 {
		return "", errors.New("DevToolsActivePort has no valid port")
	}
	path := strings.TrimSpace(lines[1])
	if !strings.HasPrefix(path, "/devtools/browser/") || strings.ContainsAny(path, " ?#@") {
		return "", errors.New("DevToolsActivePort has no browser path")
	}
	return "ws://127.0.0.1:" + strconv.Itoa(port) + path, nil
}

// ParseBiDiServerFile reads Firefox's WebDriverBiDiServer.json.
func ParseBiDiServerFile(data []byte) (string, error) {
	var server struct {
		Host string `json:"ws_host"`
		Port int    `json:"ws_port"`
	}
	if err := json.Unmarshal(data, &server); err != nil {
		return "", fmt.Errorf("WebDriverBiDiServer.json: %w", err)
	}
	if server.Port < 1 || server.Port > 65535 {
		return "", errors.New("WebDriverBiDiServer.json has no valid port")
	}
	host := server.Host
	if host != "localhost" {
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return "", fmt.Errorf("Firefox BiDi host %q is not loopback", host)
		}
	}
	return "ws://" + net.JoinHostPort(host, strconv.Itoa(server.Port)) + "/session", nil
}

func endpointFile(spec Spec) string {
	if spec.Kind == Firefox {
		return filepath.Join(spec.ProfileDir, firefoxEndpointFile)
	}
	return filepath.Join(spec.ProfileDir, chromiumEndpointFile)
}

func readEndpoint(spec Spec) (string, error) {
	data, err := os.ReadFile(endpointFile(spec))
	if err != nil {
		return "", err
	}
	if spec.Kind == Firefox {
		return ParseBiDiServerFile(data)
	}
	return ParseDevToolsActivePort(string(data))
}

// Connect opens the protocol driver for a transport.
func Connect(kind Kind, t Transport) (Driver, error) {
	if kind == Firefox {
		return ConnectBiDi(t)
	}
	return ConnectCDP(t)
}

// Session is one running, connected browser.
type Session struct {
	Driver Driver
	// Exited is closed when the browser process ends; nil when CouchMote
	// reconnected to a browser it did not start.
	Exited <-chan struct{}
	// Stop closes the browser.
	Stop func()
}

// Launcher starts or reconnects to the TV browser.
type Launcher interface {
	Launch(startURL string) (*Session, error)
}

// ProcessLauncher starts a real browser process.
type ProcessLauncher struct {
	Spec Spec
	Log  io.Writer
}

// Launch reconnects to a browser already running on the profile (left by
// an earlier CouchMote) or starts a new one, then connects its driver.
func (l *ProcessLauncher) Launch(startURL string) (*Session, error) {
	spec := l.Spec
	if err := os.MkdirAll(spec.ProfileDir, 0o700); err != nil {
		return nil, fmt.Errorf("create browser profile: %w", err)
	}
	if session, err := l.adopt(); err == nil {
		return session, nil
	}
	_ = os.Remove(endpointFile(spec))
	if spec.Kind == Firefox {
		if err := writeFirefoxPrefs(spec.ProfileDir); err != nil {
			return nil, err
		}
	}

	cmd := exec.Command(spec.Binary, Args(spec, startURL)...)
	cmd.Stdin = nil
	cmd.Stdout = l.Log
	cmd.Stderr = l.Log
	prepareCommand(cmd)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", spec.Binary, err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	kill := func() {
		_ = cmd.Process.Kill()
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
		}
	}

	endpoint, err := waitForEndpoint(spec, exited)
	if err != nil {
		kill()
		return nil, err
	}
	select {
	case <-exited:
		// A browser already running on this profile took over the
		// request; reconnect to that one.
		return l.adopt()
	default:
	}
	driver, err := dialDriver(spec.Kind, endpoint)
	if err != nil {
		kill()
		return nil, err
	}
	stop := func() {
		_ = driver.CloseBrowser()
		_ = driver.Close()
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			kill()
		}
	}
	return &Session{Driver: driver, Exited: exited, Stop: stop}, nil
}

func (l *ProcessLauncher) adopt() (*Session, error) {
	endpoint, err := readEndpoint(l.Spec)
	if err != nil {
		return nil, err
	}
	driver, err := dialDriver(l.Spec.Kind, endpoint)
	if err != nil {
		return nil, err
	}
	stop := func() {
		_ = driver.CloseBrowser()
		_ = driver.Close()
	}
	return &Session{Driver: driver, Stop: stop}, nil
}

func dialDriver(kind Kind, endpoint string) (Driver, error) {
	t, err := DialTransport(endpoint, callTimeout)
	if err != nil {
		return nil, err
	}
	driver, err := Connect(kind, t)
	if err != nil {
		t.Close()
		return nil, err
	}
	return driver, nil
}

func waitForEndpoint(spec Spec, exited <-chan struct{}) (string, error) {
	deadline := time.Now().Add(startupTimeout)
	for time.Now().Before(deadline) {
		if endpoint, err := readEndpoint(spec); err == nil {
			return endpoint, nil
		}
		select {
		case <-exited:
			if endpoint, err := readEndpoint(spec); err == nil {
				return endpoint, nil
			}
			return "", fmt.Errorf("%s closed before opening its debugging port", filepath.Base(spec.Binary))
		case <-time.After(200 * time.Millisecond):
		}
	}
	return "", fmt.Errorf("timed out waiting for %s to open its debugging port", filepath.Base(spec.Binary))
}

// firefoxPrefs keeps a fresh TV profile from showing first-run pages.
const firefoxPrefs = `// Written by CouchMote for its dedicated TV profile.
user_pref("browser.aboutwelcome.enabled", false);
user_pref("browser.shell.checkDefaultBrowser", false);
user_pref("datareporting.policy.dataSubmissionPolicyBypassNotification", true);
user_pref("browser.startup.homepage_override.mstone", "ignore");
user_pref("media.autoplay.default", 0);
`

func writeFirefoxPrefs(profileDir string) error {
	path := filepath.Join(profileDir, "user.js")
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	return os.WriteFile(path, []byte(firefoxPrefs), 0o600)
}

// SetupArgs opens the dedicated profile in a normal window without a
// debugging port, for signing in once.
func SetupArgs(spec Spec, url string) []string {
	if spec.Kind == Firefox {
		return []string{"--no-remote", "--new-instance", "--profile", spec.ProfileDir, url}
	}
	return []string{"--user-data-dir=" + spec.ProfileDir, "--no-first-run", "--no-default-browser-check", url}
}
