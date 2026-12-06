# 0001 Browser and volume control without dependencies

Date: 2026-12-06
Status: Proposed

## Context

CouchMote runs on a Windows mini PC by a TV with little memory, and on Linux.
It must show YouTube in a browser window the phone can steer, and set the TV's volume.
The program is Go with the standard library only, built without cgo so it cross-compiles from Linux.

Microsoft Edge is part of every Windows 10 and 11 installation and is updated by Windows.
Chromium browsers (Edge, Chrome, Brave) expose the Chrome DevTools Protocol (CDP) on a debugging port.
Firefox exposes WebDriver BiDi on the same `--remote-debugging-port` flag; its CDP support is switched off.
Chrome refuses remote debugging on the default profile, so a dedicated `--user-data-dir` is required.
With `--remote-debugging-port=0`, Chromium writes the chosen port to `DevToolsActivePort` in the profile and Firefox writes `WebDriverBiDiServer.json`; both bind 127.0.0.1.

On a fresh profile, YouTube shows a cookie consent dialog that swallows key presses, while scripts on the page and the player still work (measured 2026-12-06, Chromium 1252 and Firefox 158 headless).

## Decision

CouchMote starts the browser itself with a dedicated profile and `--remote-debugging-port=0`, reads the port from the profile's file, and connects over a WebSocket client written in-house (`internal/ws`, about 300 lines).
The client accepts only `ws://` URLs on a loopback address.

Edge, Chrome, Brave and Chromium are driven over CDP: one browser-level connection, attached to the page with a flat session (`Target.attachToTarget`).
Firefox is driven over WebDriver BiDi.
Both drivers implement one small interface: navigate, evaluate a fixed script, press a fixed key, back, activate, ping, close.
On Windows the default browser is Edge, so CouchMote downloads and installs nothing.

Play/pause, next, previous and fullscreen act on YouTube's player buttons or the video element through fixed scripts; the YouTube hotkeys are the fallback.
Arrow keys and Enter are sent as trusted key events through the protocol, not through the operating system, so they reach only the TV page.

On Windows, volume uses the Core Audio API: `IMMDeviceEnumerator::GetDefaultAudioEndpoint` and `IAudioEndpointVolume`, the same control as the taskbar slider.
The COM vtables are called with `syscall.SyscallN`, which passes the first four arguments in both integer and XMM registers, so the `float` argument of `SetMasterVolumeLevelScalar` arrives correctly without cgo.
On Linux, volume uses `pactl`.

Login start uses each system's per-user mechanism without administrator rights: the `HKCU\...\Run` registry value on Windows, written through `advapi32` with `syscall`, and an XDG autostart entry on Linux.

## Consequences

- No third-party Go module, no browser driver download (chromedriver, geckodriver), no PowerShell.
- Any local process of the same user can connect to the debugging port while the browser runs; this is the same exposure as any browser started with remote debugging.
- Two protocol drivers to maintain; each is under 250 lines and shares the transport.
- YouTube page changes can break the scripts for search results and player buttons; the key fallbacks keep basic control working.
- The Core Audio path is written against the documented vtable layout and is checked by `go vet` for Windows, but it has no automated test on Windows.

## Alternatives considered

- WebDriver through chromedriver or msedgedriver: an extra download that must match the browser version.
- Media keys through `SendInput`: reach whichever window has focus, cannot read the volume, and cannot search or open a video.
- `--remote-debugging-pipe`: needs inherited file descriptors 3 and 4, which `os/exec` on Windows cannot pass.
- A COM library such as go-ole: a dependency for six vtable calls.
- A Startup folder shortcut: writing a `.lnk` needs the `IShellLink` COM interface, more code than one registry value.
- Task Scheduler at logon: creating the task needs administrator rights.
