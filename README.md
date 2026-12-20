# Lighthouse

A small, read-only-by-default dashboard that tells you what in your homelab needs updating.

One static Go binary in one container (about 7 MB image, about 20 MB of RAM idle, about 40 MB peak while checking a sign-in).
No agent runs on anything you monitor. It uses read-only API tokens and SSH.

| Watches | How | Credential it needs |
|---|---|---|
| Proxmox VE host | `apt/update` API: pending Debian and Proxmox packages, plus node, VM, LXC and storage use | API token with the `PVEAuditor` role |
| TrueNAS | WebSocket API: newer release on your train, pool health and size | API key for a user with only `SYSTEM_UPDATE_READ` |
| Home Assistant | `update.*` entities: Core, OS, Supervisor, add-ons | Long-lived token (see the caveat in [docs/credentials.md](docs/credentials.md)) |
| Debian or Ubuntu VM or LXC | `apt list --upgradable` over SSH, reboot-required, disk, memory | Dedicated SSH key, no passphrase |
| Docker containers | Read-only socket proxy and registry digest or tag checks | None (network access to the proxy). Optional start and stop: [docs/docker-control.md](docs/docker-control.md) |

Optional, off by default: update systems and containers from the dashboard ([docs/updates.md](docs/updates.md): Notify only, Manual, Armed or Scheduled per system), restart containers, start, stop or reboot VMs and LXCs, and run these on a schedule ([docker-control.md](docs/docker-control.md), [proxmox-control.md](docs/proxmox-control.md), [schedules.md](docs/schedules.md), [scripts.md](docs/scripts.md)).

The **Status** page (account menu) shows 30 days of check results per system, 7-day CPU, memory and disk trends for Proxmox and TrueNAS nodes, guests and pools (sampled about every 15 minutes, kept 7 days), and what needs attention now.

Alerts go to ntfy, Gotify, Telegram, Discord, Slack, Matrix, Mattermost, Teams, Pushover, Pushbullet, Bark, SMTP, Home Assistant or any webhook, through [Shoutrrr](https://shoutrrr.nickfedor.com/).
The first check of a system is a silent baseline. After that you hear only about *new* updates and about checks that start failing.

## Quick start

From a fresh clone (no published image needed; Docker builds it, about a minute):

```sh
git clone https://github.com/faithbhasi/homelab-dashboard.git && cd homelab-dashboard
docker compose up -d --build
docker compose logs      # prints the one-time setup code
```

Or, once an image has been published to the registry:

```sh
docker run -d --name lighthouse -p 8443:8080 --memory 100m --memory-swap 100m -v lighthouse-data:/data -e TZ=Europe/London ghcr.io/faithbhasi/lighthouse:latest
docker logs lighthouse      # prints the one-time setup code
```

Open `https://<host>:8443`, accept the self-signed certificate once, enter the setup code, choose a password (12 characters or more),
scan the authenticator QR code, and save the backup codes. Then add your systems under **Systems**. Each form includes the steps
to create the least-privilege credential for it. `compose.yml` is a ready example.

Keep the `-v lighthouse-data:/data` part: that volume is where your settings live, so updating or recreating the container never loses them. See [docs/upgrading.md](docs/upgrading.md).

For a trusted certificate, run it behind your reverse proxy with `UPDMON_TLS=off` and `UPDMON_TRUST_PROXY=1`.

## How it keeps secrets

- Stored credentials are encrypted with AES-256-GCM using a key file in `/data` that is never in the database. Back up `master.key` separately.
- Every stored secret needs at least 25 characters (spaces allowed), and the monitoring credentials are read-only.
- Nothing powerful is stored unless you opt in. Admin credentials for patching are typed per job, held in memory for minutes, used once and wiped. Armed and Scheduled modes store a dedicated, low-privilege SSH login encrypted, and need your password and an authenticator code to switch on. See [docs/patching.md](docs/patching.md).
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
| `UPDMON_MEMLIMIT_MB` | `80` | soft Go memory limit (the container is capped at 100 MB) |
| `UPDMON_HA_PUSH_URL`, `UPDMON_HA_PUSH_SECRET` | off | phone approval, see [docs/home-assistant-approval.md](docs/home-assistant-approval.md) |
| `UPDMON_OIDC_ISSUER`, `_CLIENT_ID`, `_CLIENT_SECRET`, `_REDIRECT_URL`, `_ALLOWED` | off | single sign-on |

## Look and feel

**Settings → Appearance** sets the theme (light, dark, or match your device), an accent colour, roomy or compact spacing, and the name shown in the header.
The sun and moon button in the header cycles the theme. Give a system a **Group** to keep related systems together on the Overview. **Arrange tiles** on the Overview lets you reorder, hide or resize tiles, pick which figures (CPU, memory, storage, uptime) each tile shows, and set how often each system refreshes.

**Apps** is a launcher: each app is a tile on the Overview that opens in a new tab, with an optional status dot. Link an app to a monitored system and its tile shows waiting updates with a **Patch** button. **Widgets** (in the account menu) adds a clock, weather (the server asks open-meteo.com every 15 minutes at most), a container list and notes. The page runs no script, so the clock shows the time when the page loads and the Overview reloads once a minute while a clock is shown.
All of it is plain server-side CSS: still no JavaScript and nothing loaded from outside.

## Backups

A snapshot of the database is saved once a day to `/data/backups` (the newest 7 are kept), and **Settings → Backup** downloads one on demand after you re-enter your password.
Credentials in a snapshot stay encrypted, so a restore also needs `master.key`. Details are in [docs/upgrading.md](docs/upgrading.md).

How often data refreshes (once a day, or every few minutes or hours), the nightly check time, alert mode (daily or weekly) and the patching unlock window are set on the **Settings** page.

## Build

```sh
go vet ./... && CGO_ENABLED=1 go test -race ./...
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o lighthouse ./cmd/updmon
```

Images for amd64, arm64 and armv7, and a 386 binary, are built by the release workflow.

MIT licence.
