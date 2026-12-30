# Scheduled tasks

**Schedules** (**Automation**) runs an action by itself on chosen days at a chosen time of day, in the container's time zone (`TZ`).

| Acts on | Actions | Needs |
|---|---|---|
| Docker container | restart, start, stop | the Docker system's *Allow starting and stopping containers* ticked ([docker-control.md](docker-control.md)) |
| Proxmox VM or LXC | start, shut down, reboot | the Proxmox system's *Allow power actions* ticked ([proxmox-control.md](proxmox-control.md)), and an armed token |

Force stop cannot be scheduled. Lighthouse never restarts or stops itself or its Docker socket proxy.

- **Creating or editing a task, or a maintenance window** asks for your password and an authenticator code when the schedule switch in **Settings > Security** is on. A task that restarts or stops something also follows the restart switch, which is on by default. Update windows: [updates.md](updates.md).
- **Docker tasks store no credential.** The Docker proxy needs none beyond the opt-in.
- **Proxmox tasks hold a typed API token in memory only** by default, for 1 to 30 days (your choice). The token is never written to disk. If it expires, or Lighthouse restarts, the task reports "not armed" and does nothing until you arm it again (password, code and token).
- **Optional: keep the token encrypted.** On the Automation page, *Credentials: memory only* then *Keep logins encrypted* (follows the *Saving a login* switch in Settings > Security) makes Lighthouse store each token you arm afterwards, sealed with AES-256-GCM under `master.key`, so tasks survive restarts and expiry. Whoever holds both the data volume and `master.key` could read them, so use only the `PVEVMUser` role. *Go back to memory only* erases every stored token at once. Off by default.
- Switching the opt-in off on a system stops its tasks the next time they are due.
- A task that is more than 10 minutes late (Lighthouse was off or restarting) is **skipped**, not run at a surprising time.
- "Start" on something already running, or "stop, shut down or reboot" on something already stopped, does nothing and says so.
- Failures are sent to your alert channels. Every run, skip and failure is in the audit log under the name `schedule:<task name>`.
- Pause, resume and Run now need no password: you are signed in and pressing the button. They keep CSRF protection, the rate limit and the audit entry.
