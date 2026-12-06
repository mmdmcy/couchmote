package browser

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mmdmcy/couchmote/internal/ws"
	"github.com/mmdmcy/couchmote/internal/ws/wstest"
	"github.com/mmdmcy/couchmote/internal/youtube"
)

func TestTransportOverWebSocket(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	go func() {
		s, err := wstest.Accept(server)
		if err != nil {
			return
		}
		// First call: an event arrives before the reply.
		raw, _ := s.ReadText()
		var req map[string]any
		json.Unmarshal(raw, &req)
		if req["sessionId"] != "S1" || req["method"] != "Runtime.evaluate" {
			s.WriteText([]byte(`{"id":1,"error":{"code":-1,"message":"bad request shape"}}`))
			return
		}
		s.WriteText([]byte(`{"method":"Page.loadEventFired","params":{}}`))
		s.WriteText([]byte(`{"id":1,"result":{"result":{"type":"string","value":"ok"}}}`))
		// Second call: a CDP error.
		s.ReadText()
		s.WriteText([]byte(`{"id":2,"error":{"code":-32000,"message":"Cannot navigate"}}`))
		// Third call: a BiDi error.
		s.ReadText()
		s.WriteText([]byte(`{"type":"error","id":3,"error":"no such frame","message":"gone"}`))
		// Fourth call: the connection drops.
		s.ReadText()
		s.Close()
	}()
	target, _ := url.Parse("ws://127.0.0.1:1/devtools/browser/x")
	conn, err := ws.Handshake(client, target, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	tr := NewTransport(conn, 2*time.Second)

	result, err := tr.Call("Runtime.evaluate", map[string]any{"expression": "1"}, "S1")
	if err != nil || !strings.Contains(string(result), `"ok"`) {
		t.Fatalf("call 1: %s, %v", result, err)
	}
	if _, err := tr.Call("Page.navigate", nil, "S1"); err == nil || !strings.Contains(err.Error(), "Cannot navigate") {
		t.Fatalf("call 2: %v", err)
	}
	if _, err := tr.Call("browsingContext.navigate", nil, ""); err == nil || !strings.Contains(err.Error(), "no such frame: gone") {
		t.Fatalf("call 3: %v", err)
	}
	if _, err := tr.Call("session.status", nil, ""); !errors.Is(err, ErrTransport) {
		t.Fatalf("call 4: %v", err)
	}
}

func TestConnectCDPAttachesToFirstPage(t *testing.T) {
	tr := newFakeTransport(map[string]string{
		"Target.getTargets":         `{"targetInfos":[{"targetId":"W","type":"service_worker"},{"targetId":"P","type":"page"}]}`,
		"Target.attachToTarget":     `{"sessionId":"S"}`,
		"Runtime.evaluate":          `{"result":{"type":"string","value":"hello"}}`,
		"Page.getNavigationHistory": `{"currentIndex":2,"entries":[{"id":10},{"id":11},{"id":12}]}`,
	})
	c, err := ConnectCDP(tr)
	if err != nil {
		t.Fatal(err)
	}
	if got := tr.calls[1].Params["targetId"]; got != "P" || tr.calls[1].Params["flatten"] != true {
		t.Fatalf("attach params %v", tr.calls[1].Params)
	}
	text, err := c.Evaluate("x")
	if err != nil || text != "hello" {
		t.Fatalf("evaluate: %q %v", text, err)
	}
	eval := tr.calls[len(tr.calls)-1]
	if eval.Session != "S" || eval.Params["returnByValue"] != true || eval.Params["expression"] != "x" {
		t.Fatalf("evaluate call %+v", eval)
	}
	if err := c.Back(); err != nil {
		t.Fatal(err)
	}
	back := tr.calls[len(tr.calls)-1]
	if back.Method != "Page.navigateToHistoryEntry" || back.Params["entryId"] != float64(11) {
		t.Fatalf("back call %+v", back)
	}
	c.Ping()
	if last := tr.calls[len(tr.calls)-1]; last.Method != "Browser.getVersion" || last.Session != "" {
		t.Fatalf("ping call %+v", last)
	}
}

func TestConnectCDPCreatesPageWhenNone(t *testing.T) {
	tr := newFakeTransport(map[string]string{
		"Target.getTargets":     `{"targetInfos":[]}`,
		"Target.createTarget":   `{"targetId":"N"}`,
		"Target.attachToTarget": `{"sessionId":"S"}`,
	})
	if _, err := ConnectCDP(tr); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(tr.methods(), []string{"Target.getTargets", "Target.createTarget", "Target.attachToTarget"}) {
		t.Fatalf("calls %v", tr.methods())
	}
}

func TestCDPEvaluateErrors(t *testing.T) {
	tr := newFakeTransport(map[string]string{
		"Target.getTargets":     `{"targetInfos":[{"targetId":"P","type":"page"}]}`,
		"Target.attachToTarget": `{"sessionId":"S"}`,
		"Runtime.evaluate":      `{"result":{"type":"object"},"exceptionDetails":{"text":"Uncaught"}}`,
		"Page.navigate":         `{"frameId":"F","errorText":"net::ERR_NAME_NOT_RESOLVED"}`,
	})
	c, _ := ConnectCDP(tr)
	if _, err := c.Evaluate("x"); err == nil {
		t.Fatal("exception not reported")
	}
	if err := c.Navigate("https://www.youtube.com/"); err == nil {
		t.Fatal("navigation error not reported")
	}
}

func TestCDPKeyEvents(t *testing.T) {
	events, _ := CDPKeyEvents(KeyPlayPause)
	if len(events) != 2 || events[0]["type"] != "keyDown" || events[0]["text"] != "k" || events[1]["type"] != "keyUp" {
		t.Fatalf("k events %v", events)
	}
	events, _ = CDPKeyEvents(KeyUp)
	if events[0]["type"] != "rawKeyDown" || events[0]["windowsVirtualKeyCode"] != 38 {
		t.Fatalf("arrow events %v", events)
	}
	events, _ = CDPKeyEvents(KeyNext)
	if len(events) != 4 || events[0]["key"] != "Shift" || events[1]["modifiers"] != cdpShiftModifier || events[1]["key"] != "N" || events[3]["key"] != "Shift" {
		t.Fatalf("shift+n events %v", events)
	}
	for k := KeyPlayPause; k <= KeyPrevious; k++ {
		if _, err := CDPKeyEvents(k); err != nil {
			t.Errorf("key %d: %v", k, err)
		}
		if _, err := BiDiKeyActions(k); err != nil {
			t.Errorf("key %d: %v", k, err)
		}
	}
	if _, err := CDPKeyEvents(Key(99)); err == nil {
		t.Fatal("unknown key accepted")
	}
}

func TestBiDiDriver(t *testing.T) {
	tr := newFakeTransport(map[string]string{
		"browsingContext.getTree": `{"contexts":[{"context":"C1","children":[]}]}`,
		"script.evaluate":         `{"type":"success","realm":"r","result":{"type":"string","value":"hi"}}`,
	})
	b, err := ConnectBiDi(tr)
	if err != nil {
		t.Fatal(err)
	}
	text, err := b.Evaluate("x")
	if err != nil || text != "hi" {
		t.Fatalf("evaluate %q %v", text, err)
	}
	if err := b.Press(KeyEnter); err != nil {
		t.Fatal(err)
	}
	press := tr.calls[len(tr.calls)-1]
	actions := press.Params["actions"].([]any)[0].(map[string]any)["actions"].([]any)
	if press.Params["context"] != "C1" || actions[0].(map[string]any)["value"] != "\uE007" {
		t.Fatalf("press %+v", press)
	}
	b.Navigate("https://www.youtube.com/")
	nav := tr.calls[len(tr.calls)-1]
	if nav.Method != "browsingContext.navigate" || nav.Params["wait"] != "none" || nav.Params["context"] != "C1" {
		t.Fatalf("navigate %+v", nav)
	}
	if err := b.Back(); err != nil {
		t.Fatal(err)
	}
	if back := tr.calls[len(tr.calls)-1]; back.Method != "script.evaluate" || back.Params["expression"] != backScript {
		t.Fatalf("back %+v", back)
	}
	actionsShift, _ := BiDiKeyActions(KeyPrevious)
	if len(actionsShift) != 4 || actionsShift[0]["value"] != "\uE008" || actionsShift[1]["value"] != "P" {
		t.Fatalf("shift+p %v", actionsShift)
	}

	tr.answers["script.evaluate"] = `{"type":"exception","exceptionDetails":{}}`
	if _, err := b.Evaluate("x"); err == nil {
		t.Fatal("exception not reported")
	}
}

func TestArgs(t *testing.T) {
	chromium := Args(Spec{Kind: Chromium, ProfileDir: "/p"}, "http://127.0.0.1:8791/setup")
	for _, want := range []string{"--user-data-dir=/p", "--remote-debugging-port=0", "--start-fullscreen", "--no-first-run"} {
		if !contains(chromium, want) {
			t.Errorf("chromium args lack %s: %v", want, chromium)
		}
	}
	if chromium[len(chromium)-1] != "http://127.0.0.1:8791/setup" {
		t.Errorf("start URL not last: %v", chromium)
	}
	firefox := Args(Spec{Kind: Firefox, ProfileDir: "/p", Headless: true}, "about:blank")
	for _, want := range []string{"--profile", "/p", "--remote-debugging-port=0", "--headless", "--no-remote"} {
		if !contains(firefox, want) {
			t.Errorf("firefox args lack %s: %v", want, firefox)
		}
	}
	if contains(firefox, "--kiosk") {
		t.Error("headless firefox should not use kiosk")
	}
	for _, args := range [][]string{chromium, firefox} {
		for _, a := range args {
			if strings.Contains(a, "remote-debugging-address") || strings.Contains(a, "0.0.0.0") {
				t.Errorf("debugging port exposed: %v", args)
			}
		}
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func TestEndpointFiles(t *testing.T) {
	got, err := ParseDevToolsActivePort("41239\r\n/devtools/browser/0b8c-11\r\n")
	if err != nil || got != "ws://127.0.0.1:41239/devtools/browser/0b8c-11" {
		t.Fatalf("got %q %v", got, err)
	}
	for _, bad := range []string{"", "41239", "x\n/devtools/browser/a", "0\n/devtools/browser/a", "1\n/other", "1\n/devtools/browser/a b"} {
		if _, err := ParseDevToolsActivePort(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	got, err = ParseBiDiServerFile([]byte(`{"ws_host":"127.0.0.1","ws_port":46613}`))
	if err != nil || got != "ws://127.0.0.1:46613/session" {
		t.Fatalf("got %q %v", got, err)
	}
	for _, bad := range []string{`{"ws_host":"0.0.0.0","ws_port":1}`, `{"ws_host":"10.0.0.1","ws_port":1}`, `{"ws_host":"127.0.0.1","ws_port":0}`, `x`} {
		if _, err := ParseBiDiServerFile([]byte(bad)); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

func TestFinder(t *testing.T) {
	files := map[string]bool{
		`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`: true,
		`C:\Program Files\Mozilla Firefox\firefox.exe`:                 true,
	}
	env := map[string]string{
		"ProgramFiles":      `C:\Program Files`,
		"ProgramFiles(x86)": `C:\Program Files (x86)`,
		"LOCALAPPDATA":      `C:\Users\tv\AppData\Local`,
	}
	win := Finder{
		GOOS:     "windows",
		Getenv:   func(k string) string { return env[k] },
		Exists:   func(p string) bool { return files[p] },
		LookPath: func(string) (string, error) { return "", errors.New("none") },
	}
	path, kind, err := win.Find("auto")
	if err != nil || kind != Chromium || !strings.HasSuffix(path, `msedge.exe`) {
		t.Fatalf("auto: %q %v %v", path, kind, err)
	}
	path, kind, err = win.Find("firefox")
	if err != nil || kind != Firefox || !strings.HasSuffix(path, `firefox.exe`) {
		t.Fatalf("firefox: %q %v %v", path, kind, err)
	}
	if _, _, err := win.Find("brave"); err == nil {
		t.Fatal("missing brave found")
	}
	if _, _, err := win.Find(`C:\nope\chrome.exe`); err == nil {
		t.Fatal("missing path found")
	}

	linux := Finder{
		GOOS:   "linux",
		Getenv: func(string) string { return "" },
		Exists: func(p string) bool { return p == "/opt/chromium/chrome" },
		LookPath: func(name string) (string, error) {
			if name == "chromium" {
				return "/usr/bin/chromium", nil
			}
			return "", errors.New("none")
		},
	}
	path, kind, err = linux.Find("")
	if err != nil || path != "/usr/bin/chromium" || kind != Chromium {
		t.Fatalf("linux auto: %q %v %v", path, kind, err)
	}
	path, kind, err = linux.Find("/opt/chromium/chrome")
	if err != nil || kind != Chromium || path != "/opt/chromium/chrome" {
		t.Fatalf("linux path: %q %v %v", path, kind, err)
	}
	if KindOf("/usr/lib/firefox/firefox") != Firefox || KindOf(`C:\x\msedge.exe`) != Chromium {
		t.Fatal("KindOf")
	}
}

// Manager tests.

const startPage = "http://127.0.0.1:8791/setup"

func newTestManager(t *testing.T, l *fakeLauncher) (*Manager, context.CancelFunc) {
	t.Helper()
	m := NewManager(l, func() string { return startPage }, Options{
		Sleep: func(time.Duration) {},
		Tick:  time.Hour,
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	if err := do(t, m, Action{Kind: ActLaunch}); err != nil && l.err == nil {
		t.Fatal(err)
	}
	return m, cancel
}

func do(t *testing.T, m *Manager, a Action) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return m.Do(ctx, a)
}

func TestManagerActionMapping(t *testing.T) {
	l := &fakeLauncher{}
	m, _ := newTestManager(t, l)
	const watch = "https://www.youtube.com/watch?v=aaaaaaaaaaa"
	cases := []struct {
		start  string // page the case starts on
		action Action
		want   []string
	}{
		// On a watch page the player scripts do the work.
		{watch, Action{Kind: ActPlayPause}, []string{"toggle-play"}},
		{watch, Action{Kind: ActFullscreen}, []string{"fullscreen-script"}},
		{watch, Action{Kind: ActNext}, []string{"next-script"}},
		{watch, Action{Kind: ActPrevious}, []string{"prev-script"}},
		// Without a player, the YouTube keys are the fallback.
		{youtube.Home, Action{Kind: ActPlayPause}, []string{"toggle-play", "press 0"}},
		{youtube.Home, Action{Kind: ActFullscreen}, []string{"fullscreen-script", "press 1"}},
		{youtube.Home, Action{Kind: ActNext}, []string{"next-script", "press 8"}},
		{youtube.Home, Action{Kind: ActPrevious}, []string{"prev-script", "press 9"}},
		{youtube.Home, Action{Kind: ActUp}, []string{"press 3"}},
		{youtube.Home, Action{Kind: ActDown}, []string{"press 4"}},
		{youtube.Home, Action{Kind: ActLeft}, []string{"press 5"}},
		{youtube.Home, Action{Kind: ActRight}, []string{"press 6"}},
		{youtube.Home, Action{Kind: ActSelect}, []string{"press 7"}},
		{watch, Action{Kind: ActSeek, Seconds: -10}, []string{"seek -10"}},
		{watch, Action{Kind: ActBack}, []string{"back"}},
		{watch, Action{Kind: ActHome}, []string{"navigate https://www.youtube.com/"}},
		{youtube.Home, Action{Kind: ActOpen, URL: watch}, []string{"navigate " + watch}},
	}
	for _, c := range cases {
		if err := do(t, m, Action{Kind: ActOpen, URL: c.start}); err != nil {
			t.Fatal(err)
		}
		before := len(l.last().entries())
		if err := do(t, m, c.action); err != nil {
			t.Fatalf("%s: %v", c.action.Kind, err)
		}
		got := l.last().entries()[before:]
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s on %s: driver saw %v, want %v", c.action.Kind, c.start, got, c.want)
		}
	}
	if s := m.Snapshot(); s.Status != StatusReady || s.Provider != "youtube" {
		t.Fatalf("snapshot %+v", s)
	}
}

func TestManagerNetflixUsesTheVideoElement(t *testing.T) {
	l := &fakeLauncher{}
	m, _ := newTestManager(t, l)
	if err := do(t, m, Action{Kind: ActNetflix}); err != nil {
		t.Fatal(err)
	}
	if m.Snapshot().Provider != "netflix" {
		t.Fatalf("provider %q", m.Snapshot().Provider)
	}
	before := len(l.last().entries())
	if err := do(t, m, Action{Kind: ActPlayPause}); err != nil {
		t.Fatal(err)
	}
	// No video on the Netflix home page: the script reports it, then Space.
	if got := l.last().entries()[before:]; !reflect.DeepEqual(got, []string{"toggle-play", "press 2"}) {
		t.Fatalf("netflix play/pause: %v", got)
	}
	if err := do(t, m, Action{Kind: ActNext}); !errors.Is(err, ErrNotForProvider) {
		t.Fatalf("next on netflix: %v", err)
	}
	if m.Snapshot().Status != StatusReady {
		t.Fatal("a YouTube-only refusal should not mark the browser broken")
	}
}

func TestManagerSearchAndOpenResult(t *testing.T) {
	l := &fakeLauncher{}
	m, _ := newTestManager(t, l)
	l.last().mu.Lock()
	l.last().results = `[{"title":"Cats","channel":"C","duration":"1:00","url":"https://www.youtube.com/watch?v=aaaaaaaaaaa"}]`
	l.last().mu.Unlock()
	if err := do(t, m, Action{Kind: ActSearch, Query: "cats & dogs"}); err != nil {
		t.Fatal(err)
	}
	s := m.Snapshot()
	if s.PageKind != "search" || len(s.SearchResults) != 1 {
		t.Fatalf("snapshot %+v", s)
	}
	if got := l.last().entries()[0]; got != "navigate https://www.youtube.com/results?search_query=cats+%26+dogs" {
		t.Fatalf("search navigation %q", got)
	}
	if err := do(t, m, Action{Kind: ActOpenResult, ResultID: s.SearchResults[0].ID}); err != nil {
		t.Fatal(err)
	}
	if m.Snapshot().PageKind != "watch" {
		t.Fatal("result did not open")
	}
	if err := do(t, m, Action{Kind: ActOpenResult, ResultID: "nope"}); err == nil {
		t.Fatal("unknown result opened")
	}
}

func TestManagerCloseAndLaunch(t *testing.T) {
	l := &fakeLauncher{}
	m, _ := newTestManager(t, l)
	first := l.last()
	if err := do(t, m, Action{Kind: ActClose}); err != nil {
		t.Fatal(err)
	}
	if m.Snapshot().Status != StatusStopped || !reflect.DeepEqual(first.entries(), []string{"quit"}) {
		t.Fatalf("close: %+v %v", m.Snapshot(), first.entries())
	}
	// The monitor leaves a closed browser alone.
	m.monitor()
	if len(l.drivers) != 1 {
		t.Fatal("monitor restarted a closed browser")
	}
	if err := do(t, m, Action{Kind: ActLaunch}); err != nil {
		t.Fatal(err)
	}
	if len(l.drivers) != 2 || m.Snapshot().Status != StatusReady || l.startURLs[1] != startPage {
		t.Fatalf("launch did not start a browser: %d", len(l.drivers))
	}
}

func TestManagerOpensTheStartPageInAnEmptyTab(t *testing.T) {
	l := &fakeLauncher{blank: true}
	m, _ := newTestManager(t, l)
	if got := l.last().entries(); !reflect.DeepEqual(got, []string{"navigate " + startPage}) {
		t.Fatalf("driver saw %v", got)
	}
	if m.Snapshot().URL != startPage {
		t.Fatalf("url %q", m.Snapshot().URL)
	}
}

func TestManagerRestartsAnExitedBrowser(t *testing.T) {
	l := &fakeLauncher{}
	m, _ := newTestManager(t, l)
	close(l.exited[0])
	if err := do(t, m, Action{Kind: ActPlayPause}); err != nil {
		t.Fatal(err)
	}
	if len(l.drivers) != 2 {
		t.Fatalf("expected a restart, have %d browsers", len(l.drivers))
	}
}

func TestManagerDropsAnUnresponsiveBrowser(t *testing.T) {
	l := &fakeLauncher{}
	m, _ := newTestManager(t, l)
	d := l.last()
	d.mu.Lock()
	d.navErr = ErrTransport
	d.mu.Unlock()
	if err := do(t, m, Action{Kind: ActHome}); err == nil {
		t.Fatal("expected an error")
	}
	if !d.closed || m.Snapshot().Status != StatusError {
		t.Fatalf("session not dropped: closed=%v status=%s", d.closed, m.Snapshot().Status)
	}
	if err := do(t, m, Action{Kind: ActBack}); err != nil {
		t.Fatal(err)
	}
	if len(l.drivers) != 2 {
		t.Fatal("next action did not start a new browser")
	}
}

func TestManagerLaunchFailure(t *testing.T) {
	l := &fakeLauncher{err: errors.New("no browser")}
	m, _ := newTestManager(t, l)
	if err := do(t, m, Action{Kind: ActPlayPause}); err == nil {
		t.Fatal("expected an error")
	}
	if s := m.Snapshot(); s.Status != StatusError || !strings.Contains(s.Error, "no browser") {
		t.Fatalf("snapshot %+v", s)
	}
}
