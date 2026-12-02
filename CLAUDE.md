# sigsocks

## Invariants

Each of these breaks silently if removed.

- `egress.Dial` appends a trailing dot to host names, so `/etc/resolv.conf` search domains (often a VPN's) are never tried.
- `egress` looks the interface up on every dial, so an adapter that is plugged back in with a new index keeps working.
- With `auto`, `egress` asks System Configuration for the interface on every dial and every DNS query, so a network switch takes effect on the next connection; `usable` rejects point-to-point and loopback interfaces, which is what keeps tunnels out.
- Go's resolver picks and names servers from `/etc/resolv.conf`; `dialDNS` swaps in the configured ones and `fixDNSError` corrects the name in errors.
- The `flock` on `<socket>.lock`, not the socket file, decides whether an instance is live: the kernel drops it when the process exits, even on a crash.
- The socket's folder is made `0700` before the socket exists, so no one else can reach the socket before its `chmod 0600`. An existing folder's mode is never changed; one that isn't private is refused.
- `launch` writes `user.js` only after it has claimed the socket, so a refused second launch never touches the running profile.
- The background copy runs in its own session (`Setsid`), so closing the terminal doesn't stop it. It unsets `SIGSOCKS_READY_FD` and marks that descriptor close-on-exec, so the browser inherits neither.
- A second `launch` of a running profile starts the browser again without `-no-remote`, and the running browser, though started with `-no-remote`, takes that as a new-window request. `openInRunning` does this only when the profile's `user.js` ends with the block for this socket, so a browser that starts instead still uses the proxy.
- `browser.Resolve` always takes the code requirement from the preset, never from the app on disk, so a look-alike bundle still fails the signature check.
- AppKit runs on the main goroutine (`menubar` locks it to the main thread), so with the menu the session waits on another goroutine and ends the process with `os.Exit` after closing; `menubar.New` is called only after the startup report, so a menu failure never fails a launch.
- With the menu, sigsocks outlives the browser, so a second `launch` can find no browser running. `openInRunning` then asks `profile.InUse` (the browser's `fcntl` lock on `.parentlock`) and starts the browser with `-no-remote`; without it, the browser could hand its window to another running browser that doesn't use the proxy.
