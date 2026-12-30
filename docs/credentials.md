# Creating the read-only credentials

The **Systems** page shows these steps beside each form. They are repeated here.

## Proxmox VE
1. Datacenter, Permissions, Users: add `updmon` in the `pve` realm.
2. Datacenter, Permissions, API Tokens: add token `monitor` for it. Keep Privilege Separation on.
3. Datacenter, Permissions: add a User Permission, path `/`, user `updmon@pve`, role `PVEAuditor`. Then add an API Token Permission, path `/`, token `updmon@pve!monitor`, role `PVEAuditor`. Both are needed: with privilege separation a token never gets more rights than its user.
   Reading the pending-update list needs `Sys.Audit`, included in `PVEAuditor` from Proxmox VE 9.2.31. On older versions the endpoint needs `Sys.Modify`; avoid granting that and update from the Proxmox screen instead.
4. In Lighthouse use **Fetch certificate** to pin the host's self-signed certificate. Compare the fingerprint with Datacenter, Node, System, Certificates.

Proxmox refreshes its update list on its own schedule. Lighthouse only reads it.

## TrueNAS
1. Credentials, Users: add `updmon`, no shell, no home.
2. Credentials, Users, Privileges: create a privilege holding only the role **System Update Read** and assign it to the user.
3. Open the user's API Keys, create a key, copy it once.
4. Always use HTTPS: TrueNAS revokes an API key that was ever sent over plain HTTP.

## Home Assistant
1. Settings, People, Users: add `updmon` without Administrator.
2. Sign in as that user and create a long-lived access token (profile, Security).

Home Assistant has no read-only role. A non-administrator token can still call services such as `lock.unlock`. Use this token only here. To let Lighthouse also install updates, use the same token or add a second one: see [updates.md](updates.md#home-assistant). Prefer a webhook, not a token, for alerts and sign-in approval.

## Debian or Ubuntu VM or LXC
1. `adduser --disabled-password updmon`
2. On your computer: `ssh-keygen -t ed25519 -f updmon_key -N ''`. Put `updmon_key.pub` in `/home/updmon/.ssh/authorized_keys`, ideally preceded by `from="<dashboard address>"`.
3. Paste the private key into Lighthouse (25 characters or more, which any real key is).
4. Optional list refresh: a sudoers rule allowing exactly `/usr/bin/apt-get update`, then tick *Refresh package lists first*.

## Docker
Run a read-only socket proxy beside Docker, for example `tecnativa/docker-socket-proxy` with `CONTAINERS=1 IMAGES=1 INFO=1 POST=0`, and publish its port only to the dashboard.

The proxy shows containers only. For the system updates of the machine itself, whether it needs a restart, and installing updates, Lighthouse signs in to the machine: when you add the Docker host, type that login next to the list of containers. For a host you added before, use **Credentials > Update login**.
