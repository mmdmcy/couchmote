package browser

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
)

var seekPattern = regexp.MustCompile(`currentTime \+ \((-?[0-9]+)\)`)

// fakeTransport records protocol calls and answers from a table.
type fakeTransport struct {
	mu      sync.Mutex
	calls   []fakeCall
	answers map[string]string // method -> JSON result
	errors  map[string]error
	closed  bool
}

type fakeCall struct {
	Method  string
	Params  map[string]any
	Session string
}

func newFakeTransport(answers map[string]string) *fakeTransport {
	return &fakeTransport{answers: answers, errors: map[string]error{}}
}

func (f *fakeTransport) Call(method string, params any, sessionID string) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var decoded map[string]any
	raw, _ := json.Marshal(params)
	_ = json.Unmarshal(raw, &decoded)
	f.calls = append(f.calls, fakeCall{Method: method, Params: decoded, Session: sessionID})
	if err := f.errors[method]; err != nil {
		return nil, err
	}
	if answer, ok := f.answers[method]; ok {
		return json.RawMessage(answer), nil
	}
	return json.RawMessage("{}"), nil
}

func (f *fakeTransport) Close() error { f.closed = true; return nil }

func (f *fakeTransport) methods() []string {
	var out []string
	for _, c := range f.calls {
		out = append(out, c.Method)
	}
	return out
}

// fakeDriver is a browser that remembers what it was asked to do and
// serves a page described by its fields.
type fakeDriver struct {
	mu       sync.Mutex
	log      []string
	url      string
	provider string
	pageKind string
	video    bool
	results  string // JSON for SearchScript
	pingErr  error
	navErr   error
	closed   bool
}

func (d *fakeDriver) record(format string, args ...any) {
	d.log = append(d.log, fmt.Sprintf(format, args...))
}

func (d *fakeDriver) Navigate(url string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.record("navigate %s", url)
	if d.navErr != nil {
		return d.navErr
	}
	d.url = url
	switch {
	case strings.HasPrefix(url, "https://www.youtube.com/results"):
		d.provider, d.pageKind, d.video = "youtube", "search", false
	case strings.HasPrefix(url, "https://www.youtube.com/watch"):
		d.provider, d.pageKind, d.video = "youtube", "watch", true
	case strings.HasPrefix(url, "https://www.youtube.com/"):
		d.provider, d.pageKind, d.video = "youtube", "youtube", false
	case strings.HasPrefix(url, "https://www.netflix.com/"):
		d.provider, d.pageKind, d.video = "netflix", "netflix", false
	default:
		d.provider, d.pageKind, d.video = "couchmote", "couchmote", false
	}
	return nil
}

func (d *fakeDriver) Evaluate(expression string) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case strings.Contains(expression, "page_kind"):
		status := map[string]any{
			"url": d.url, "title": "Title", "provider": d.provider, "page_kind": d.pageKind,
			"media": map[string]any{"available": d.video, "playing": false, "position_seconds": 1, "duration_seconds": 2},
		}
		raw, _ := json.Marshal(status)
		return string(raw), nil
	case strings.Contains(expression, "a#video-title"):
		if d.results == "" {
			return "[]", nil
		}
		return d.results, nil
	case strings.Contains(expression, "ytp-next-button"):
		d.record("next-script")
		return map[bool]string{true: "clicked", false: "missing"}[d.video], nil
	case strings.Contains(expression, "ytp-prev-button"):
		d.record("prev-script")
		return map[bool]string{true: "clicked", false: "missing"}[d.video], nil
	case strings.Contains(expression, "ytp-fullscreen-button"):
		d.record("fullscreen-script")
		return map[bool]string{true: "clicked", false: "missing"}[d.video], nil
	case strings.Contains(expression, "video.play()"):
		d.record("toggle-play")
		if !d.video {
			return "missing", nil
		}
		return "toggled", nil
	case strings.Contains(expression, "currentTime +"):
		d.record("seek %s", seekPattern.FindStringSubmatch(expression)[1])
		return "seeked", nil
	}
	return "", fmt.Errorf("unexpected script")
}

func (d *fakeDriver) Press(key Key) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.record("press %d", key)
	return nil
}

func (d *fakeDriver) Back() error     { d.mu.Lock(); defer d.mu.Unlock(); d.record("back"); return nil }
func (d *fakeDriver) Activate() error { return nil }
func (d *fakeDriver) Ping() error     { return d.pingErr }
func (d *fakeDriver) CloseBrowser() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.record("quit")
	return nil
}
func (d *fakeDriver) Close() error { d.closed = true; return nil }

func (d *fakeDriver) entries() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.log...)
}

// fakeLauncher hands out fake drivers.
type fakeLauncher struct {
	mu        sync.Mutex
	drivers   []*fakeDriver
	exited    []chan struct{}
	startURLs []string
	err       error
	blank     bool // the browser comes up on about:blank
}

func (l *fakeLauncher) Launch(startURL string) (*Session, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.startURLs = append(l.startURLs, startURL)
	if l.err != nil {
		return nil, l.err
	}
	d := &fakeDriver{}
	if l.blank {
		d.Navigate("about:blank")
	} else {
		d.Navigate(startURL)
	}
	d.log = nil
	exited := make(chan struct{})
	l.drivers = append(l.drivers, d)
	l.exited = append(l.exited, exited)
	return &Session{Driver: d, Exited: exited, Stop: func() { d.CloseBrowser() }}, nil
}

func (l *fakeLauncher) last() *fakeDriver {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.drivers[len(l.drivers)-1]
}
