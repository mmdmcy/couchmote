# Security

CouchMote is designed for one trusted TV box and one private Tailscale network.
It is not a public web service.

## Defaults

- HTTP binds to 127.0.0.1 and the machine's Tailscale addresses only.
- Requests from addresses that are neither loopback nor Tailscale are rejected.
- The phone must pair with a one-time code before any control works.
- Pairing codes are eight random digits, expire after ten minutes, work once, and are rate limited to eight failures per source address per five minutes.
- A paired phone holds a random 256-bit token in an `HttpOnly`, `SameSite=Strict` cookie for 30 days.
  Only SHA-256 hashes of tokens are stored, in a file readable by the user only.
- Control requests must be JSON, and a browser `Origin` must match the `Host`.
- Pages carry a strict Content Security Policy and `X-Frame-Options: DENY`.
- The setup page and its API answer only loopback requests that name a loopback host.
- The phone can send only a fixed list of actions, a search text and YouTube video URLs or IDs.
  It cannot send a URL, a script or a key of its own choosing to the browser.
- The browser's debugging port is chosen at random and bound to 127.0.0.1 by the browser.
  CouchMote's WebSocket client refuses any endpoint that is not loopback.
- The browser uses a dedicated profile, separate from the user's own browser.
- The startup entry is per user and needs no administrator rights.
  `couchmote install` and the setup page show it before writing it.
- CouchMote downloads nothing and runs no shell or PowerShell commands.

## Limits

While the TV browser runs, any program running as the same user on the TV box can connect to its debugging port.
Treat the TV box's user account as trusted.

## Sensitive local state

The dedicated browser profile can hold YouTube and Netflix sign-ins and must be treated as private.
CouchMote keeps it, the session hashes and its log below the state directory (`%LOCALAPPDATA%\CouchMote` on Windows).
Do not copy that directory into a repository or an untrusted backup.

Do not expose port 8791 through port forwarding.
For a browser-trusted HTTPS URL, put the loopback listener behind a restricted Tailscale Serve configuration.

## Reporting a vulnerability

Do not publish pairing codes, session files, browser profiles, tailnet hostnames or logs in a public issue.
Contact the repository owner with the smallest reproducible description possible.
