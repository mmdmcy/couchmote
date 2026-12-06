// Package browser starts the TV browser with a dedicated profile and drives
// it over its loopback debugging port: the Chrome DevTools Protocol for
// Edge, Chrome, Brave and Chromium, WebDriver BiDi for Firefox.
package browser

// Key is one of the fixed keys CouchMote can press in the page.
type Key int

const (
	KeyPlayPause  Key = iota // YouTube: k
	KeyFullscreen            // YouTube: f
	KeySpace
	KeyUp
	KeyDown
	KeyLeft
	KeyRight
	KeyEnter
	KeyNext     // YouTube: Shift+N
	KeyPrevious // YouTube: Shift+P
)

// Driver is the small set of browser operations CouchMote uses.
type Driver interface {
	// Navigate opens url in the TV tab without waiting for it to load.
	Navigate(url string) error
	// Evaluate runs a fixed page script and returns its string result.
	Evaluate(expression string) (string, error)
	// Press sends one key press to the page.
	Press(key Key) error
	// Back goes one step back in the tab's history.
	Back() error
	// Activate brings the TV tab to the front.
	Activate() error
	// Ping checks that the browser still answers.
	Ping() error
	// CloseBrowser asks the browser to quit.
	CloseBrowser() error
	// Close drops the connection and leaves the browser running.
	Close() error
}
