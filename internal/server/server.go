// Package server is the phone remote's HTTP API and the TV's local setup
// page. It accepts only a fixed set of actions, a search text and YouTube
// video URLs or IDs; it never forwards a URL, a script or a key the phone
// chose to the browser.
package server

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/mmdmcy/couchmote/internal/audio"
	"github.com/mmdmcy/couchmote/internal/auth"
	"github.com/mmdmcy/couchmote/internal/autostart"
	"github.com/mmdmcy/couchmote/internal/browser"
	"github.com/mmdmcy/couchmote/internal/config"
	"github.com/mmdmcy/couchmote/internal/netx"
	"github.com/mmdmcy/couchmote/internal/youtube"
)

//go:embed assets
var assets embed.FS

const maxBody = 32 << 10

// Browser is what the server needs from the browser manager.
type Browser interface {
	Snapshot() browser.Snapshot
	Do(ctx context.Context, a browser.Action) error
}

// Autostart is the login-start mechanism, replaceable in tests.
type Autostart struct {
	Plan      func() (autostart.Plan, error)
	Install   func() error
	Uninstall func() error
	Installed func() (string, bool)
}

// Server holds the remote's dependencies.
type Server struct {
	Config       config.Config
	Auth         *auth.Store
	Browser      Browser
	Audio        audio.Controller
	Autostart    Autostart
	BrowserPath  string
	ProfileDir   string
	TailnetAddrs func() []netip.Addr
	Logger       *log.Logger
}

// RemoteState is what the phone polls.
type RemoteState struct {
	Browser browser.Snapshot `json:"browser"`
	Volume  audio.State      `json:"volume"`
}

// State returns the current remote state.
func (s *Server) State() RemoteState {
	return RemoteState{Browser: s.Browser.Snapshot(), Volume: s.Audio.Status()}
}

// Handler returns the HTTP handler with the network guard in front.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.page("assets/index.html", false))
	mux.HandleFunc("GET /setup", s.page("assets/setup.html", true))
	mux.HandleFunc("GET /manifest.webmanifest", s.static("assets/manifest.webmanifest", false))
	for _, name := range []string{"app.js", "style.css", "icon.svg"} {
		mux.HandleFunc("GET /assets/"+name, s.static("assets/"+name, false))
	}
	for _, name := range []string{"setup.js", "setup.css"} {
		mux.HandleFunc("GET /assets/"+name, s.static("assets/"+name, true))
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})

	mux.HandleFunc("GET /api/setup/status", s.local(s.setupStatus))
	mux.HandleFunc("POST /api/setup/pair", s.local(s.post(s.setupPair)))
	mux.HandleFunc("POST /api/setup/finish", s.local(s.post(s.setupFinish)))

	mux.HandleFunc("POST /api/pair", s.post(s.pair))
	mux.HandleFunc("GET /api/state", s.session(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.State())
	}))
	mux.HandleFunc("POST /api/search", s.post(s.session(s.search)))
	mux.HandleFunc("POST /api/search/open", s.post(s.session(s.openResult)))
	mux.HandleFunc("POST /api/youtube/open", s.post(s.session(s.openYouTube)))
	mux.HandleFunc("POST /api/action", s.post(s.session(s.action)))
	mux.HandleFunc("POST /api/session/logout", s.post(s.session(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Set-Cookie", auth.ClearSessionCookie())
		writeJSON(w, http.StatusOK, map[string]bool{"logged_out": true})
	})))
	return s.guard(mux)
}

// guard rejects clients that are neither loopback nor, in tailnet mode,
// on a Tailscale address, and sets the headers every response carries.
func (s *Server) guard(next http.Handler) http.Handler {
	tailnet := s.Config.Listen == config.Tailnet
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cache-Control", "no-store")
		addr, ok := remoteAddr(r)
		if !ok || !netx.Allowed(addr, tailnet) {
			writeError(w, http.StatusForbidden, "CouchMote only accepts loopback or Tailscale clients")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		next.ServeHTTP(w, r)
	})
}

func remoteAddr(r *http.Request) (netip.Addr, bool) {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}, false
	}
	return ap.Addr().Unmap(), true
}

// isLocal reports whether the request comes from this machine and names
// it by a loopback host, which also defeats DNS rebinding.
func isLocal(r *http.Request) bool {
	addr, ok := remoteAddr(r)
	if !ok || !addr.IsLoopback() {
		return false
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(r.Host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func (s *Server) local(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !isLocal(r) {
			writeError(w, http.StatusForbidden, "the CouchMote setup page is only available on the TV box")
			return
		}
		next(w, r)
	}
}

// post requires a JSON body and, when the browser sends one, an Origin
// that matches the Host. A cross-site form cannot send application/json
// without a CORS preflight, which CouchMote never answers.
func (s *Server) post(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if mediaType != "application/json" {
			writeError(w, http.StatusUnsupportedMediaType, "requests must be JSON")
			return
		}
		if !sameOrigin(r) {
			writeError(w, http.StatusForbidden, "cross-origin requests are not allowed")
			return
		}
		next(w, r)
	}
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	return origin == "http://"+r.Host || origin == "https://"+r.Host
}

func (s *Server) session(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.authenticated(r) {
			writeError(w, http.StatusUnauthorized, "pair this phone before controlling CouchMote")
			return
		}
		next(w, r)
	}
}

func (s *Server) authenticated(r *http.Request) bool {
	cookie, err := r.Cookie(auth.CookieName)
	return err == nil && s.Auth.Authenticate(cookie.Value)
}

const pageCSP = "default-src 'self'; style-src 'self'; script-src 'self'; connect-src 'self'; img-src 'self' data:; manifest-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"

func (s *Server) page(name string, localOnly bool) http.HandlerFunc {
	serve := s.static(name, localOnly)
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", pageCSP)
		serve(w, r)
	}
}

func (s *Server) static(name string, localOnly bool) http.HandlerFunc {
	data, err := assets.ReadFile(name)
	if err != nil {
		panic(err)
	}
	contentType := map[string]string{
		".html":        "text/html; charset=utf-8",
		".js":          "text/javascript; charset=utf-8",
		".css":         "text/css; charset=utf-8",
		".svg":         "image/svg+xml",
		".webmanifest": "application/manifest+json",
	}[path.Ext(name)]
	return func(w http.ResponseWriter, r *http.Request) {
		if localOnly && !isLocal(r) {
			writeError(w, http.StatusForbidden, "the CouchMote setup page is only available on the TV box")
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Write(data)
	}
}

// decode reads a JSON body into v and rejects unknown fields.
func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errors.New("invalid request body")
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("invalid request body")
	}
	return nil
}

func (s *Server) pair(w http.ResponseWriter, r *http.Request) {
	if s.authenticated(r) {
		writeJSON(w, http.StatusOK, map[string]bool{"paired": true})
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := decode(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	addr, _ := remoteAddr(r)
	token, err := s.Auth.ConsumePairing(addr, body.Code)
	if err != nil {
		status := http.StatusUnauthorized
		if errors.Is(err, auth.ErrRateLimited) {
			status = http.StatusTooManyRequests
		}
		writeError(w, status, err.Error())
		return
	}
	s.Logger.Printf("paired a phone from %s", addr)
	w.Header().Add("Set-Cookie", auth.SessionCookie(token))
	writeJSON(w, http.StatusOK, map[string]bool{"paired": true})
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Query string `json:"query"`
	}
	if err := decode(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	query, err := youtube.ValidateQuery(body.Query)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.run(w, r, browser.Action{Kind: browser.ActSearch, Query: query})
}

func (s *Server) openResult(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID string `json:"id"`
	}
	if err := decode(r, &body); err != nil || !validResultID(body.ID) {
		writeError(w, http.StatusBadRequest, "invalid search result id")
		return
	}
	s.run(w, r, browser.Action{Kind: browser.ActOpenResult, ResultID: body.ID})
}

func validResultID(id string) bool {
	if len(id) != 16 {
		return false
	}
	for i := 0; i < len(id); i++ {
		if !(id[i] >= '0' && id[i] <= '9' || id[i] >= 'a' && id[i] <= 'f') {
			return false
		}
	}
	return true
}

func (s *Server) openYouTube(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL string `json:"url"`
	}
	if err := decode(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	watch, err := youtube.CanonicalWatchURL(body.URL)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.run(w, r, browser.Action{Kind: browser.ActOpen, URL: watch})
}

// ActionRequest is the body of POST /api/action.
type ActionRequest struct {
	Type      string `json:"type"`
	Seconds   *int   `json:"seconds,omitempty"`
	Direction string `json:"direction,omitempty"`
	Percent   *int   `json:"percent,omitempty"`
}

// Command is a parsed action: either a browser action or a volume change.
type Command struct {
	Browser    *browser.Action
	SetVolume  *int
	ToggleMute bool
}

var simpleActions = map[string]browser.ActionKind{
	"launch":     browser.ActLaunch,
	"close":      browser.ActClose,
	"play_pause": browser.ActPlayPause,
	"next":       browser.ActNext,
	"previous":   browser.ActPrevious,
	"fullscreen": browser.ActFullscreen,
	"back":       browser.ActBack,
	"home":       browser.ActHome,
	"netflix":    browser.ActNetflix,
}

var directions = map[string]browser.ActionKind{
	"up":     browser.ActUp,
	"down":   browser.ActDown,
	"left":   browser.ActLeft,
	"right":  browser.ActRight,
	"select": browser.ActSelect,
}

// ParseAction validates an action request. Each type accepts only its own
// field, and numbers must be in range.
func ParseAction(req ActionRequest) (Command, error) {
	extra := func(seconds, direction, percent bool) bool {
		return (req.Seconds != nil) != seconds || (req.Direction != "") != direction || (req.Percent != nil) != percent
	}
	if kind, ok := simpleActions[req.Type]; ok {
		if extra(false, false, false) {
			return Command{}, fmt.Errorf("%s takes no arguments", req.Type)
		}
		return Command{Browser: &browser.Action{Kind: kind}}, nil
	}
	switch req.Type {
	case "seek":
		if extra(true, false, false) || *req.Seconds < -60 || *req.Seconds > 60 || *req.Seconds == 0 {
			return Command{}, errors.New("seek needs seconds from -60 to 60")
		}
		return Command{Browser: &browser.Action{Kind: browser.ActSeek, Seconds: *req.Seconds}}, nil
	case "navigate":
		kind, ok := directions[req.Direction]
		if !ok || extra(false, true, false) {
			return Command{}, errors.New("navigate needs a direction: up, down, left, right or select")
		}
		return Command{Browser: &browser.Action{Kind: kind}}, nil
	case "set_volume":
		if extra(false, false, true) || !audio.ValidPercent(*req.Percent) {
			return Command{}, errors.New("set_volume needs a percent from 0 to 100")
		}
		p := *req.Percent
		return Command{SetVolume: &p}, nil
	case "toggle_mute":
		if extra(false, false, false) {
			return Command{}, errors.New("toggle_mute takes no arguments")
		}
		return Command{ToggleMute: true}, nil
	}
	return Command{}, fmt.Errorf("unknown action %q", req.Type)
}

func (s *Server) action(w http.ResponseWriter, r *http.Request) {
	var req ActionRequest
	if err := decode(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	cmd, err := ParseAction(req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	switch {
	case cmd.Browser != nil:
		s.run(w, r, *cmd.Browser)
		return
	case cmd.SetVolume != nil:
		err = s.Audio.SetVolume(*cmd.SetVolume)
	case cmd.ToggleMute:
		err = s.Audio.ToggleMute()
	}
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.State())
}

func (s *Server) run(w http.ResponseWriter, r *http.Request, a browser.Action) {
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	if err := s.Browser.Do(ctx, a); err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, browser.ErrNotForProvider) {
			status = http.StatusConflict
		}
		writeError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.State())
}

// Setup page.

type setupCheck struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	OK       bool   `json:"ok"`
	Required bool   `json:"required"`
	Detail   string `json:"detail"`
}

type setupStatus struct {
	Checks        []setupCheck `json:"checks"`
	BrowserStatus string       `json:"browser_status"`
	BrowserError  string       `json:"browser_error,omitempty"`
	LocalURL      string       `json:"local_url"`
	TailnetURLs   []string     `json:"tailnet_urls"`
	Autostart     bool         `json:"autostart"`
	AutostartPlan string       `json:"autostart_plan"`
	Complete      bool         `json:"complete"`
	CanFinish     bool         `json:"can_finish"`
}

func (s *Server) tailnetURLs() []string {
	urls := []string{}
	if s.Config.Listen != config.Tailnet {
		return urls
	}
	for _, a := range s.TailnetAddrs() {
		urls = append(urls, netx.URL(a, s.Config.Port))
	}
	return urls
}

func (s *Server) buildSetupStatus() setupStatus {
	snap := s.Browser.Snapshot()
	urls := s.tailnetURLs()
	checks := []setupCheck{{
		ID: "browser", Label: "TV browser", OK: s.BrowserPath != "", Required: true,
		Detail: s.BrowserPath,
	}}
	if runtime.GOOS == "linux" {
		display := os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
		checks = append(checks, setupCheck{
			ID: "display", Label: "TV display", OK: display || s.Config.Headless, Required: true,
			Detail: map[bool]string{true: "a graphical session is available", false: "no graphical display was found"}[display],
		})
	}
	tailscale := setupCheck{ID: "tailscale", Label: "Tailscale", OK: len(urls) > 0, Required: s.Config.Listen == config.Tailnet}
	switch {
	case s.Config.Listen != config.Tailnet:
		tailscale.OK, tailscale.Detail = true, "loopback mode: the phone cannot connect"
	case len(urls) == 0:
		tailscale.Detail = "no Tailscale address found; connect Tailscale on this TV box"
	default:
		tailscale.Detail = strconv.Itoa(len(urls)) + " private address(es) found"
	}
	checks = append(checks, tailscale)
	audioDetail, audioErr := s.Audio.Check()
	if audioErr != nil {
		audioDetail = "volume control unavailable: " + audioErr.Error()
	}
	checks = append(checks, setupCheck{ID: "audio", Label: "TV volume", OK: audioErr == nil, Detail: audioDetail})
	info, err := os.Stat(s.ProfileDir)
	profileOK := err == nil && info.IsDir()
	checks = append(checks, setupCheck{ID: "profile", Label: "Browser profile", OK: profileOK, Required: true, Detail: s.ProfileDir})

	canFinish := snap.Status == browser.StatusReady
	for _, c := range checks {
		if c.Required && !c.OK {
			canFinish = false
		}
	}
	plan := ""
	if p, err := s.Autostart.Plan(); err == nil {
		plan = p.String()
	}
	_, installed := s.Autostart.Installed()
	return setupStatus{
		Checks:        checks,
		BrowserStatus: string(snap.Status),
		BrowserError:  snap.Error,
		LocalURL:      "http://127.0.0.1:" + strconv.Itoa(s.Config.Port),
		TailnetURLs:   urls,
		Autostart:     installed || !s.Config.SetupComplete(),
		AutostartPlan: plan,
		Complete:      s.Config.SetupComplete(),
		CanFinish:     canFinish,
	}
}

func (s *Server) setupStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.buildSetupStatus())
}

func (s *Server) setupPair(w http.ResponseWriter, r *http.Request) {
	code, err := s.Auth.IssuePairingCode()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"code": code.Code, "expires_at": code.ExpiresAt, "tailnet_urls": s.tailnetURLs(),
	})
}

func (s *Server) setupFinish(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Autostart bool `json:"autostart"`
	}
	if err := decode(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !s.buildSetupStatus().CanFinish {
		writeError(w, http.StatusPreconditionFailed, "finish the required setup checks first")
		return
	}
	var err error
	if body.Autostart {
		err = s.Autostart.Install()
	} else {
		err = s.Autostart.Uninstall()
	}
	if err == nil {
		err = s.Config.MarkSetupComplete()
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"complete": true, "autostart": body.Autostart})
	// The setup page is shown in the TV browser itself: switch it to
	// YouTube once the answer is on its way.
	go func() {
		time.Sleep(3 * time.Second)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = s.Browser.Do(ctx, browser.Action{Kind: browser.ActHome})
	}()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
