// Package youtube holds the fixed page scripts and the input validation for
// the streaming pages CouchMote drives. Nothing from the phone reaches the
// browser except a validated search text or a canonical YouTube video ID.
package youtube

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	Home        = "https://www.youtube.com/"
	NetflixHome = "https://www.netflix.com/"

	MaxQueryRunes = 200
	maxResults    = 12
	videoIDLength = 11
)

// SearchResult is one video from the YouTube results page.
type SearchResult struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Channel  string `json:"channel,omitempty"`
	Duration string `json:"duration,omitempty"`
	URL      string `json:"-"`
}

// Media describes the page's <video> element.
type Media struct {
	Available       bool    `json:"available"`
	Playing         bool    `json:"playing"`
	PositionSeconds float64 `json:"position_seconds"`
	DurationSeconds float64 `json:"duration_seconds"`
	Title           string  `json:"title,omitempty"`
}

// Probe is what StatusScript reports about the current page.
type Probe struct {
	URL      string `json:"url"`
	Title    string `json:"title"`
	Provider string `json:"provider"`
	PageKind string `json:"page_kind"`
	Media    Media  `json:"media"`
}

// StatusScript returns a JSON string describing the page.
const StatusScript = `(() => {
  const finite = value => Number.isFinite(value) ? Math.max(0, value) : 0;
  const video = document.querySelector("video");
  const host = window.location.hostname.toLowerCase();
  const provider = host === "netflix.com" || host.endsWith(".netflix.com") ? "netflix"
    : host === "youtube.com" || host.endsWith(".youtube.com") ? "youtube"
    : host === "127.0.0.1" || host === "localhost" ? "couchmote" : "other";
  const titleNode = document.querySelector("h1.ytd-watch-metadata, h1.title, meta[property='og:title']");
  const title = (titleNode?.getAttribute?.("content") || titleNode?.textContent || document.title || "").trim();
  const path = window.location.pathname;
  const pageKind = provider === "youtube" ? (path === "/watch" ? "watch" : path === "/results" ? "search" : "youtube")
    : provider === "netflix" ? (video ? "watch" : "netflix") : provider;
  return JSON.stringify({
    url: window.location.href,
    title,
    provider,
    page_kind: pageKind,
    media: video ? {
      available: true,
      playing: !video.paused,
      position_seconds: finite(video.currentTime),
      duration_seconds: finite(video.duration),
      title
    } : { available: false, playing: false, position_seconds: 0, duration_seconds: 0, title: "" }
  });
})()`

// SearchScript returns a JSON array of the results on a search page.
const SearchScript = `(() => {
  const seen = new Set();
  const links = Array.from(document.querySelectorAll(
    "ytd-video-renderer a#video-title, ytd-grid-video-renderer a#video-title, a#video-title"
  ));
  const results = [];
  for (const link of links) {
    const url = link.href || "";
    if (!url.includes("/watch?v=") || seen.has(url)) continue;
    const row = link.closest("ytd-video-renderer, ytd-grid-video-renderer, ytd-rich-item-renderer");
    const channel = row?.querySelector("#channel-name a, ytd-channel-name a")?.textContent?.trim() || "";
    const duration = row?.querySelector("ytd-thumbnail-overlay-time-status-renderer span, badge-shape .yt-badge-shape__text")?.textContent?.trim() || "";
    const title = (link.textContent || link.getAttribute("title") || "").trim();
    if (!title) continue;
    seen.add(url);
    results.push({ title, channel, duration, url });
    if (results.length >= 12) break;
  }
  return JSON.stringify(results);
})()`

// TogglePlayScript plays or pauses the page's video element.
const TogglePlayScript = `(() => {
  const video = document.querySelector("video");
  if (!video) return "missing";
  if (video.paused) { void video.play(); } else { video.pause(); }
  return "toggled";
})()`

// The player scripts below act on YouTube's own player buttons, or on the
// page's video element, so they work without keyboard focus and while an
// overlay (a consent or sign-in dialog) would swallow key presses. Each
// returns "missing" when the page has nothing to act on.

// NextScript clicks YouTube's next-video button.
const NextScript = `(() => {
  const button = document.querySelector(".ytp-next-button");
  if (!button) return "missing";
  button.click();
  return "clicked";
})()`

// PreviousScript clicks YouTube's previous-video button (playlists only).
const PreviousScript = `(() => {
  const button = document.querySelector(".ytp-prev-button");
  if (!button || getComputedStyle(button).display === "none") return "missing";
  button.click();
  return "clicked";
})()`

// FullscreenScript toggles the player's fullscreen: YouTube's own button
// when present, otherwise the video's container.
const FullscreenScript = `(() => {
  const button = document.querySelector(".ytp-fullscreen-button");
  if (button) { button.click(); return "clicked"; }
  if (document.fullscreenElement) { void document.exitFullscreen(); return "exited"; }
  const video = document.querySelector("video");
  if (!video) return "missing";
  void (video.parentElement || video).requestFullscreen();
  return "entered";
})()`

// SeekScript moves the video by a whole number of seconds, clamped to
// [-60, 60]. The number is formatted by Go, never taken as text.
func SeekScript(seconds int) string {
	seconds = max(-60, min(60, seconds))
	return fmt.Sprintf(`(() => {
  const video = document.querySelector("video");
  if (!video) return "missing";
  const duration = Number.isFinite(video.duration) ? video.duration : Number.MAX_SAFE_INTEGER;
  video.currentTime = Math.max(0, Math.min(duration, video.currentTime + (%d)));
  return "seeked";
})()`, seconds)
}

// ValidateQuery trims a search text and checks it: 1 to 200 characters of
// valid UTF-8 without control characters.
func ValidateQuery(query string) (string, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return "", errors.New("search query cannot be empty")
	}
	if !utf8.ValidString(query) {
		return "", errors.New("search query is not valid text")
	}
	if utf8.RuneCountInString(query) > MaxQueryRunes {
		return "", fmt.Errorf("search query is limited to %d characters", MaxQueryRunes)
	}
	for _, r := range query {
		if unicode.IsControl(r) {
			return "", errors.New("search query contains control characters")
		}
	}
	return query, nil
}

// SearchURL is the YouTube results page for a validated query.
func SearchURL(query string) string {
	return Home + "results?" + url.Values{"search_query": {query}}.Encode()
}

// ValidVideoID reports whether id looks like a YouTube video ID.
func ValidVideoID(id string) bool {
	if len(id) != videoIDLength {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// WatchURL is the canonical watch URL for a valid video ID.
func WatchURL(id string) string {
	return Home + "watch?v=" + id
}

// CanonicalWatchURL accepts a bare video ID or an HTTPS YouTube video URL
// (watch, youtu.be, shorts, live, embed) and returns the canonical watch URL.
func CanonicalWatchURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if ValidVideoID(raw) {
		return WatchURL(raw), nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" {
		return "", errors.New("invalid YouTube URL")
	}
	if parsed.Scheme != "https" || parsed.User != nil || parsed.Port() != "" {
		return "", errors.New("only HTTPS YouTube URLs are allowed")
	}
	var id string
	switch host := strings.ToLower(parsed.Hostname()); host {
	case "youtu.be":
		id = strings.Trim(parsed.Path, "/")
	case "youtube.com", "www.youtube.com", "m.youtube.com", "music.youtube.com":
		if parsed.Path == "/watch" {
			id = parsed.Query().Get("v")
		} else {
			for _, prefix := range []string{"/shorts/", "/live/", "/embed/"} {
				if strings.HasPrefix(parsed.Path, prefix) {
					id = strings.Trim(strings.TrimPrefix(parsed.Path, prefix), "/")
				}
			}
		}
		if id == "" {
			return "", errors.New("only YouTube video URLs are allowed")
		}
	default:
		return "", errors.New("only HTTPS YouTube URLs are allowed")
	}
	if !ValidVideoID(id) {
		return "", errors.New("invalid YouTube video id")
	}
	return WatchURL(id), nil
}

// ParseProbe decodes StatusScript's output and cleans its numbers.
func ParseProbe(raw string) (Probe, error) {
	var p Probe
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return Probe{}, fmt.Errorf("invalid page status: %w", err)
	}
	p.Media.PositionSeconds = finite(p.Media.PositionSeconds)
	p.Media.DurationSeconds = finite(p.Media.DurationSeconds)
	p.Title = strings.TrimSpace(p.Title)
	return p, nil
}

// ParseSearchResults keeps up to twelve distinct results whose links are
// valid YouTube watch URLs.
func ParseSearchResults(raw string) ([]SearchResult, error) {
	var probes []struct {
		Title, Channel, Duration, URL string
	}
	if err := json.Unmarshal([]byte(raw), &probes); err != nil {
		return nil, fmt.Errorf("invalid search results: %w", err)
	}
	results := []SearchResult{}
	seen := map[string]bool{}
	for _, probe := range probes {
		if len(results) == maxResults {
			break
		}
		watch, err := CanonicalWatchURL(probe.URL)
		if err != nil || seen[watch] {
			continue
		}
		title := strings.TrimSpace(probe.Title)
		if title == "" {
			continue
		}
		seen[watch] = true
		results = append(results, SearchResult{
			ID:       ResultID(watch),
			Title:    title,
			Channel:  strings.TrimSpace(probe.Channel),
			Duration: strings.TrimSpace(probe.Duration),
			URL:      watch,
		})
	}
	return results, nil
}

// ResultID is a short opaque identifier for a result URL.
func ResultID(watchURL string) string {
	sum := sha256.Sum256([]byte(watchURL))
	return hex.EncodeToString(sum[:8])
}

func finite(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	return v
}
