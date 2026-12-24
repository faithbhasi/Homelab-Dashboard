# Patching

Off by default. To use it: **Patching**, switch a system on, then **Arm an update**.

## What happens

1. You type an admin credential (password, or a private key with its passphrase) for this one job. Passwords and passphrases need 25 or more characters.
   For a non-root user, the machine needs `sudo` (passwordless for a key).
2. Lighthouse connects with the host key you pinned, checks the machine (systemd present, Docker live-restore, Proxmox guests that will not restart on boot) and **shows you the exact script**. Nothing is armed yet.
3. When you press *Arm it*, Lighthouse writes the script to `/run/updmon/` on the machine and arms a one-shot `systemd-run` timer, confirms the timer exists, and disconnects. The credential is wiped from memory straight away.
4. At the chosen time the machine runs the script itself, as root, with no credentials and no dashboard. Its log is `/var/log/updmon-<id>.log` on the machine.

Because the timer lives on the machine, it survives the dashboard being stopped, recreated or rebooted.
Timers live in `/run`, so a reboot of the machine before the start time cancels them. That is deliberate: nothing stale can fire later.

## Job types

- **Debian or Ubuntu VM or LXC**: `apt-get update`, `apt-get upgrade` (keeping your config files), an optional `docker compose pull` and `up -d` in a folder you name, then an optional reboot (never, only if the machine asks, or always).
  To update the dashboard itself, point the compose folder at the dashboard's stack on the Docker VM. The VM recreates it.
- **Proxmox VE host**: `apt-get update`, `apt-get dist-upgrade` (Proxmox needs `dist-upgrade`), and a second timer that reboots the host at least 10 minutes later.
  Guests only come back if they have *Start at boot*; the preview warns about any that do not.

TrueNAS is updated from its own screen. Home Assistant is updated through its API: see [updates.md](updates.md).

## Cancel

Under **Recent jobs**, *Cancel this job* needs the admin credential again and removes the timers.

## Unlock window

How far ahead a job can be armed is set on **Settings** (default 24 hours, at most 72).
