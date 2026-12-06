# Architecture

```text
Phone browser
    │  authenticated HTTP over Tailscale
    ▼
CouchMote HTTP server ── local admin socket (pair, status, revoke)
    │
    ├── Browser manager ── CDP or WebDriver BiDi over 127.0.0.1
    │       └── Edge, Chrome, Brave or Firefox, dedicated profile, fullscreen ── TV
    │
    └── Volume ── Windows Core Audio, or pactl on Linux
```

## First run

On the first start the TV browser opens CouchMote's own setup page on `http://127.0.0.1:8791/setup`.
The page checks the browser, Tailscale, volume control and the profile, shows a pairing code and the phone address, and can write the per-user startup entry.
It shows the entry before writing it.
After **Finish setup** the TV switches to YouTube, and later starts open YouTube directly.

The setup page and its API answer only requests from a loopback address whose `Host` header names a loopback host, so a phone cannot reach them and a website cannot reach them through DNS rebinding.

## Browser manager

The browser manager owns the browser process, its protocol connection and all page automation.
HTTP handlers send it typed actions over a channel, and one goroutine runs them in order, so taps from several phones cannot interleave.
Every four seconds the manager reads the page state with a fixed script, and restarts the browser when it has exited, unless the phone closed it.

When a browser is already running on the profile (left by an earlier CouchMote), the manager reconnects to it instead of starting another.

## Page scripts

`internal/youtube` holds every script the browser runs: page status, search results, play/pause, seek, next, previous, fullscreen, back.
They are constants; the only value formatted into one is the seek offset, an integer clamped to ±60.
Input from the phone is used only as a validated search text (1 to 200 characters, no control characters) placed in a YouTube search URL, or an 11-character YouTube video ID placed in a watch URL.

## Phone remote

The phone page is static HTML, CSS and JavaScript embedded in the binary.
It polls a small state document about every two seconds and streams no video or audio.
It has a web app manifest, so it can be added to the home screen.

## Network

The server listens on 127.0.0.1 and, in `tailnet` mode, on each Tailscale address (100.64.0.0/10, fd7a:115c:a1e0::/48).
It looks for new Tailscale addresses every 30 seconds, since Tailscale often connects after login.
Every request is checked against its source address as well.

Decision records: [0001 Browser and volume control without dependencies](decisions/0001-browser-and-volume-control.md).
