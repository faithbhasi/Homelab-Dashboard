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

**Alerts** on your phone, by chat or email, with a box for each kind of event: sign-ins, checks, apps that stop, start or fail, and updates. Step-by-step setup with Home Assistant, with one automation to copy for all of them: [docs/alerts.md](docs/alerts.md#your-phone-through-home-assistant).

How the parts connect: [docs/architecture.html](docs/architecture.html) (download it and open it in a browser).

The **Overview** shows (patching status and history, under *History*) 30 days of check results per system, 7-day CPU, memory and disk trends for Proxmox and TrueNAS nodes, guests and pools (sampled about every 15 minutes, kept 7 days), and what needs attention now.

Alerts go to ntfy, Gotify, Telegram, Discord, Slack, Matrix, Mattermost, Teams, Pushover, Pushbullet, Bark, SMTP, Home Assistant or any webhook, through [Shoutrrr](https://shoutrrr.nickfedor.com/).
The first check of a system is a silent baseline. After that you hear only about *new* updates and about checks that start failing.

## Quick start

From a fresh clone (no published image needed; Docker builds it, about a minute). It goes into `~/docker/lighthouse`; put another
folder there if you like, updates stay in the folder you choose:

```sh
git clone https://github.com/faithbhasi/lighthouse.git ~/docker/lighthouse && cd ~/docker/lighthouse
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
- Nothing powerful is stored unless you opt in. Admin credentials for patching are typed per job, held in memory for minutes, used once and wiped. A stored login (needed for armed updates and maintenance windows) is a dedicated, low-privilege SSH login kept encrypted. Changing the address or host key of a system erases it. See [docs/patching.md](docs/patching.md).
- **Settings > Security** chooses which actions ask for your password and a code, signs you out when idle (30 minutes by default), and lists sign-ins and signed-in devices.
- Sign-in is a password plus a second check: an authenticator app, or an approval tap on your phone through Home Assistant (off until you test it). Optional OIDC single sign-on.
- Strict Content-Security-Policy (see [Scripts](#scripts)), no external assets, CSRF tokens, rate limits, hashed session tokens, an audit log of every change.

Details and the threat model are in [SECURITY.md](SECURITY.md).

## Scripts

Pages work without JavaScript. Small same-origin files in `/static` add conveniences and nothing depends on them:

- `filter.js` (every page): filters apps and bookmarks as you type, `/` focuses the filter box, Ctrl or Cmd with K opens the jump menu. It makes no requests and stores nothing.
- `board.js` (only on Overview edit mode): drags and resizes widgets, then puts the result in the Save form. Without it use *Set positions with a form*. It makes no requests.
- `livelog.js` (only on a job page while the job has not finished): shows the job's log line by line as it is produced, over a same-origin Server-Sent Events stream (`/jobs/{id}/stream`, needs your session). Without it the page reloads every few seconds instead. Log lines are redacted and shown as text.
- `livepage.js` (Overview, Systems, Automation): while a check or job runs, when a result comes in and once a minute it fetches the page again in the background and swaps in only the parts that changed (so **Check for updates** shows an animation and then the new time and counts, with no reload). A signed-in event stream (`/live/events`) tells it when to fetch; it carries no data. Without it the page reloads itself every few seconds while something runs, using a meta refresh inside `<noscript>`.
- `clockpick.js` (every page with a time field): a calendar and a digital clock (scroll columns, free typing) on top of the plain date and time inputs, in the 12 or 24-hour style chosen in Settings. The form still posts a date as `YYYY-MM-DD` and a time as `HH:MM`, read in the container's time zone, which is shown next to the value. Without it the browser's own date and time inputs are used. It makes no requests.

- `look.js` (Settings, Appearance): shows a change in the preview before you save it. Without it, save to see it.
- `audit.js` (Settings, Audit): loads a day or a week when you open it. Without it each opens as a link.
- `idle.js` (every page once signed in): tells the server about real use at most once a minute, and warns one minute before you are signed out for being idle. The server decides; without the script you are still signed out.

The policy is `default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; font-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'`: no inline script or style, nothing from other origins.

## Where things are

| Page | Where |
|---|---|
| Overview, Notifications, patching status and History | **Overview** (left rail) |
| Servers, VMs, LXCs, Containers, add or edit a system | **Systems** |
| Pending updates, schedules, scripts, jobs | **Automation** |
| General, Alerts, Security, Audit, Appearance, Backup | **Settings** (rail) |
| Move, resize, add and change widgets; Apps and bookmarks | **Customise** on the Overview |
| Theme, colours, font, background, name and logo, custom CSS | **Settings → Appearance** |
| Export and import the layout | **Settings → Backup** |

Old addresses (`/status`, `/containers`, `/guests`, `/schedules`, `/scripts`, `/jobs`, `/patch`, `/apps`, `/widgets`, `/board`) redirect to the new place. The left rail shows icons only by default; the toggle at its foot shows names.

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

**Settings → Appearance** sets the theme (Light, Dark, Dev, or match your device) or a ready-made look, an accent for Light and one for Dark, spacing, font, corners, cards, background, name and logo. A preview shows each change before you save it. The three fonts are served by Lighthouse and cover Latin letters.
The sun and moon button in the header cycles the theme. How often one system is checked is set on its own form, under **Check every**.

**Apps and bookmarks** is one section: a logo with the name below, which opens in a new tab. Pointing at a tile, focusing it or holding it shows its status, CPU, RAM, last check, last patch and host when it is linked to a system or container. Drag tiles to rearrange them. **Customise** on the Overview adds a clock, weather (the server asks open-meteo.com every 15 minutes at most), a container list and notes. The clock shows the time when the page loads and the Overview reloads on its own while a clock is shown, so no script is needed for it.
Everything is server-rendered. The few small scripts that exist are listed under [Scripts](#scripts), and nothing is loaded from outside.

## Backups

A snapshot of the database is saved once a day to `/data/backups` (the newest 7 are kept), and **Settings → Backup** downloads one on demand and restores one, both after your password and a code.
Credentials in a snapshot stay encrypted, so a restore also needs `master.key`. Details are in [docs/upgrading.md](docs/upgrading.md).

How often data refreshes (once a day, or every few minutes or hours), the nightly check time, alert mode (daily or weekly) and the patching unlock window are set on the **Settings** page.

## Build

```sh
go vet ./... && CGO_ENABLED=1 go test -race ./...
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o lighthouse ./cmd/updmon
```

Images for amd64, arm64 and armv7, and a 386 binary, are built by the release workflow.

MIT licence.
