# Saved scripts

**Scripts** (**Automation**) keeps shell scripts and runs them over SSH, on demand or on a timer. This is the most powerful thing Lighthouse can do, so it is off until you use it and asks every time.

- A script runs **as root**: as the SSH user you type if that is `root`, otherwise through `sudo` (the user needs passwordless sudo, or you type its password as the SSH password).
- It runs only on Linux and Proxmox systems that are already **switched on for patching and have had one patch job armed**, because that is when Lighthouse saves the system's SSH address and pins its host key. A changed host key stops the run.
- **Saving or editing** a script, and scheduling one, and **Run now**, follow the *Running a script* switch in **Settings > Security** (scheduling one also follows the schedule switch). The SSH login is **typed for each run**, held in memory, used to sign in and wiped. Lighthouse never uses the read-only monitoring key for scripts.
- A run goes on in the background and stops after 10 minutes. The last 64 KB of output of the last 20 runs of each script are kept (output may contain secrets that the script prints).
- **Timers:** on **Schedules**, choose a script, the days and a time, and type the SSH login once to arm it. It is held in memory for 1 to 30 days, like the Proxmox token, and a restart pauses the task until you arm it again. The *Keep tokens and logins encrypted instead* switch on that page (off by default) keeps an encrypted copy so scheduled scripts survive restarts. Scheduled tasks run one after another, so a long script delays the next task; one that is over 10 minutes late is skipped.
- Removing a script removes its timers and wipes their logins. Every save, run and removal is in the audit log (the SSH password never is).

Use a dedicated SSH user and key for this if you can, and keep scripts short and idempotent.
