# Proxmox VM and LXC power actions

Off by default. Lighthouse's stored Proxmox token stays read-only (`PVEAuditor`). Power actions use a **second token that you type for each action**. It is sent once and never stored or logged.

1. In Proxmox, create a token (for example `admin@pve!power`) with privilege separation on.
2. Give it the **PVEVMUser** role on `/vms` (or on a single guest path such as `/vms/100`). That role includes `VM.PowerMgmt` and nothing that edits or deletes a guest.
3. In Lighthouse, open the Proxmox system under **Systems**, tick **Allow power actions from the VMs and LXCs page** and save.
4. Open **Systems** and choose the **VMs** or **LXCs** category. Each action needs you to be signed in, and the token ID and secret from step 1, typed for that action. Restarting, stopping and shutting down also ask for your password and a code, unless you switched that off in **Settings > Security**.

Actions: **start**, **shut down** and **reboot** (the guest is asked to do it cleanly), and **force stop** (cuts power). Nothing else is ever sent to Proxmox. Every action, and every refused attempt, is in the audit log. Single sign-on accounts can do power actions. Arming and scheduling ask them to confirm with their identity provider again. Maintenance windows and snapshots: [updates.md](updates.md).
