package server

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/mmdmcy/couchmote/internal/audio"
	"github.com/mmdmcy/couchmote/internal/auth"
	"github.com/mmdmcy/couchmote/internal/autostart"
	"github.com/mmdmcy/couchmote/internal/browser"
	"github.com/mmdmcy/couchmote/internal/config"
	"github.com/mmdmcy/couchmote/internal/youtube"
)

type fakeBrowser struct {
	mu      sync.Mutex
	actions []browser.Action
	err     error
}

func (f *fakeBrowser) Snapshot() browser.Snapshot {
	return browser.Snapshot{Status: browser.StatusReady, SearchResults: []youtube.SearchResult{}}
}

func (f *fakeBrowser) Do(ctx context.Context, a browser.Action) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions = append(f.actions, a)
	return f.err
}

func (f *fakeBrowser) last() browser.Action {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.actions) == 0 {
		return browser.Action{}
	}
	return f.actions[len(f.actions)-1]
}

type fakeAudio struct {
	percent int
	muted   bool
}

func (a *fakeAudio) Status() audio.State {
	return audio.State{Available: true, Percent: a.percent, Muted: a.muted}
}
func (a *fakeAudio) SetVolume(p int) error  { a.percent = p; return nil }
func (a *fakeAudio) ToggleMute() error      { a.muted = !a.muted; return nil }
func (a *fakeAudio) Check() (string, error) { return "fake", nil }

type harness struct {
	t       *testing.T
	srv     *Server
	handler http.Handler
	browser *fakeBrowser
	audio   *fakeAudio
	install int
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	dir := t.TempDir()
	store, err := auth.Load(filepath.Join(dir, "sessions.json"))
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, browser: &fakeBrowser{}, audio: &fakeAudio{percent: 30}}
	h.srv = &Server{
		Config:      config.Config{Port: 8791, Listen: config.Tailnet, StateDir: dir},
		Auth:        store,
		Browser:     h.browser,
		Audio:       h.audio,
		BrowserPath: "/usr/bin/browser",
		ProfileDir:  dir,
		TailnetAddrs: func() []netip.Addr {
			return []netip.Addr{netip.MustParseAddr("100.100.0.7")}
		},
		Logger: log.New(io.Discard, "", 0),
		Autostart: Autostart{
			Plan: func() (autostart.Plan, error) {
				return autostart.Plan{Mechanism: "m", Location: "l", Command: "c"}, nil
			},
			Install:   func() error { h.install++; return nil },
			Uninstall: func() error { return nil },
			Installed: func() (string, bool) { return "", false },
		},
	}
	h.handler = h.srv.Handler()
	return h
}

type req struct {
	method, path, body, remote, host, origin, cookie, contentType string
}

func (h *harness) do(r req) *httptest.ResponseRecorder {
	h.t.Helper()
	if r.remote == "" {
		r.remote = "100.64.0.10:50000"
	}
	if r.host == "" {
		r.host = "100.100.0.7:8791"
	}
	var body io.Reader
	if r.body != "" {
		body = strings.NewReader(r.body)
	}
	request := httptest.NewRequest(r.method, r.path, body)
	request.RemoteAddr = r.remote
	request.Host = r.host
	if r.method == http.MethodPost {
		if r.contentType == "" {
			r.contentType = "application/json"
		}
		request.Header.Set("Content-Type", r.contentType)
	}
	if r.origin != "" {
		request.Header.Set("Origin", r.origin)
	}
	if r.cookie != "" {
		request.Header.Set("Cookie", auth.CookieName+"="+r.cookie)
	}
	recorder := httptest.NewRecorder()
	h.handler.ServeHTTP(recorder, request)
	return recorder
}

// pair pairs a phone and returns its session token.
func (h *harness) pair() string {
	h.t.Helper()
	code, _ := h.srv.Auth.IssuePairingCode()
	res := h.do(req{method: "POST", path: "/api/pair", body: `{"code":"` + code.Code + `"}`})
	if res.Code != 200 {
		h.t.Fatalf("pair: %d %s", res.Code, res.Body)
	}
	cookie := res.Header().Get("Set-Cookie")
	token := strings.TrimPrefix(strings.SplitN(cookie, ";", 2)[0], auth.CookieName+"=")
	if len(token) != 64 || !strings.Contains(cookie, "HttpOnly") || !strings.Contains(cookie, "SameSite=Strict") {
		h.t.Fatalf("cookie %q", cookie)
	}
	return token
}

func TestNetworkGuard(t *testing.T) {
	h := newHarness(t)
	for _, remote := range []string{"192.168.1.20:5000", "8.8.8.8:5000", "[2001:db8::1]:5000", "garbage"} {
		if res := h.do(req{method: "GET", path: "/", remote: remote}); res.Code != 403 {
			t.Errorf("%s: %d", remote, res.Code)
		}
	}
	for _, remote := range []string{"127.0.0.1:5000", "100.64.0.10:5000", "[fd7a:115c:a1e0::9]:5000"} {
		if res := h.do(req{method: "GET", path: "/", remote: remote}); res.Code != 200 {
			t.Errorf("%s: %d", remote, res.Code)
		}
	}
	// Loopback mode refuses Tailscale clients.
	h.srv.Config.Listen = config.Loopback
	h.handler = h.srv.Handler()
	if res := h.do(req{method: "GET", path: "/", remote: "100.64.0.10:5000"}); res.Code != 403 {
		t.Errorf("loopback mode let a tailnet client in: %d", res.Code)
	}
}

func TestHeadersAndPages(t *testing.T) {
	h := newHarness(t)
	res := h.do(req{method: "GET", path: "/"})
	if res.Code != 200 || !strings.Contains(res.Body.String(), "CouchMote") {
		t.Fatalf("index %d", res.Code)
	}
	for k, v := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"Cache-Control":          "no-store",
		"X-Frame-Options":        "DENY",
		"Content-Type":           "text/html; charset=utf-8",
	} {
		if got := res.Header().Get(k); got != v {
			t.Errorf("%s = %q", k, got)
		}
	}
	if !strings.Contains(res.Header().Get("Content-Security-Policy"), "script-src 'self'") {
		t.Error("no CSP")
	}
	for _, p := range []string{"/assets/app.js", "/assets/style.css", "/assets/icon.svg", "/manifest.webmanifest", "/healthz"} {
		if res := h.do(req{method: "GET", path: p}); res.Code != 200 {
			t.Errorf("%s: %d", p, res.Code)
		}
	}
	if res := h.do(req{method: "GET", path: "/nope"}); res.Code != 404 {
		t.Errorf("unknown path: %d", res.Code)
	}
}

func TestSetupIsLocalOnly(t *testing.T) {
	h := newHarness(t)
	for _, p := range []string{"/setup", "/assets/setup.js", "/api/setup/status"} {
		if res := h.do(req{method: "GET", path: p}); res.Code != 403 {
			t.Errorf("%s from the tailnet: %d", p, res.Code)
		}
		// Loopback client but a foreign Host header: DNS rebinding.
		if res := h.do(req{method: "GET", path: p, remote: "127.0.0.1:1", host: "evil.example:8791"}); res.Code != 403 {
			t.Errorf("%s with a rebound host: %d", p, res.Code)
		}
		if res := h.do(req{method: "GET", path: p, remote: "127.0.0.1:1", host: "127.0.0.1:8791"}); res.Code != 200 {
			t.Errorf("%s from the TV: %d", p, res.Code)
		}
	}
	res := h.do(req{method: "POST", path: "/api/setup/pair", body: "{}", remote: "127.0.0.1:1", host: "127.0.0.1:8791"})
	var pairing struct {
		Code        string   `json:"code"`
		TailnetURLs []string `json:"tailnet_urls"`
	}
	json.Unmarshal(res.Body.Bytes(), &pairing)
	if res.Code != 200 || !auth.ValidCodeFormat(pairing.Code) || pairing.TailnetURLs[0] != "http://100.100.0.7:8791" {
		t.Fatalf("setup pair: %d %s", res.Code, res.Body)
	}
	if res := h.do(req{method: "POST", path: "/api/setup/pair", body: "{}"}); res.Code != 403 {
		t.Fatalf("setup pair from the phone: %d", res.Code)
	}
	res = h.do(req{method: "POST", path: "/api/setup/pair", body: "{}", remote: "127.0.0.1:1", host: "localhost:8791", origin: "http://evil.example"})
	if res.Code != 403 {
		t.Fatalf("cross-origin setup pair: %d", res.Code)
	}
	res = h.do(req{method: "GET", path: "/api/setup/status", remote: "127.0.0.1:1", host: "localhost:8791"})
	if !strings.Contains(res.Body.String(), `"autostart_plan":"m\n  where: l\n  runs:  c"`) {
		t.Fatalf("setup status lacks the plan: %s", res.Body)
	}
}

func TestSetupFinish(t *testing.T) {
	h := newHarness(t)
	res := h.do(req{method: "POST", path: "/api/setup/finish", body: `{"autostart":true}`, remote: "127.0.0.1:1", host: "127.0.0.1:8791"})
	if res.Code != 200 || h.install != 1 || !h.srv.Config.SetupComplete() {
		t.Fatalf("finish: %d %s install=%d", res.Code, res.Body, h.install)
	}
}

func TestPairingAndSession(t *testing.T) {
	h := newHarness(t)
	if res := h.do(req{method: "GET", path: "/api/state"}); res.Code != 401 {
		t.Fatalf("unpaired state: %d", res.Code)
	}
	if res := h.do(req{method: "POST", path: "/api/pair", body: `{"code":"12"}`}); res.Code != 401 {
		t.Fatalf("bad code: %d", res.Code)
	}
	token := h.pair()
	res := h.do(req{method: "GET", path: "/api/state", cookie: token})
	if res.Code != 200 || !strings.Contains(res.Body.String(), `"percent":30`) {
		t.Fatalf("state: %d %s", res.Code, res.Body)
	}
	if res := h.do(req{method: "GET", path: "/api/state", cookie: strings.Repeat("0", 64)}); res.Code != 401 {
		t.Fatalf("forged token: %d", res.Code)
	}
	res = h.do(req{method: "POST", path: "/api/session/logout", body: "{}", cookie: token})
	if res.Code != 200 || !strings.Contains(res.Header().Get("Set-Cookie"), "Max-Age=0") {
		t.Fatalf("logout: %d", res.Code)
	}
}

func TestPairingRateLimit(t *testing.T) {
	h := newHarness(t)
	h.srv.Auth.IssuePairingCode()
	var last int
	for i := 0; i <= auth.MaxFailedAttempts; i++ {
		last = h.do(req{method: "POST", path: "/api/pair", body: `{"code":"00000000"}`}).Code
	}
	if last != 429 {
		t.Fatalf("expected 429 after repeated failures, got %d", last)
	}
}

func TestPostRequiresJSONAndSameOrigin(t *testing.T) {
	h := newHarness(t)
	token := h.pair()
	if res := h.do(req{method: "POST", path: "/api/action", body: `{"type":"play_pause"}`, cookie: token, contentType: "text/plain"}); res.Code != 415 {
		t.Errorf("text/plain: %d", res.Code)
	}
	if res := h.do(req{method: "POST", path: "/api/action", body: `{"type":"play_pause"}`, cookie: token, origin: "https://evil.example"}); res.Code != 403 {
		t.Errorf("cross origin: %d", res.Code)
	}
	if res := h.do(req{method: "POST", path: "/api/action", body: `{"type":"play_pause"}`, cookie: token, origin: "http://100.100.0.7:8791"}); res.Code != 200 {
		t.Errorf("same origin: %d", res.Code)
	}
	if res := h.do(req{method: "GET", path: "/api/action", cookie: token}); res.Code != 405 {
		t.Errorf("GET on a POST route: %d", res.Code)
	}
	big := `{"query":"` + strings.Repeat("a", 40<<10) + `"}`
	if res := h.do(req{method: "POST", path: "/api/search", body: big, cookie: token}); res.Code != 400 {
		t.Errorf("oversized body: %d", res.Code)
	}
}

func TestControlEndpointsValidateInput(t *testing.T) {
	h := newHarness(t)
	token := h.pair()
	post := func(path, body string) *httptest.ResponseRecorder {
		return h.do(req{method: "POST", path: path, body: body, cookie: token})
	}
	if res := post("/api/search", `{"query":"  cats  "}`); res.Code != 200 || h.browser.last().Query != "cats" || h.browser.last().Kind != browser.ActSearch {
		t.Errorf("search: %d %+v", res.Code, h.browser.last())
	}
	for _, body := range []string{`{"query":""}`, `{"query":"a\u0000b"}`, `{"query":"x","extra":1}`, `{"query":1}`, `not json`, `{"query":"a"} {"query":"b"}`} {
		if res := post("/api/search", body); res.Code != 400 {
			t.Errorf("search %s: %d", body, res.Code)
		}
	}
	if res := post("/api/youtube/open", `{"url":"https://youtu.be/dQw4w9WgXcQ"}`); res.Code != 200 || h.browser.last().URL != "https://www.youtube.com/watch?v=dQw4w9WgXcQ" {
		t.Errorf("open: %d %+v", res.Code, h.browser.last())
	}
	for _, body := range []string{`{"url":"https://evil.example/watch?v=dQw4w9WgXcQ"}`, `{"url":"javascript:alert(1)"}`, `{"url":"http://127.0.0.1:8791/setup"}`} {
		if res := post("/api/youtube/open", body); res.Code != 400 {
			t.Errorf("open %s: %d", body, res.Code)
		}
	}
	if res := post("/api/search/open", `{"id":"0123456789abcdef"}`); res.Code != 200 || h.browser.last().ResultID != "0123456789abcdef" {
		t.Errorf("open result: %d", res.Code)
	}
	if res := post("/api/search/open", `{"id":"../../etc"}`); res.Code != 400 {
		t.Errorf("bad result id: %d", res.Code)
	}
	if res := post("/api/action", `{"type":"set_volume","percent":55}`); res.Code != 200 || h.audio.percent != 55 {
		t.Errorf("volume: %d %d", res.Code, h.audio.percent)
	}
	if res := post("/api/action", `{"type":"toggle_mute"}`); res.Code != 200 || !h.audio.muted {
		t.Errorf("mute: %d", res.Code)
	}
	if res := post("/api/action", `{"type":"navigate","direction":"left"}`); res.Code != 200 || h.browser.last().Kind != browser.ActLeft {
		t.Errorf("navigate: %d", res.Code)
	}
	h.browser.err = browser.ErrNotForProvider
	if res := post("/api/action", `{"type":"next"}`); res.Code != 409 {
		t.Errorf("YouTube-only refusal: %d", res.Code)
	}
}

func TestParseAction(t *testing.T) {
	n := func(v int) *int { return &v }
	good := map[string]ActionRequest{
		"play_pause": {Type: "play_pause"},
		"seek":       {Type: "seek", Seconds: n(-10)},
		"netflix":    {Type: "netflix"},
		"close":      {Type: "close"},
		"select":     {Type: "navigate", Direction: "select"},
		"volume0":    {Type: "set_volume", Percent: n(0)},
		"volume100":  {Type: "set_volume", Percent: n(100)},
	}
	for name, r := range good {
		if _, err := ParseAction(r); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	bad := []ActionRequest{
		{Type: ""},
		{Type: "shell"},
		{Type: "eval"},
		{Type: "PLAY_PAUSE"},
		{Type: "play_pause", Seconds: n(1)},
		{Type: "seek"},
		{Type: "seek", Seconds: n(0)},
		{Type: "seek", Seconds: n(61)},
		{Type: "seek", Seconds: n(-61)},
		{Type: "seek", Seconds: n(10), Percent: n(1)},
		{Type: "navigate"},
		{Type: "navigate", Direction: "diagonal"},
		{Type: "set_volume"},
		{Type: "set_volume", Percent: n(101)},
		{Type: "set_volume", Percent: n(-1)},
		{Type: "toggle_mute", Direction: "up"},
	}
	for _, r := range bad {
		if _, err := ParseAction(r); err == nil {
			t.Errorf("%+v accepted", r)
		}
	}
	cmd, _ := ParseAction(ActionRequest{Type: "seek", Seconds: n(10)})
	if cmd.Browser.Kind != browser.ActSeek || cmd.Browser.Seconds != 10 {
		t.Errorf("seek mapped to %+v", cmd.Browser)
	}
}
