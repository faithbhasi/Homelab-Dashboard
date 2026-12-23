# Updating from the dashboard

Lighthouse can run updates for you, not only tell you about them. Everything is **off by default**: a system starts in **Notify only**, which is the read-only monitoring Lighthouse has always done.

## What Lighthouse may do, per system

Lighthouse never updates anything unless you ask. The only per-system setting is one switch:

- **Notify only** (Systems > a system > Update settings): Lighthouse watches the system and tells you about updates, and refuses to update it, whatever else is set. Switching it on also erases a stored login and pauses the system's window. Switching it off needs no password.

Everything else is something you do, not a mode you pick:

| You do this | What Lighthouse then does | Asks for your password and a code |
|---|---|---|
| Press **Update now** and type a login | Runs the update once, shows the commands and the live log, wipes the login afterwards. | if *Updating now* is on |
| **Arm an update** for a time | Runs it once at that time. | if *Arming an update* is on |
| **Save a login** (encrypted, AES-256-GCM under `master.key`) | Can sign in by itself for armed updates and windows. | if *Saving a login* is on |
| Set up a **maintenance window** or an **Update schedule** in Automation | Updates by itself on chosen days at a start time. | if *Creating or changing a schedule* is on |
| Turn on **Allow Lighthouse to update this container** and **Also by itself in the maintenance window** | Includes that container in the window. | the second one, if the schedule switch is on |

The switches are in **Settings > Security**.

Older versions called these Notify, Manual, Armed and Scheduled modes. They still exist inside the database so nothing breaks on upgrade, and are now worked out from what you set up; they are no longer shown or chosen.

## The update dialog

Every **Update now** or update badge opens one dialog over the page you are on. The left side lists what will update with its exact commands and asks for the SSH login. The right side offers two choices:

- **Update now** (the default): starts at once and shows the commands and a live log in the dialog.
- **Arm an update**: runs once at a date and time you pick, within the maximum hours ahead set in Settings. 

Recurring updates are not in the dialog: create an **Update schedule** under Automation, **+ New**. The address and user name are filled in, also the first time. A login typed for one update does not replace the saved one unless you tick *Save this login*.

## Live status and update checks

Two things refresh separately: the **update check** (registry digests and package lists, on the interval and nightly time in Settings, and after changes) and the live figures on tiles (CPU, memory, storage, uptime). How often one system is checked can be set on its own form, under **Check every**.

Live status is polled in the background every `live_every` seconds (15 to 3600, default 60), but only while someone has used the dashboard in the last 10 minutes or an alert rule needs fresh state, so an idle Lighthouse does nothing. Overview and Systems reload on the same interval (one meta refresh tag), so a container that stops shows as exited without a manual reload.

## Update now

- **Systems**: an **Update now** button per system, VM, LXC and container, and **Update all pending** on Overview. You can also tick several rows and use **Apply to selected**.
- A **preview** page shows the exact commands first. Nothing runs until you confirm. If the machine changed since the preview, the run is refused and you preview again.
- **Operating system**: the same hand-off as [patching.md](patching.md): a one-shot `systemd-run` timer on the machine, so the update survives Lighthouse stopping.
- **Containers**: Lighthouse reads the compose labels (`working_dir`, project, service) from the **read-only** Docker API, then over SSH runs `docker compose pull <service>` and `docker compose up -d <service>`. No writable Docker socket proxy is needed for this. A container without compose labels, Lighthouse itself, and the socket proxy are shown as **update manually**.
- Commands run as plain arguments (never through a shell) and every value is validated.
- Only one update runs at a time. Databases are updated last.

## Containers

Each container has two switches under Systems > a system > Update settings > Containers:

- **Allow Lighthouse to update this container**: on lets you update it with its own Update now. Off means Lighthouse will not update it, even from Update now. Defaults: **off** for databases and DNS servers (postgres, mariadb, redis, adguard, pihole), **on** for everything else.
- **Also by itself in the maintenance window**: on includes it in the window. Turning it on follows the schedule switch in Settings > Security.

## Maintenance windows

On the update settings of a system (or in Automation, + New, Update schedule) choose recurring weekdays and a start time, or a single date and time. Choose what it updates (OS packages, containers you allowed to update by themselves, or both).

- A run that cannot start within the allowed lateness (10 minutes by default) is **skipped**, not fired at a surprising moment.
- Guardrails, always on: one job at a time, a disk space check, a health check after each container, stop at the first failure, an alert on failure, and a kept copy of the previous image digest for **one-click rollback**.
- Optional guardrails: require a successful Proxmox backup newer than N hours (read from the Proxmox task list with the existing read-only token), and take a Proxmox snapshot of the guest first (needs its own token that may only snapshot, stored encrypted).
- Saving or editing a window follows the schedule switch in Settings > Security. Turning it off never asks.

## Credentials

Every system has a **Credentials** button (Systems, in the ⋯ menu, and Automation > Updates). It opens one popup with two separate credentials:

- The **check credential** is read-only. It looks for updates and usage and never installs anything.
- The **update login** installs updates and runs scripts. It is never used for checks, and it is saved only if you save it.

Each can be saved, changed, tested and forgotten. A saved value is never shown again. A container has none of its own: it uses its host's.

If the address or the host key of a system changes, its saved login is erased and asked for again, so nobody can point a saved password at another machine.

**Set up saved updates for this machine** signs in once with the login you type, installs the helper script and a sudo rule for the saved user (an older `/etc/sudoers.d/lighthouse` is kept as `lighthouse.before`), and saves the login. It needs systemd and apt on the machine. The steps below do the same by hand.

## Least-privilege setup on the machine

The update settings page prints these for the exact user you choose.

1. Create a dedicated user, for example `lighthouse`, that is not root. Give it a sudoers allowlist limited to the docker compose and package commands Lighthouse shows you in the preview. Do not give it a general root shell.
2. Optional: restrict its SSH key with `command="/usr/local/sbin/lighthouse-ssh-gate"`, `no-port-forwarding`, `no-agent-forwarding`, `no-X11-forwarding`, `no-pty`, so that key can only run what the allowlist permits.
3. Optional: install the helper `/usr/local/sbin/lighthouse-arm`. It accepts a job id, a delay, a mode and a reboot policy and nothing else, so OS updates need no root shell at all. Without it, a stored login for OS updates is effectively a root shell, so type the login each time, or install the helper before storing one.

## Authentication rule

**Settings > Security** has one switch per action. When a switch is on, that action asks for your password and a fresh authenticator code. The server enforces it, not only the screen.

| Asks when you are... | Default |
|---|---|
| Signing in (the code; the password is always needed) | on |
| Updating now | off |
| Arming an update | off |
| Creating or changing a schedule | off |
| Running a script | off |
| Saving a login | off |
| Restarting, stopping or shutting down | on |

A schedule that restarts or stops something follows both the schedule and the restart switch. These always ask and have no switch: making any of this less strict, changing the password or authenticator, making backup codes, and downloading a backup.

A scheduled restart, stop, shutdown or reboot carries a record of who set it up, when, and whether a code was given (`armed_by`, `armed_at`, `mfa_verified`). The job engine refuses to run one without that record, so a job created any other way (or by an older version) is skipped with a message until it is created again from Automation.

CSRF protection, rate limiting and the audit log apply to every action, including those that need no password. Single sign-on accounts have no password: they confirm with their identity provider again (a new sign-in that must be less than 5 minutes old, used once), or use a local account.

## Registry logins

Optional. **Settings > Logins & credentials > Registry logins** stores a read-only token for GHCR or Docker Hub, encrypted, so digest checks for private images stop failing with DENIED or UNAUTHORIZED. The token is only sent to its own registry and is never shown again. Storing one follows the *Saving a login* switch. Nothing is stored unless you add it.

## Rollback

After a container update, the job page offers **Roll back to the previous image**: Lighthouse tags the kept image digest back and recreates the service. If the post-update health check fails, a job with *auto rollback* does that by itself.
