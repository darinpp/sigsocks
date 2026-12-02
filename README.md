# sigsocks

A small macOS SOCKS5 proxy that lets **one code-signed browser**, and no other program,
send its traffic out the network interface macOS uses for the internet (Wi-Fi, Ethernet,
iPhone USB), or a chosen one, bypassing whatever routes VPN or tunnel (`utun`) interfaces
would normally take. It works with any Gecko-based
browser that can use a SOCKS proxy over a Unix socket: Firefox and LibreWolf have presets,
and others can be added with their code requirement.
It runs as the logged-in user, with no root, no system extension and no installed service,
and it starts and stops with the browser.

## Quick start

```sh
go build -o bin/sigsocks ./cmd/sigsocks
./bin/sigsocks launch librewolf        # or firefox, or an app path
```

The browser opens with its own profile, and sigsocks goes to the background. Quit the
browser (⌘Q) and sigsocks stops. Add `-f` to keep it in the terminal and `-v` to log every
connection.

To start it like any other app, next to the browser you use normally:

```sh
./bin/sigsocks app librewolf           # makes ~/Applications/LibreWolf via sigsocks.app
```

## How it works

```
sigsocks launch librewolf
   ├─ writes the profile's user.js: SOCKS proxy = this profile's Unix socket
   ├─ starts the proxy on that socket, in the background
   ├─ starts LibreWolf with -profile <dir> -no-remote
   └─ stops when LibreWolf quits

LibreWolf profile ──Unix socket (0600)──▶ proxy ──IP_BOUND_IF──▶ en0, en12… ──▶ internet
                                            ▲
Any other program ──── refused: code-signature check fails
```

1. **Unix socket only.** It never listens on TCP. The socket folder is `0700` and the
   socket is `0600`. Each profile has its own socket and proxy.
2. **Peer code-signature check** on every connection: read the peer's audit token with
   `getsockopt(SOL_LOCAL, LOCAL_PEERTOKEN)`, get its code object with
   `SecCodeCopyGuestWithAttributes(kSecGuestAttributeAudit)`, and check it with
   `SecCodeCheckValidity` against a requirement compiled once at startup. A pass is cached
   per process, keyed on PID plus PID version.
3. **SOCKS5, no-auth, CONNECT only**, with IPv4, IPv6 and domain-name addresses and the
   standard reply codes. No UDP.
4. **Egress bound to the interface** with `IP_BOUND_IF` / `IPV6_BOUND_IF`, IPv4 and IPv6
   (Happy Eyeballs). By default (`-interface auto`) the interface is chosen again for every
   connection: the primary interface macOS reports (`State:/Network/Global/IPv4`, then
   `IPv6`), or, if that is a tunnel, the first connected service in the network service
   order. Point-to-point interfaces (`utun`, `ipsec`, `ppp`) and loopback are never used,
   and neither is an interface without a routable address. It never falls back to a
   tunnel: if no interface qualifies, or a named interface is down, the browser gets a
   SOCKS failure ("network unreachable") and a proxy error page.
5. **DNS inside the proxy**, sent over the same bound interface to the configured
   resolvers (default `1.1.1.1`, `1.0.0.1`), or with `-dns dhcp` to the ones the
   interface's network provides. `/etc/resolv.conf` servers and search domains (often a
   VPN's) are not used. The browser hands the proxy names, never looks them up itself.

## Usage

### `sigsocks launch [flags] BROWSER [browser args...]`

BROWSER is a preset (`firefox`, `librewolf`) or an app path. Arguments after it go to the
browser, e.g. a URL.

| Flag | Default |
| --- | --- |
| `-f`, `-foreground` | off: sigsocks goes to the background once the browser has started. With `-f` it stays in the terminal, logs there too, and Ctrl-C quits the browser and stops |
| `-v`, `-verbose` | off. See [Logging](#logging) |
| `-interface` | `auto`: the interface macOS uses for the internet, never a tunnel, chosen again for every connection, so switching from Wi-Fi to an iPhone over USB needs no restart. Or an interface name such as `en0`, used even when it is down |
| `-dns` | `1.1.1.1,1.0.0.1`: comma-separated IPs, optionally `ip:port`. `dhcp` uses the DNS servers the interface's network provides (DHCP, or IPv6 router advertisements), looked up again for every query, so moving to another Wi-Fi network switches to its servers |
| `-profile` | `~/Library/Application Support/sigsocks/BROWSER-profile` |
| `-socket` | `~/.local/state/sigsocks/NAME.sock`, named after the profile folder (`librewolf-profile` → `librewolf.sock`) |
| `-log` | `~/Library/Logs/sigsocks.log`. `-` logs to stderr only |
| `-menu` | on: a menu bar item offers New Window, Show Log and Quit, and **sigsocks stays running after the browser quits**, so New Window (or the `app` icon) can start the browser again. Quit in the menu stops everything. `-menu=false` turns it off: no menu, and sigsocks stops with the browser |
| `-linger` | `5s`: how long the proxy waits after the last browser process exits |

In the background (the default), the terminal waits until the browser has started and
prints one line, or the reason it couldn't start, with the matching exit status. sigsocks
then runs in its own session, so closing the terminal doesn't stop it.

### `sigsocks app [flags] BROWSER [browser args...]`

Makes an app, `~/Applications/BROWSER via sigsocks.app` by default, that runs
`sigsocks launch` with the same launch flags, BROWSER and browser args. It takes every
`launch` flag except `-f`, plus `-dir` (default `~/Applications`) and `-name` (default the
browser app's name plus " via sigsocks", e.g. `LibreWolf via sigsocks`).

- Opening the app while its browser runs opens a new window in that browser.
- If `launch` fails, the app shows the error in an alert.
- The app holds the path of the sigsocks binary that made it: after moving or deleting
  that binary, run `sigsocks app` again, which replaces the app.
- The app is a small script with the browser's icon, which you can change in Finder's Get
  Info. It isn't signed; only the browser's signature matters. It doesn't appear in the
  Dock while it runs; the browser it starts shows the browser's usual icon there. To tell
  its windows from the normal browser's, pick a different theme in its profile.

### `sigsocks serve -browser BROWSER [flags]`

Runs only the proxy, in the foreground until Ctrl-C, for testing and for browsers you
start yourself. Takes `-browser` (repeatable), `-requirement` (repeatable, a code
requirement string), `-socket` (default `~/.local/state/sigsocks/socks.sock`), `-interface`,
`-dns`, `-v` and `-log`.

Exit status: 0 after a clean stop, 1 on errors, 2 for bad usage, 3 when the socket is
already in use (`serve`), or the profile is and sigsocks couldn't open a window in its
browser (`launch`).

## Logging

Lines go to `~/Library/Logs/sigsocks.log`, and to the terminal with `-f`. In `launch`
mode they are tagged with the browser.

| Always | Only with `-v` |
| --- | --- |
| start, stop, browser exit | every accepted connection |
| every refused connection, with PID, path, Team ID and reason | one line per finished connection: destination, the address actually used, local address, bytes each way, duration |
| the first accepted connection of each browser process | |
| with `-interface auto`, the interface it starts using and every switch | |
| every failed request, with the SOCKS reply and why | |

```
[librewolf] accept rule=librewolf pid=42370 pidver=8039427 path="/Applications/LibreWolf.app/Contents/MacOS/librewolf" team="2S5C46ZFKS" id="net.librewolf.librewolf" cached=false
[librewolf] conn pid=42370 target=example.com:443 remote=172.66.147.243:443 local=192.168.1.20:54925 up=2586 down=6996 time=395ms
connect failed pid=32456 target=example.com:443 reply="network unreachable" err="gif0: interface is down"
reject reason="firefox: code failed to satisfy specified code requirement(s) (-67050)" pid=78624 pidver=7622229 path="/usr/bin/curl" team="" id="com.apple.curl"
```

## Lifetime

- **Quit the browser (⌘Q) or it crashes:** the proxy stops once no browser process it
  accepted is left, after `-linger` (5 s), and removes its socket. On macOS, Firefox and
  LibreWolf keep running after their last window closes, so closing windows isn't quitting.
- **The browser restarts itself** (after an update, or a Restart button): the new process
  isn't sigsocks's child, but if it connects within the linger time it is tracked, and the
  proxy stays up until it exits. A restart that takes longer, such as a slow update, leaves
  the browser without its proxy: pages fail with a proxy error (it never goes direct) until
  you quit it and launch again.
- **Launch the same profile again while it runs** (or open its app again): sigsocks starts
  the browser with that profile and the browser args, without touching the profile, and
  the running browser opens them in a new window. It does this only if the profile's
  `user.js` still ends with the block for this socket, so that a browser that starts
  instead, during the linger, also uses the proxy. Otherwise it exits with status 3.
  Different browsers or profiles each get their own proxy and can run side by side.
- **Stop sigsocks** (`kill`, or Ctrl-C with `-f`): it asks the browser to quit, kills it
  after 10 s if it hasn't, then stops. If sigsocks is killed outright, the browser keeps
  running but can't load pages until relaunched.

The spec asked for the socket to go within 2 s of quitting; with the default linger it
takes about 5 s. `-linger 1s` meets that at the cost of losing a browser that restarts
itself.

## Browsers

Nothing is tied to Firefox. `launch` takes a preset name or an app path; `serve` also takes
any code requirement, and can allow several browsers.

| Preset | App | Identifier | Team ID | Signer | Checked with |
| --- | --- | --- | --- | --- | --- |
| `firefox` | `/Applications/Firefox.app` | `org.mozilla.firefox` | `43AQ936H96` | Mozilla Corporation | Firefox 159.0.1 |
| `librewolf` | `/Applications/LibreWolf.app` | `net.librewolf.librewolf` | `2S5C46ZFKS` | Calibour Limited | LibreWolf 161.0 |

Preset requirements are the browsers' own designated requirements: an Apple anchor, a
Developer ID certificate chain, the bundle identifier and the Team ID. A browser installed
elsewhere is chosen by its app path; the preset is then found from the app's bundle
identifier, and the requirement still comes from the preset, never from the app on disk.

For another Gecko browser with `serve`, pass its designated requirement:

```sh
./bin/sigsocks serve -requirement "$(codesign -d -r- /Applications/Some.app 2>&1 | sed -n 's/^designated => //p')"
```

## Browser profile

`launch` keeps a managed block at the end of the profile's `user.js`, which the browser
applies at every start. It is rewritten at every launch; lines you add outside it are kept,
and because it comes last its values win. It sets (see `internal/profile`):

| Pref | Value | Why |
| --- | --- | --- |
| `network.proxy.type` | `1` | manual proxy |
| `network.proxy.socks` | `file://<socket path>` | SOCKS over a Unix socket (Mozilla bug 1211567) |
| `network.proxy.socks_port` / `socks_version` | `0` / `5` | |
| `network.proxy.socks_remote_dns`, `socks5_remote_dns` | `true` | the proxy resolves names |
| `network.proxy.http`, `network.proxy.ssl` | `""` | no HTTP proxy, so everything uses SOCKS |
| `network.proxy.failover_direct` | `false` | never go direct if the proxy is down |
| `network.http.http3.enable` | `false` | no QUIC/UDP |
| `media.peerconnection.enabled` | `false` | no WebRTC |
| `network.trr.mode` | `5` | DNS over HTTPS off |
| `network.dns.disablePrefetch`, `disablePrefetchFromHTTPS` | `true` | no local DNS prefetch |
| `network.http.speculative-parallel-limit` | `0` | no speculative connections |
| `network.predictor.enabled` | `false` | same, for versions that still have it (Firefox 159 doesn't) |
| `browser.shell.checkDefaultBrowser` | `false` | don't ask to be the default browser |

Pref names were checked against Firefox 159.0.1's built-in defaults. Browsers ignore names
they don't know.

## Security model

sigsocks controls who can **use the proxy**, not who can use the interface.

| Threat | Covered? |
| --- | --- |
| Other machines on the network | Yes: no TCP listener |
| Other macOS users | Yes: socket folder `0700`, socket `0600` |
| Other programs running as the same user | Yes: code-signature check |
| A program renamed to look like the browser | Yes: the check uses the signature, not the name or path |
| A program binding to the interface itself | No: any user process can do this without root |
| Code injected into the browser | Partly: hardened runtime, but `disable-library-validation` is set |
| An open connection passed to another process | No |
| Extensions inside the browser profile | No: keep the profile's extensions minimal |

The check fails closed: if the signer's Team ID changes, or the running browser's
signature can't be validated (for example after an update installed while it runs),
connections are refused until the requirement is updated or the browser restarts.

Traffic through this proxy skips any corporate tunnel, its inspection and corporate DNS.
Get IT or security sign-off before using it on a managed machine.

## Acceptance tests (from the spec)

| Test | Status |
| --- | --- |
| Spike: peer token + Security.framework accept a running Firefox, refuse an unsigned binary | Passed |
| Normal user; socket `0600` in a `0700` folder; no TCP listener | Passed |
| Pages load through the proxy and outbound sockets use `en0`'s address, while the default route is a `utun` tunnel | Passed (Firefox 159, LibreWolf 161, headless; Tailscale exit node as the default route) |
| Non-browser clients (Python, curl) are refused, with PID, path, Team ID and reason logged | Passed |
| An ad-hoc re-signed copy of Firefox is refused | Not run yet |
| The system resolver sees no lookups for sites the profile visits | Passed, by watching mDNSResponder's log instead of `tcpdump` (no sudo needed): `log stream --predicate 'process == "mDNSResponder"' --style compact \| grep -E '\((firefox\|librewolf\|plugin-container)\)'` stays empty while browsing |
| No WebRTC local addresses; no HTTP/3 in `about:networking` | Not run yet (prefs set) |
| Quitting stops the proxy and removes the socket within 2 s, also on crash or launcher kill | Passed with `-linger 1s`; about 5 s with the default |
| Launching again leaves the first session's proxy running | Passed |
| Interface down: proxy error, nothing goes out another interface | Passed (simulated with the down interface `gif0`) |
| `-interface auto` follows the primary interface and skips tunnels | Passed: with Wi-Fi off, Firefox loaded pages over iPhone USB (`en12`) while Zscaler and Tailscale tunnels were up |
| A browser update installed while it runs | Not run yet |
| Unit tests: SOCKS5 parsing and replies, requirement matching, `IP_BOUND_IF` control | Passed |

## Layout

| Path | What |
| --- | --- |
| `cmd/sigsocks` | `launch`, `app` and `serve` commands, flags, logging, signals, going to the background |
| `internal/server` | Socket setup (0700 folder, 0600 socket, stale-socket cleanup, single-instance lock), peer check per connection, graceful shutdown (5 s) |
| `internal/peer` | `LOCAL_PEERTOKEN` + Security.framework via purego, behind a mockable `Checker`; per-process pass cache |
| `internal/cf` | CoreFoundation helpers and framework loading, via purego (no cgo) |
| `internal/menubar` | The menu bar item (AppKit through purego); must run on the main thread |
| `internal/socks5` | SOCKS5 handshake, CONNECT, reply codes, relaying with half-close |
| `internal/egress` | Interface-bound dialer and DNS resolver; `auto` reads the primary interface and service order from System Configuration |
| `internal/browser` | Browser presets (identifier, app path, executable, code requirement) |
| `internal/profile` | The managed `user.js` block and per-profile socket names |
| `internal/procwatch` | kqueue process-exit watcher, for any process of the same user |
| `internal/launch` | Decides when a launched session is over (browser gone, plus linger) |
| `internal/appbundle` | Writes the app `sigsocks app` makes: `Info.plist`, icon, and the script that runs `launch` |

## Development

Requires macOS and Go 1.25+. There is no cgo: the system frameworks are called through
[purego](https://github.com/ebitengine/purego), so no Xcode tools are needed to build.

```sh
go test ./...                                   # unit tests + checks against real processes
SIGSOCKS_BROWSER=firefox go test -run RealBrowser -v ./internal/peer
SIGSOCKS_NET=1 go test -run 'RealNetwork|NetworkDNS|Primary' -v ./internal/egress   # DNS and a connection over the primary interface
```

`SIGSOCKS_BROWSER` takes a preset name or an app path. The `RealBrowser` test starts the
browser headless with a throwaway profile that points its SOCKS proxy at a test socket,
then checks that every connection it makes passes its preset and is refused by the others.

## Out of scope

UDP (SOCKS5 UDP ASSOCIATE), HTTP/3 and WebRTC (the profile turns these off),
Chromium-based browsers (they can't use a proxy over a Unix socket), and a GUI.

## License

[Apache License 2.0](LICENSE).
