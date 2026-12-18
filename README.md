# updmon

A small, read-only-by-default dashboard that tells you what in your homelab needs updating.

One static Go binary in one container (about 20 MB image, about 20 MB of RAM idle, about 40 MB peak while checking a sign-in).
No agent runs on anything you monitor. It uses read-only API tokens and SSH.

| Watches | How | Credential it needs |
|---|---|---|
| Proxmox VE host | `apt/update` API: pending Debian and Proxmox packages, plus node, VM, LXC and storage use | API token with the `PVEAuditor` role |
| TrueNAS | WebSocket API: newer release on your train, pool health and size | API key for a user with only `SYSTEM_UPDATE_READ` |
| Home Assistant | `update.*` entities: Core, OS, Supervisor, add-ons | Long-lived token (see the caveat in [docs/credentials.md](docs/credentials.md)) |
| Debian or Ubuntu VM or LXC | `apt list --upgradable` over SSH, reboot-required, disk, memory | Dedicated SSH key, no passphrase |
| Docker containers | Read-only socket proxy and registry digest or tag checks | None (network access to the proxy) |

Alerts go to ntfy, Gotify, Telegram, Discord, Slack, Matrix, Mattermost, Teams, Pushover, Pushbullet, Bark, SMTP, Home Assistant or any webhook, through [Shoutrrr](https://shoutrrr.nickfedor.com/).
The first check of a system is a silent baseline. After that you hear only about *new* updates and about checks that start failing.

## Quick start

```sh
docker run -d --name updmon -p 8443:8080 -v updmon-data:/data -e TZ=Europe/London ghcr.io/faithbhasi/homelab-dashboard:latest
docker logs updmon      # prints the one-time setup code
```

Open `https://<host>:8443`, accept the self-signed certificate once, enter the setup code, choose a password (12 characters or more),
scan the authenticator QR code, and save the backup codes. Then add your systems under **Systems**. Each form includes the steps
to create the least-privilege credential for it. `compose.yml` is a ready example.

For a trusted certificate, run it behind your reverse proxy with `UPDMON_TLS=off` and `UPDMON_TRUST_PROXY=1`.

## How it keeps secrets

- Stored credentials are encrypted with AES-256-GCM using a key file in `/data` that is never in the database. Back up `master.key` separately.
- Every stored secret needs at least 25 characters (spaces allowed), and the monitoring credentials are read-only.
- Nothing powerful is stored. Admin credentials for patching are typed per job, held in memory for minutes, used once and wiped. See [docs/patching.md](docs/patching.md).
- Sign-in is a password plus a second check: an authenticator app, or an approval tap on your phone through Home Assistant (off until you test it). Optional OIDC single sign-on.
- Strict Content-Security-Policy, no JavaScript, no external assets, CSRF tokens, rate limits, hashed session tokens, an audit log of every change.

Details and the threat model are in [SECURITY.md](SECURITY.md).

## Patching (opt-in, off by default)

Nothing can change a machine until you switch a system on for patching and arm a job with an admin credential you type for that job.
The machine does the work itself from a one-shot systemd timer, so a final reboot or the recreation of this dashboard does not depend on the dashboard.
Read [docs/patching.md](docs/patching.md) first.

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `UPDMON_ADDR` | `:8080` | listen address |
| `UPDMON_DATA` | `/data` | database, master key, certificate |
| `UPDMON_TLS` | `self-signed` | `self-signed`, `off` (behind your own proxy) or `files` (`UPDMON_TLS_CERT`, `UPDMON_TLS_KEY`) |
| `UPDMON_TRUST_PROXY` | off | `1` to read the client address from the last entry of `X-Forwarded-For` (your proxy must append the address it saw) |
| `UPDMON_MASTER_KEY_FILE` | `<data>/master.key` | keep the key outside the data volume |
| `UPDMON_SETUP_CODE` | random, logged | first-run code |
| `UPDMON_MEMLIMIT_MB` | `120` | soft Go memory limit |
| `UPDMON_HA_PUSH_URL`, `UPDMON_HA_PUSH_SECRET` | off | phone approval, see [docs/home-assistant-approval.md](docs/home-assistant-approval.md) |
| `UPDMON_OIDC_ISSUER`, `_CLIENT_ID`, `_CLIENT_SECRET`, `_REDIRECT_URL`, `_ALLOWED` | off | single sign-on |

The nightly check time, alert mode (daily or weekly) and the patching unlock window are set on the **Settings** page.

## Build

```sh
go vet ./... && CGO_ENABLED=1 go test -race ./...
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o updmon ./cmd/updmon
```

Images for amd64, arm64 and armv7, and a 386 binary, are built by the release workflow.

MIT licence.
