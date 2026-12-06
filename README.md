# CouchMote

CouchMote is a small, open-source YouTube remote for a TV box.
The TV shows YouTube in a dedicated browser window.
A phone controls it from a large, touch-friendly web page over a private Tailscale network.

It is deliberately narrower than a remote desktop tool:

- no screen streaming;
- no mouse precision or remote zooming;
- no arbitrary shell, URL, key or JavaScript control from the phone;
- no YouTube API key and no downloader.

CouchMote is one Go program with no third-party dependencies.
The main target is a Windows mini PC by the TV with Microsoft Edge (installed with Windows), Chrome, Brave or Firefox.
Linux with a desktop session and PulseAudio or PipeWire works too.

Contents: [Controls](#controls) · [Install on Windows](#install-on-windows) · [Install on Linux](#install-on-linux) · [Commands](#commands) · [Configuration](#configuration) · [Build](#build) · [Files](#files) · [Development](#development) · [License](#license)

## Controls

The phone remote has:

- YouTube search and result selection, and opening a YouTube video URL or ID;
- play/pause, ten-second seek, previous/next, fullscreen;
- back, YouTube home, Netflix home;
- arrow keys and OK for page navigation;
- TV volume and mute;
- closing the TV browser to free memory, and waking it again.

Previous and next work on YouTube only.

## Install on Windows

1. Install Tailscale on the TV box and on the phone, both in the same tailnet.
2. Copy `couchmote.exe` to a folder of your own, for example `C:\Users\NAME\CouchMote\`.
3. Double-click `couchmote.exe`.
   A console window shows the pairing code, and the TV browser opens fullscreen on the CouchMote setup page.
4. On the phone, open the address the setup page shows (`http://100.x.y.z:8791`) and enter the pairing code.
5. On the TV, tick **Start CouchMote automatically** if wanted and click **Finish setup**.
   The page shows the exact startup entry before it writes it.
   The TV switches to YouTube.

Sign in to YouTube once in the TV browser if you want subscriptions and recommendations; the dedicated profile keeps the sign-in.
Accept YouTube's cookie dialog there once as well: while it is open, YouTube ignores key presses.

Windows Defender Firewall may ask whether `couchmote.exe` may accept connections.
Allow it on private networks.

To start CouchMote at login without the setup page, run this in a console:

```bat
couchmote install
```

It prints the registry entry it will write under `HKEY_CURRENT_USER\Software\Microsoft\Windows\CurrentVersion\Run` and asks before writing it.
`couchmote uninstall` removes it.
At login a console window flashes for a moment while CouchMote restarts itself without one; its log is `%LOCALAPPDATA%\CouchMote\couchmote.log`.

## Install on Linux

Build the binary (see [Build](#build)) and install it:

```sh
install -Dm755 couchmote ~/.local/bin/couchmote
couchmote doctor
couchmote
```

CouchMote must run as the user who owns the visible desktop session.
`couchmote install` writes `~/.config/autostart/couchmote.desktop`.
For a systemd user service instead, see [`packaging/systemd/couchmote.service`](packaging/systemd/couchmote.service).

## Commands

| Command | What it does |
| --- | --- |
| `couchmote` or `couchmote serve` | Runs the remote and the TV browser. |
| `couchmote pair` | Prints a new pairing code (valid for ten minutes, usable once). |
| `couchmote status [--json]` | Shows the browser state, the page and the volume. |
| `couchmote revoke` | Forgets every paired phone. |
| `couchmote doctor` | Checks the browser, Tailscale, volume control and the startup entry. |
| `couchmote install [-y]` | Shows the per-user startup entry, asks, then writes it. |
| `couchmote uninstall [-y]` | Removes the startup entry. |
| `couchmote browser-setup` | Opens the TV browser profile in a normal window, for signing in while CouchMote is stopped. |
| `couchmote version` | Prints the version. |

`serve` flags override the environment: `--port N`, `--listen tailnet|loopback`, `--browser NAME`, `--profile-dir DIR`, `--background` (log to a file; used by the startup entry).

## Configuration

| Variable | Default | Meaning |
| --- | --- | --- |
| `COUCHMOTE_LISTEN` | `tailnet` | `tailnet` (loopback and the Tailscale addresses) or `loopback`. |
| `COUCHMOTE_PORT` | `8791` | HTTP port. |
| `COUCHMOTE_BROWSER` | `auto` | `auto`, `edge`, `chrome`, `brave`, `firefox`, `chromium`, or the path of a browser executable. `auto` tries Edge, Chrome, Brave, Firefox on Windows and Firefox, Chromium, Chrome, Brave, Edge elsewhere. |
| `COUCHMOTE_STATE_DIR` | `%LOCALAPPDATA%\CouchMote` or `$XDG_STATE_HOME/couchmote` | Sessions, log, browser profile. |
| `COUCHMOTE_PROFILE_DIR` | `<state>/profile-chromium` or `<state>/profile-firefox` | The dedicated browser profile. |
| `COUCHMOTE_SOCKET` | `<state>/couchmote.sock` or `$XDG_RUNTIME_DIR/couchmote.sock` | Local admin socket for `pair`, `status` and `revoke`. |
| `COUCHMOTE_HEADLESS` | unset | `1` runs the browser headless. For tests only. |

## Build

CouchMote needs Go 1.24 or later and no cgo, so both targets build on any system:

```sh
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o couchmote.exe .
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o couchmote .
```

Each binary is about 7 MB.

## Dependencies

None outside the Go standard library.
The WebSocket client, the Windows Core Audio calls and the Windows registry calls are written in-house; [docs/decisions/0001](docs/decisions/0001-browser-and-volume-control.md) gives the reasons.

## Files

| Path | Contents |
| --- | --- |
| `main.go` | The `couchmote` command. |
| `internal/server` | Phone API, setup page, embedded web assets. |
| `internal/browser` | Browser discovery and launch, CDP and BiDi drivers, the browser manager. |
| `internal/ws` | Minimal loopback-only WebSocket client. |
| `internal/youtube` | Fixed page scripts and input validation. |
| `internal/auth` | Pairing codes and hashed sessions. |
| `internal/audio` | Windows Core Audio and pactl volume. |
| `internal/autostart` | Per-user startup entry (Windows registry, XDG autostart). |
| `internal/admin` | Local admin socket. |
| `docs/architecture.md` | How the parts fit together. |
| `docs/decisions/` | Decision records. |

## Development

```sh
gofmt -l .
go vet ./...
GOOS=windows go vet ./...
go test ./...
```

The tests use fakes for the browser, the volume and the startup entry; they start no browser and open no network connection.
A live check against a real browser runs `couchmote` with `COUCHMOTE_HEADLESS=1`, `COUCHMOTE_LISTEN=loopback` and a throwaway `COUCHMOTE_STATE_DIR`.

## License

Licensed under either of:

- [Apache License, Version 2.0](LICENSE-APACHE)
- [MIT License](LICENSE-MIT)
