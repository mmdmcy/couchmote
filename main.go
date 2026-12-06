// Command couchmote is a small YouTube remote for a TV box: the TV shows
// YouTube in a dedicated browser window, and a phone on the same Tailscale
// network controls it from a touch-friendly web page.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mmdmcy/couchmote/internal/admin"
	"github.com/mmdmcy/couchmote/internal/audio"
	"github.com/mmdmcy/couchmote/internal/auth"
	"github.com/mmdmcy/couchmote/internal/autostart"
	"github.com/mmdmcy/couchmote/internal/browser"
	"github.com/mmdmcy/couchmote/internal/config"
	"github.com/mmdmcy/couchmote/internal/netx"
	"github.com/mmdmcy/couchmote/internal/server"
	"github.com/mmdmcy/couchmote/internal/youtube"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "0.2.0-dev"

const usage = `CouchMote: a phone remote for YouTube on a TV box.

Usage:
  couchmote [serve] [flags]   run the remote (the default)
  couchmote pair              print a new pairing code
  couchmote status [--json]   show what the TV is playing
  couchmote revoke            forget every paired phone
  couchmote doctor            check the browser, Tailscale and volume
  couchmote install [-y]      start CouchMote at login (shows the entry first)
  couchmote uninstall [-y]    stop starting CouchMote at login
  couchmote browser-setup     open the TV browser profile in a normal window
  couchmote version

Serve flags:
  --port N          HTTP port (default 8791, COUCHMOTE_PORT)
  --listen MODE     tailnet or loopback (default tailnet, COUCHMOTE_LISTEN)
  --browser NAME    auto, edge, chrome, brave, firefox, chromium or a path
  --profile-dir D   the dedicated browser profile
  --background      log to a file instead of the console (used at login)
`

func main() {
	args := os.Args[1:]
	command := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		command, args = args[0], args[1:]
	}
	var err error
	switch command {
	case "serve":
		err = serve(args)
	case "pair":
		err = pair()
	case "status":
		err = status(args)
	case "revoke":
		err = revoke()
	case "doctor":
		err = doctor()
	case "install":
		err = install(args, true)
	case "uninstall":
		err = install(args, false)
	case "browser-setup":
		err = browserSetup()
	case "version", "--version":
		fmt.Println("couchmote", version)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		err = fmt.Errorf("unknown command %q", command)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "couchmote:", err)
		os.Exit(1)
	}
}

func loadConfig() (config.Config, error) {
	return config.Load(os.Getenv)
}

func finder() browser.Finder {
	return browser.Finder{
		GOOS:   runtime.GOOS,
		Getenv: os.Getenv,
		Exists: func(p string) bool {
			info, err := os.Stat(p)
			return err == nil && !info.IsDir()
		},
		LookPath: exec.LookPath,
	}
}

// resolveBrowser finds the browser and its profile directory.
func resolveBrowser(cfg config.Config) (browser.Spec, error) {
	path, kind, err := finder().Find(cfg.Browser)
	profile := cfg.ProfileDir
	if profile == "" {
		profile = filepath.Join(cfg.StateDir, "profile-"+kind.String())
	}
	return browser.Spec{Binary: path, Kind: kind, ProfileDir: profile, Headless: cfg.Headless}, err
}

func serve(args []string) (err error) {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	flags := flag.NewFlagSet("serve", flag.ContinueOnError)
	port := flags.Int("port", cfg.Port, "HTTP port")
	listen := flags.String("listen", string(cfg.Listen), "tailnet or loopback")
	browserName := flags.String("browser", cfg.Browser, "browser")
	profileDir := flags.String("profile-dir", cfg.ProfileDir, "browser profile directory")
	background := flags.Bool("background", false, "log to a file")
	flags.Bool("no-setup", false, "accepted for compatibility; ignored")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	if cfg.Port, err = config.ParsePort(fmt.Sprint(*port)); err != nil {
		return err
	}
	if cfg.Listen, err = config.ParseListenMode(*listen); err != nil {
		return err
	}
	cfg.Browser, cfg.ProfileDir = *browserName, *profileDir

	if exitNow, err := detach(*background); err != nil || exitNow {
		return err
	}
	if err := cfg.EnsureDirs(); err != nil {
		return err
	}
	logger := log.New(os.Stderr, "", log.LstdFlags)
	if *background {
		file, err := openLog(cfg.LogPath())
		if err != nil {
			return err
		}
		defer file.Close()
		logger.SetOutput(file)
		// Nobody sees stderr in the background: keep the reason in the log.
		defer func() {
			if err != nil {
				logger.Printf("couchmote: %v", err)
			}
		}()
	}

	adminListener, err := admin.Listen(cfg.Socket)
	if err != nil {
		return err
	}
	defer os.Remove(cfg.Socket)
	defer adminListener.Close()

	spec, browserErr := resolveBrowser(cfg)
	var launcher browser.Launcher = &browser.ProcessLauncher{Spec: spec, Log: io.Discard}
	if browserErr != nil {
		logger.Printf("browser: %v", browserErr)
		launcher = failingLauncher{browserErr}
	} else {
		logger.Printf("TV browser: %s (%s), profile %s", spec.Binary, spec.Kind, spec.ProfileDir)
	}
	if err := os.MkdirAll(spec.ProfileDir, 0o700); err != nil {
		return err
	}

	store, err := auth.Load(cfg.SessionsPath())
	if err != nil {
		return err
	}
	setupURL := fmt.Sprintf("http://127.0.0.1:%d/setup", cfg.Port)
	manager := browser.NewManager(launcher, func() string {
		if cfg.SetupComplete() {
			return youtube.Home
		}
		return setupURL
	}, browser.Options{Logger: logger})

	exe, _ := executable()
	srv := &server.Server{
		Config:       cfg,
		Auth:         store,
		Browser:      manager,
		Audio:        audio.New(),
		BrowserPath:  spec.Binary,
		ProfileDir:   spec.ProfileDir,
		TailnetAddrs: netx.TailnetAddrs,
		Logger:       logger,
		Autostart: server.Autostart{
			Plan:      func() (autostart.Plan, error) { return autostart.PlanFor(exe) },
			Install:   func() error { return autostart.Install(exe) },
			Uninstall: autostart.Uninstall,
			Installed: autostart.Installed,
		},
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go admin.Serve(adminListener, adminHandler(store, srv))

	listeners := &listenerSet{handler: srv.Handler(), logger: logger}
	if err := listeners.bind(netx.ListenAddrs(cfg.Listen == config.Tailnet, cfg.Port, netx.TailnetAddrs())); err != nil {
		return err
	}
	defer listeners.close()
	if cfg.Listen == config.Tailnet {
		if len(netx.TailnetAddrs()) == 0 {
			logger.Print("no Tailscale address yet; the phone can connect once Tailscale is up")
		}
		// Tailscale often comes up after login: pick up its addresses later.
		go func() {
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					listeners.bind(netx.ListenAddrs(true, cfg.Port, netx.TailnetAddrs()))
				}
			}
		}()
	}

	if !*background {
		if code, err := store.IssuePairingCode(); err == nil {
			fmt.Printf("Phone pairing code: %s (valid for 10 minutes)\n", code.Code)
		}
	}

	manager.Run(ctx) // returns after closing the browser
	logger.Print("stopped")
	return nil
}

type failingLauncher struct{ err error }

func (f failingLauncher) Launch(string) (*browser.Session, error) { return nil, f.err }

// listenerSet serves the handler on each address once.
type listenerSet struct {
	handler http.Handler
	logger  *log.Logger
	mu      sync.Mutex
	servers map[string]*http.Server
}

func (l *listenerSet) bind(addrs []string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.servers == nil {
		l.servers = map[string]*http.Server{}
	}
	var firstErr error
	for _, addr := range addrs {
		if _, ok := l.servers[addr]; ok {
			continue
		}
		listener, err := net.Listen("tcp", addr)
		if err != nil {
			l.logger.Printf("could not listen on %s: %v", addr, err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		srv := &http.Server{
			Handler:           l.handler,
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       30 * time.Second,
			WriteTimeout:      60 * time.Second,
			IdleTimeout:       120 * time.Second,
			MaxHeaderBytes:    16 << 10,
			ErrorLog:          l.logger,
		}
		l.servers[addr] = srv
		l.logger.Printf("listening on http://%s", addr)
		go srv.Serve(listener)
	}
	if len(l.servers) == 0 {
		return fmt.Errorf("could not listen on any address: %w", firstErr)
	}
	return nil
}

func (l *listenerSet) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, srv := range l.servers {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		srv.Shutdown(ctx)
		cancel()
	}
}

func adminHandler(store *auth.Store, srv *server.Server) admin.Handler {
	return func(r admin.Request) admin.Response {
		switch r.Op {
		case "pair":
			code, err := store.IssuePairingCode()
			if err != nil {
				return admin.Response{Error: err.Error()}
			}
			return admin.Response{OK: true, Code: code.Code, ExpiresAt: code.ExpiresAt}
		case "revoke":
			if err := store.RevokeAll(); err != nil {
				return admin.Response{Error: err.Error()}
			}
			return admin.Response{OK: true}
		case "status":
			state, _ := json.Marshal(srv.State())
			return admin.Response{OK: true, State: state}
		}
		return admin.Response{Error: "unknown admin request"}
	}
}

func openLog(path string) (*os.File, error) {
	if info, err := os.Stat(path); err == nil && info.Size() > 1<<20 {
		_ = os.Rename(path, path+".old")
	}
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
}

func executable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return filepath.Abs(exe)
}

func pair() error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	resp, err := admin.Send(cfg.Socket, admin.Request{Op: "pair"})
	if err != nil {
		return err
	}
	fmt.Printf("Phone pairing code: %s (valid until %s)\n", resp.Code, time.Unix(resp.ExpiresAt, 0).Format("15:04"))
	return nil
}

func revoke() error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if _, err := admin.Send(cfg.Socket, admin.Request{Op: "revoke"}); err != nil {
		return err
	}
	fmt.Println("All paired phones were forgotten.")
	return nil
}

func status(args []string) error {
	asJSON := len(args) == 1 && args[0] == "--json"
	if len(args) > 1 || (len(args) == 1 && !asJSON) {
		return errors.New("usage: couchmote status [--json]")
	}
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	resp, err := admin.Send(cfg.Socket, admin.Request{Op: "status"})
	if err != nil {
		return err
	}
	if asJSON {
		fmt.Println(string(resp.State))
		return nil
	}
	var state server.RemoteState
	if err := json.Unmarshal(resp.State, &state); err != nil {
		return err
	}
	title := state.Browser.Media.Title
	if title == "" {
		title = state.Browser.Title
	}
	if title == "" {
		title = "nothing playing"
	}
	volume := "unavailable"
	if state.Volume.Available {
		volume = fmt.Sprintf("%d%%", state.Volume.Percent)
		if state.Volume.Muted {
			volume += " (muted)"
		}
	}
	fmt.Printf("Browser: %s\nPage: %s\nVolume: %s\n", state.Browser.Status, title, volume)
	if state.Browser.Error != "" {
		fmt.Printf("Error: %s\n", state.Browser.Error)
	}
	return nil
}

func doctor() error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	check := func(ok bool, name, detail string) {
		mark := "ok"
		if !ok {
			mark = "!!"
		}
		fmt.Printf("  [%s] %s: %s\n", mark, name, detail)
	}
	fmt.Println("CouchMote doctor", version, runtime.GOOS+"/"+runtime.GOARCH)
	spec, err := resolveBrowser(cfg)
	if err != nil {
		check(false, "browser", err.Error())
	} else {
		check(true, "browser", fmt.Sprintf("%s (%s)", spec.Binary, spec.Kind))
	}
	addrs := netx.TailnetAddrs()
	check(len(addrs) > 0 || cfg.Listen == config.Loopback, "Tailscale", fmt.Sprint(addrsText(addrs)))
	if detail, err := audio.New().Check(); err != nil {
		check(false, "volume", err.Error())
	} else {
		check(true, "volume", detail)
	}
	if command, ok := autostart.Installed(); ok {
		check(true, "start at login", command)
	} else {
		check(true, "start at login", "not set up (couchmote install)")
	}
	fmt.Printf("Listen: %s, port %d\n", cfg.Listen, cfg.Port)
	fmt.Printf("State: %s\n", cfg.StateDir)
	fmt.Printf("Profile: %s\n", spec.ProfileDir)
	fmt.Printf("Admin socket: %s\n", cfg.Socket)
	return nil
}

func addrsText(addrs []netip.Addr) string {
	if len(addrs) == 0 {
		return "no Tailscale address"
	}
	parts := make([]string, len(addrs))
	for i, a := range addrs {
		parts[i] = a.String()
	}
	return strings.Join(parts, ", ")
}

func install(args []string, enable bool) error {
	flags := flag.NewFlagSet("install", flag.ContinueOnError)
	yes := flags.Bool("y", false, "do not ask")
	if err := flags.Parse(args); err != nil {
		return err
	}
	exe, err := executable()
	if err != nil {
		return err
	}
	plan, err := autostart.PlanFor(exe)
	if err != nil {
		return err
	}
	if enable {
		fmt.Printf("This writes a startup entry for the current user:\n  %s\n", plan)
	} else {
		fmt.Printf("This removes the startup entry for the current user:\n  %s\n", plan.Location)
	}
	if !*yes && !confirm("Go ahead? [y/N] ") {
		return errors.New("nothing changed")
	}
	if enable {
		err = autostart.Install(exe)
	} else {
		err = autostart.Uninstall()
	}
	if err != nil {
		return err
	}
	fmt.Println("Done.")
	return nil
}

func confirm(prompt string) bool {
	fmt.Print(prompt)
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes"
}

func browserSetup() error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	if conn, err := net.DialTimeout("unix", cfg.Socket, time.Second); err == nil {
		conn.Close()
		return errors.New("CouchMote is running and owns the TV browser; sign in there, or stop it first")
	}
	spec, err := resolveBrowser(cfg)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(spec.ProfileDir, 0o700); err != nil {
		return err
	}
	cmd := exec.Command(spec.Binary, browser.SetupArgs(spec, youtube.Home)...)
	if err := cmd.Start(); err != nil {
		return err
	}
	fmt.Printf("Opened %s with the CouchMote profile (%s).\nSign in to YouTube or Netflix there, close the window, then start couchmote.\n", filepath.Base(spec.Binary), spec.ProfileDir)
	return nil
}
