# CouchMote

YouTube remote for a TV box: the TV shows YouTube in its own browser window, a phone drives it from a web page over Tailscale.

No screen streaming, no mouse, no shell, no arbitrary URLs or keys from the phone, no YouTube API key.
One Go program, standard library only.


## Layout

- `main.go`: The `couchmote` command.
- `internal/server/`: Phone API, setup page, embedded web assets.
- `internal/browser/`: Finds and starts the browser; CDP (Edge, Chrome, Brave) and BiDi (Firefox) drivers.
- `internal/ws/`: Minimal WebSocket client, loopback only.
- `internal/youtube/`: The fixed page scripts and input checks.
- `internal/auth/`: Pairing codes, hashed sessions.
- `internal/audio/`: Volume: Windows Core Audio, pactl elsewhere.
- `internal/autostart/`: Start at login: HKCU Run key, XDG autostart.
- `internal/admin/`: Local socket for `pair`, `status`, `revoke`.
- `docs/`: [How it fits together](docs/architecture.md), [decisions](docs/decisions/).
- `packaging/`: systemd user unit, desktop entry.


## Status

The Go rewrite of the earlier Rust version. Main target: a Windows mini PC with Edge, Chrome, Brave or Firefox. Linux with PulseAudio or PipeWire works too.

| Check                         | Windows | Linux |
|-------------------------------|---------|-------|
| Builds                        | Y       | Y     |
| `go vet`, unit tests (fakes)  | Y       | Y     |
| Run against Chromium, Firefox | N       | Y     |
| Run on a real TV box          | N       | N     |

The phone has: search, open a video by URL or ID, play/pause, seek ±10 s, previous/next (YouTube only), fullscreen, back, YouTube and Netflix home, arrows and OK, volume and mute, close and wake the browser.


## Use

Windows: Tailscale on the box and the phone, same tailnet. Run `couchmote.exe`; it prints a pairing code and opens the setup page fullscreen. On the phone open the address the page shows (`http://100.x.y.z:8791`) and enter the code. Tick **Start CouchMote automatically** and **Finish setup**.

Sign in to YouTube once in the TV window and accept its cookie dialog (while it is open YouTube ignores keys). Allow `couchmote.exe` on private networks when the firewall asks.

Linux: `install -Dm755 couchmote ~/.local/bin/couchmote`, then `couchmote doctor`, then `couchmote`, as the user of the visible desktop session.

| Command | Does |
|---------|------|
| `couchmote [serve]` | Runs the remote and the TV browser. Flags: `--port N`, `--listen tailnet\|loopback`, `--browser NAME`, `--profile-dir DIR`, `--background`. |
| `couchmote pair` | New pairing code, ten minutes, one use. |
| `couchmote status [--json]` | Browser state, page, volume. |
| `couchmote revoke` | Forgets every paired phone. |
| `couchmote doctor` | Checks browser, Tailscale, volume, startup entry. |
| `couchmote install [-y]`, `uninstall [-y]` | Writes or removes the startup entry; shows it and asks first. |
| `couchmote browser-setup` | Opens the TV profile in a normal window, for signing in. |

Environment, all optional: `COUCHMOTE_LISTEN` (`tailnet`), `COUCHMOTE_PORT` (`8791`), `COUCHMOTE_BROWSER` (`auto`, a name or a path), `COUCHMOTE_STATE_DIR`, `COUCHMOTE_PROFILE_DIR`, `COUCHMOTE_SOCKET`; see [.env.example](.env.example).


## Build

Go 1.24, no cgo:

```sh
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o couchmote.exe .
GOOS=linux   GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o couchmote .
gofmt -l . && go vet ./... && GOOS=windows go vet ./... && go test ./...
```

About 7 MB each. Tests use fakes: no browser, no network.


## License

Apache-2.0 or MIT, at your option.
