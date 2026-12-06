package browser

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/mmdmcy/couchmote/internal/youtube"
)

// Status is the browser's state as the phone sees it.
type Status string

const (
	StatusStarting Status = "starting"
	StatusReady    Status = "ready"
	StatusStopped  Status = "stopped"
	StatusError    Status = "error"
)

// Snapshot is the browser part of the remote's state.
type Snapshot struct {
	Status        Status                 `json:"status"`
	URL           string                 `json:"url,omitempty"`
	Title         string                 `json:"title,omitempty"`
	Provider      string                 `json:"provider,omitempty"`
	PageKind      string                 `json:"page_kind,omitempty"`
	Media         youtube.Media          `json:"media"`
	SearchResults []youtube.SearchResult `json:"search_results"`
	Error         string                 `json:"error,omitempty"`
}

// ActionKind names one of the fixed things the phone can ask for.
type ActionKind string

const (
	ActLaunch     ActionKind = "launch"
	ActClose      ActionKind = "close"
	ActPlayPause  ActionKind = "play_pause"
	ActSeek       ActionKind = "seek"
	ActNext       ActionKind = "next"
	ActPrevious   ActionKind = "previous"
	ActFullscreen ActionKind = "fullscreen"
	ActBack       ActionKind = "back"
	ActHome       ActionKind = "home"
	ActNetflix    ActionKind = "netflix"
	ActUp         ActionKind = "up"
	ActDown       ActionKind = "down"
	ActLeft       ActionKind = "left"
	ActRight      ActionKind = "right"
	ActSelect     ActionKind = "select"
	ActSearch     ActionKind = "search"
	ActOpen       ActionKind = "open"        // a canonical watch URL
	ActOpenResult ActionKind = "open_result" // a search result id
	ActShowPage   ActionKind = "show_page"   // CouchMote's own loopback page
)

// Action is one validated request. Only the field its kind needs is used.
type Action struct {
	Kind     ActionKind
	Seconds  int    // ActSeek
	Query    string // ActSearch, already validated
	URL      string // ActOpen, already canonical; ActShowPage, a loopback URL
	ResultID string // ActOpenResult
}

// ErrNotForProvider is returned for a YouTube-only action on another page.
var ErrNotForProvider = errors.New("this control works on YouTube only")

// Manager owns the browser. One goroutine runs every browser operation in
// order, so taps from several phones cannot interleave.
type Manager struct {
	launcher Launcher
	startURL func() string
	logger   *log.Logger
	sleep    func(time.Duration)
	tick     time.Duration

	commands chan command

	mu   sync.RWMutex
	snap Snapshot

	// Owned by the Run goroutine.
	session     *Session
	wantRunning bool
}

type command struct {
	action Action
	reply  chan error
}

// Options tune a Manager; the zero value is fine for production.
type Options struct {
	Logger *log.Logger
	Sleep  func(time.Duration) // tests pass a no-op
	Tick   time.Duration       // monitor interval, default 4s
}

// NewManager creates a manager. startURL gives the page the browser opens
// with when it starts.
func NewManager(l Launcher, startURL func() string, opts Options) *Manager {
	m := &Manager{
		launcher:    l,
		startURL:    startURL,
		logger:      opts.Logger,
		sleep:       opts.Sleep,
		tick:        opts.Tick,
		commands:    make(chan command),
		snap:        Snapshot{Status: StatusStopped, SearchResults: []youtube.SearchResult{}},
		wantRunning: true,
	}
	if m.logger == nil {
		m.logger = log.Default()
	}
	if m.sleep == nil {
		m.sleep = time.Sleep
	}
	if m.tick == 0 {
		m.tick = 4 * time.Second
	}
	return m
}

// Snapshot returns a copy of the current state.
func (m *Manager) Snapshot() Snapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := m.snap
	s.SearchResults = append([]youtube.SearchResult{}, m.snap.SearchResults...)
	return s
}

// ResolveResult returns the watch URL of a result on the current search page.
func (m *Manager) ResolveResult(id string) (string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, r := range m.snap.SearchResults {
		if r.ID == id {
			return r.URL, true
		}
	}
	return "", false
}

// Do runs one action on the manager goroutine and waits for it.
func (m *Manager) Do(ctx context.Context, a Action) error {
	reply := make(chan error, 1)
	select {
	case m.commands <- command{action: a, reply: reply}:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-reply:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Run starts the browser and serves actions until ctx ends, then closes
// the browser.
func (m *Manager) Run(ctx context.Context) {
	if err := m.ensureStarted(); err != nil {
		m.setError(err)
	}
	ticker := time.NewTicker(m.tick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			m.stopSession()
			return
		case c := <-m.commands:
			err := m.perform(c.action)
			switch {
			case err == nil && m.session != nil:
				m.setStatus(StatusReady, "")
			case err != nil && !errors.Is(err, ErrNotForProvider):
				m.setError(err)
			}
			c.reply <- err
		case <-ticker.C:
			m.monitor()
		}
	}
}

func (m *Manager) ensureStarted() error {
	if m.session != nil {
		select {
		case <-m.session.Exited:
			m.dropSession()
		default:
			return nil
		}
	}
	m.setStatus(StatusStarting, "")
	session, err := m.launcher.Launch(m.startURL())
	if err != nil {
		return err
	}
	m.session = session
	// A browser may attach CouchMote to an empty tab: open the start page.
	refreshErr := m.refresh()
	if url := m.Snapshot().URL; refreshErr != nil || url == "" || url == "about:blank" {
		if err := session.Driver.Navigate(m.startURL()); err == nil {
			m.sleep(500 * time.Millisecond)
			_ = m.refresh()
		}
	}
	m.setStatus(StatusReady, "")
	return nil
}

func (m *Manager) driver() Driver { return m.session.Driver }

func (m *Manager) perform(a Action) error {
	switch a.Kind {
	case ActLaunch:
		m.wantRunning = true
		return m.ensureStarted()
	case ActClose:
		m.wantRunning = false
		m.stopSession()
		m.clearPage()
		m.setStatus(StatusStopped, "")
		return nil
	}
	m.wantRunning = true
	if err := m.ensureStarted(); err != nil {
		return err
	}
	d := m.driver()
	_ = d.Activate()
	provider := m.Snapshot().Provider

	var err error
	switch a.Kind {
	case ActPlayPause:
		fallback := KeySpace
		if provider == "youtube" {
			fallback = KeyPlayPause
		}
		err = scriptOrKey(d, youtube.TogglePlayScript, fallback)
	case ActSeek:
		_, err = d.Evaluate(youtube.SeekScript(a.Seconds))
	case ActNext:
		if provider != "youtube" {
			return ErrNotForProvider
		}
		err = scriptOrKey(d, youtube.NextScript, KeyNext)
	case ActPrevious:
		if provider != "youtube" {
			return ErrNotForProvider
		}
		err = scriptOrKey(d, youtube.PreviousScript, KeyPrevious)
	case ActFullscreen:
		err = scriptOrKey(d, youtube.FullscreenScript, KeyFullscreen)
	case ActBack:
		err = d.Back()
	case ActHome:
		err = d.Navigate(youtube.Home)
	case ActNetflix:
		err = d.Navigate(youtube.NetflixHome)
	case ActUp:
		err = d.Press(KeyUp)
	case ActDown:
		err = d.Press(KeyDown)
	case ActLeft:
		err = d.Press(KeyLeft)
	case ActRight:
		err = d.Press(KeyRight)
	case ActSelect:
		err = d.Press(KeyEnter)
	case ActSearch:
		return m.search(a.Query)
	case ActOpen, ActShowPage:
		err = d.Navigate(a.URL)
	case ActOpenResult:
		url, ok := m.ResolveResult(a.ResultID)
		if !ok {
			return errors.New("search result is no longer available")
		}
		err = d.Navigate(url)
	default:
		return fmt.Errorf("unknown action %q", a.Kind)
	}
	if err != nil {
		return m.checkConnection(err)
	}
	m.sleep(250 * time.Millisecond)
	_ = m.refresh()
	return nil
}

// scriptOrKey runs a fixed player script and presses key when the script
// finds nothing to act on.
func scriptOrKey(d Driver, script string, key Key) error {
	result, err := d.Evaluate(script)
	if err == nil && result != "missing" {
		return nil
	}
	return d.Press(key)
}

func (m *Manager) search(query string) error {
	if err := m.driver().Navigate(youtube.SearchURL(query)); err != nil {
		return m.checkConnection(err)
	}
	for i := 0; i < 20; i++ {
		m.sleep(250 * time.Millisecond)
		if m.refresh() == nil {
			s := m.Snapshot()
			if s.PageKind == "search" && len(s.SearchResults) > 0 {
				break
			}
		}
	}
	return nil
}

// refresh reads the page state into the snapshot.
func (m *Manager) refresh() error {
	if m.session == nil {
		return errors.New("browser is not running")
	}
	raw, err := m.driver().Evaluate(youtube.StatusScript)
	if err != nil {
		return err
	}
	probe, err := youtube.ParseProbe(raw)
	if err != nil {
		return err
	}
	results := []youtube.SearchResult{}
	if probe.PageKind == "search" {
		if rawResults, err := m.driver().Evaluate(youtube.SearchScript); err == nil {
			if parsed, err := youtube.ParseSearchResults(rawResults); err == nil {
				results = parsed
			}
		}
	}
	m.mu.Lock()
	m.snap.URL = probe.URL
	m.snap.Title = probe.Title
	m.snap.Provider = probe.Provider
	m.snap.PageKind = probe.PageKind
	m.snap.Media = probe.Media
	m.snap.SearchResults = results
	m.mu.Unlock()
	return nil
}

// checkConnection drops a session whose browser no longer answers.
func (m *Manager) checkConnection(err error) error {
	if m.session != nil && (errors.Is(err, ErrTransport) || m.driver().Ping() != nil) {
		m.dropSession()
		return fmt.Errorf("lost the browser: %w", err)
	}
	return err
}

func (m *Manager) monitor() {
	if m.session != nil {
		select {
		case <-m.session.Exited:
			m.dropSession()
		default:
			if err := m.refresh(); err != nil {
				if m.driver().Ping() != nil {
					m.dropSession()
				}
			} else if m.Snapshot().Status != StatusReady {
				m.setStatus(StatusReady, "")
			}
		}
	}
	if m.session == nil && m.wantRunning {
		m.setError(errors.New("the TV browser is not running; restarting it"))
		if err := m.ensureStarted(); err != nil {
			m.setError(err)
		}
	}
}

func (m *Manager) dropSession() {
	if m.session == nil {
		return
	}
	_ = m.session.Driver.Close()
	m.session = nil
	m.clearPage()
}

func (m *Manager) stopSession() {
	if m.session == nil {
		return
	}
	if m.session.Stop != nil {
		m.session.Stop()
	} else {
		_ = m.session.Driver.Close()
	}
	m.session = nil
}

func (m *Manager) clearPage() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.snap = Snapshot{Status: m.snap.Status, Error: m.snap.Error, SearchResults: []youtube.SearchResult{}}
}

func (m *Manager) setStatus(status Status, message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.snap.Status = status
	m.snap.Error = message
}

func (m *Manager) setError(err error) {
	m.logger.Printf("browser: %v", err)
	m.setStatus(StatusError, err.Error())
}
