# Security

## Reporting

Please report vulnerabilities privately through GitHub's "Report a vulnerability" button on the repository's Security tab. Do not open a public issue.

## What Lighthouse protects, and how

| Risk | Control |
|---|---|
| Stolen database or backup | Credentials are sealed with AES-256-GCM, bound to their row (AAD). The key is `master.key`, a separate 0600 file. Keep it out of backups of the database. |
| Over-powerful stored credentials | Only read-only credentials are stored. The form for each system shows how to create the narrowest one. Home Assistant has no read-only role: its token can call services. Treat it as sensitive. |
| Admin credentials for patching | Typed per job, kept in a memory-only vault (locked from swap where possible) for at most 10 minutes, zeroed after use, never logged or written. A restart forgets them. |
| Password guessing | argon2id, per-address and per-user limits, uniform timing for unknown users. |
| Stolen password | A second check is required: authenticator code (replay-protected) or phone approval with number matching. One-use backup codes. |
| Session theft or CSRF | Random tokens stored hashed, `HttpOnly`, `SameSite=Strict`, `__Host-` prefix over HTTPS, per-session CSRF token on every change. |
| XSS | Server-rendered HTML with no scripts. CSP `default-src 'none'; style-src 'self'; img-src 'self' data:`. |
| First-run takeover | `/setup` needs a one-time code printed only in the container log. |
| SSH man-in-the-middle | Host keys are pinned per system. There is no trust-on-first-use without showing you the fingerprint. |
| Self-signed targets | The certificate fingerprint is pinned instead of disabling verification. |
| Shell injection in hand-off jobs | Every job value is validated to a strict pattern, the script is passed as base64, and the exact script is shown before arming. |
| Single sign-on mistakes | Authorization code flow with PKCE, state and nonce. An empty allow-list admits no one. |

## Known limits

- Go strings and library internals can leave copies of a typed secret in process memory until the garbage collector reuses it. The vault zeroes its own copies. An experimental Go build (`GOEXPERIMENT=runtimesecret`, linux amd64 and arm64 only) can erase more, and is supported by the `secrets.Do` wrapper but is not the default build.
- Anyone who can read the container's memory or log, or who holds both the database and `master.key`, can read stored read-only credentials.
- The dashboard cannot protect a machine from an admin credential you type into a page served over a connection you do not trust. Use HTTPS.
- Docker start and stop is off by default and needs a proxy that allows writes (POST=1, which also allows creating containers). Each action asks for your password and a fresh authenticator code. See docs/docker-control.md.
- The Docker socket proxy exposes container settings including environment variables to anyone who can reach it. Publish it only to the dashboard.
