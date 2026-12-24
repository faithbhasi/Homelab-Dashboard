# Security

## Reporting

Please report vulnerabilities privately through GitHub's "Report a vulnerability" button on the repository's Security tab. Do not open a public issue.

## What Lighthouse protects, and how

| Risk | Control |
|---|---|
| Stolen database or backup | Credentials are sealed with AES-256-GCM, bound to their row (AAD). The key is `master.key`, a separate 0600 file. Keep it out of backups of the database. |
| Over-powerful stored credentials | Only read-only credentials are stored. The form for each system shows how to create the narrowest one. Home Assistant has no read-only role: its token can call services. Treat it as sensitive. |
| Admin credentials for patching | Typed per job, kept in a memory-only vault (locked from swap where possible) for at most 10 minutes, zeroed after use, never logged or written. A restart forgets them. |
| Updates run from the dashboard | Off by default (Notify only). Update now runs only the commands shown first, as plain arguments (no shell), over an SSH login typed for that run, with a pinned host key. Container updates use the read-only Docker API plus SSH, so no writable socket proxy is needed. One job at a time, disk check, health check, stop at first failure, alert on failure, one-click rollback. See [docs/updates.md](docs/updates.md). |
| Lighthouse acting without being asked | Off until you set it up. Settings > Security has a switch per action (update, arm, schedule, script, save a login, restart) that makes the server ask for your password **and** a fresh authenticator code; restarts and stops ask by default, the others do not. Making a switch less strict always asks (single sign-on: a fresh re-authentication at the identity provider, used once). Normal actions you press yourself need only a signed-in session, with CSRF protection, rate limiting and an audit entry. |
| Stored SSH logins and registry tokens | Optional. Sealed with AES-256-GCM bound to their name, never shown again, erased when the system leaves Armed mode. Use a dedicated user with a sudoers allowlist and, if you like, an SSH key restricted with `command=`. |
| Password guessing | argon2id, per-address and per-user limits, uniform timing for unknown users. |
| Stolen password | A second check is required, unless the owner switched the sign-in code off and accepted the risk: authenticator code (replay-protected) or phone approval with number matching. One-use backup codes. |
| Session theft or CSRF | Random tokens stored hashed, `HttpOnly`, `SameSite=Strict`, `__Host-` prefix over HTTPS, per-session CSRF token on every change. |
| XSS | Server-rendered HTML, no inline script or style. CSP `default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'`. Only five small same-origin scripts exist: `filter.js` (filters apps as you type, keyboard shortcuts, jump menu), `board.js` (drag and resize in Overview edit mode, loaded only there), `livelog.js` (shows a running job's log as it arrives, loaded only on a job page) and `livepage.js` (keeps the Overview, Systems and Automation pages current in place, loaded only there) and `clockpick.js` (the calendar and clock for date and time fields; it makes no requests). `livelog.js` and `livepage.js` make requests, to `/jobs/{id}/stream` and `/live/events` and the page's own address on the same origin, which is why the policy allows `connect-src 'self'` and nothing else. Log lines are redacted (passwords, tokens, keys) when stored and again when sent, and shown with `textContent`, never as HTML. |
| First-run takeover | `/setup` needs a one-time code printed only in the container log. |
| SSH man-in-the-middle | Host keys are pinned per system. There is no trust-on-first-use without showing you the fingerprint. |
| Self-signed targets | The certificate fingerprint is pinned instead of disabling verification. |
| Shell injection in hand-off jobs | Every job value is validated to a strict pattern, the script is passed as base64, and the exact script is shown before arming. |
| Single sign-on mistakes | Authorization code flow with PKCE, state and nonce. An empty allow-list admits no one. |

## Known limits

- Go strings and library internals can leave copies of a typed secret in process memory until the garbage collector reuses it. The vault zeroes its own copies. An experimental Go build (`GOEXPERIMENT=runtimesecret`, linux amd64 and arm64 only) can erase more, and is supported by the `secrets.Do` wrapper but is not the default build.
- Anyone who can read the container's memory or log, or who holds both the database and `master.key`, can read stored read-only credentials.
- The dashboard cannot protect a machine from an admin credential you type into a page served over a connection you do not trust. Use HTTPS.
- Docker start and stop is off by default. It goes over SSH with the update login, or through a proxy that allows writes (POST=1, which also allows creating containers). Each action needs a signed-in session, CSRF protection and is audited. See docs/docker-control.md. Updating containers does not need it (docs/updates.md).
- A stored SSH login in Armed or Scheduled mode can run whatever its remote user is allowed to. Limit it with a sudoers allowlist, and with `command=` on its key. On a Docker machine, count that login as an administrator all the same: whoever may run `docker compose` as root can start a container that reaches the whole machine.
- Rolling back to the previous image relies on that image still being on the machine; `docker image prune` removes it.
- The Docker socket proxy exposes container settings including environment variables to anyone who can reach it. Publish it only to the dashboard.
