# Proxmox VM and LXC power actions

Off by default. Lighthouse's stored Proxmox token stays read-only (`PVEAuditor`). Power actions use a **second token that you type for each action**. It is sent once and never stored or logged.

1. In Proxmox, create a token (for example `admin@pve!power`) with privilege separation on.
2. Give it the **PVEVMUser** role on `/vms` (or on a single guest path such as `/vms/100`). That role includes `VM.PowerMgmt` and nothing that edits or deletes a guest.
3. In Lighthouse, open the Proxmox system under **Systems**, tick **Allow power actions from the VMs and LXCs page** and save.
4. Open **VMs and LXCs** in the account menu. Each action asks for your Lighthouse password, a fresh authenticator code, and the token ID and secret from step 1.

Actions: **start**, **shut down** and **reboot** (the guest is asked to do it cleanly), and **force stop** (cuts power). Nothing else is ever sent to Proxmox. Every action, and every refused attempt, is in the audit log. Single sign-on accounts cannot confirm actions; use a local account.
