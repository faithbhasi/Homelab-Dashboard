# Updating Lighthouse without losing your settings

Everything you configure (systems, stored credentials, alert channels, appearance, history) lives in one folder, `/data`.
The container itself holds nothing, so it can be replaced at any time as long as that folder is kept.

## Update

The container, image and volume are all called `lighthouse` now (they were `updmon`, `homelab-dashboard` and `updmon-data`).
Moving an existing install across keeps your settings if you copy the old volume once:

```sh
docker stop updmon && docker rm updmon
docker volume create lighthouse-data
docker run --rm -v updmon-data:/from -v lighthouse-data:/to alpine sh -c 'cp -a /from/. /to/'
```

Then start `lighthouse` as below. A fresh install needs none of this.

With a named volume, as in the quick start:

```sh
docker pull ghcr.io/faithbhasi/lighthouse:latest        # or: git pull && docker build -t lighthouse:local .
docker stop lighthouse && docker rm lighthouse
docker run -d --name lighthouse --restart unless-stopped \
  --memory 100m --memory-swap 100m \
  -p 8443:8080 -v lighthouse-data:/data -e TZ=Europe/London \
  ghcr.io/faithbhasi/lighthouse:latest                   # or lighthouse:local
```

With compose: `docker compose pull && docker compose up -d`.

If you also use the Docker socket proxy, reconnect the networks after recreating Lighthouse:
`docker network connect lighthouse-net lighthouse`. The bundled `compose.yml` already joins `lighthouse-net`, so with `docker compose up -d --build` this is automatic and survives rebuilds.

## Using a folder instead of a named volume

A bind mount (`-v /srv/lighthouse:/data`) works if the folder belongs to the container user first:

```sh
mkdir -p /srv/lighthouse && chown -R 65532:65532 /srv/lighthouse
```

If the folder is not writable, Lighthouse stops at start-up and says so in `docker logs lighthouse`.

## What deletes your settings

- Starting the container **without** `-v lighthouse-data:/data` (the data then lives in the container and goes with it). Lighthouse warns in its log when it sees this.
- `docker compose down -v`, `docker volume rm lighthouse-data` or `docker system prune --volumes`.
- Deleting the folder you bind-mounted.

## Backups

- Lighthouse saves a snapshot every day to `/data/backups/updmon-YYYY-MM-DD.db` and keeps the newest 7. It also takes one at start-up.
- **Settings → Backup** downloads a fresh snapshot after you enter your password.
- A snapshot is a normal SQLite database. Stored credentials inside it are encrypted with `master.key`, which is **not** in the snapshot.
  Keep `master.key` somewhere safe and separate (for example in a password manager).

The snapshots sit on the same volume, so they protect against mistakes, not against losing the disk. Copy a downloaded one elsewhere.

## Restore

**Settings → Backup → Restore a backup** takes the downloaded file, your password and a code. Lighthouse checks the file, keeps a copy of what is there now as `/data/backups/before-restore-<time>.db`, starts again and asks everyone to sign in. You sign in with the password, authenticator and backup codes you use now, not those of the backup. Those copies are never cleaned up, so delete them when you no longer need them. Logins that were only held in memory are lost.

Backups are signed with `master.key`. If a file was changed after it was made, or comes from a Lighthouse that did not sign them yet, you get a warning and have to tick a box to restore it. The copies named `before-restore` are not signed either.

If Lighthouse does not start, or you cannot sign in, do it by hand (this does not check the signature, and brings the old password back too):

```sh
docker stop lighthouse
docker run --rm -v lighthouse-data:/data -v "$PWD":/in alpine sh -c 'cp /in/updmon-2026-12-19.db /data/updmon.db && chown 65532:65532 /data/updmon.db && rm -f /data/updmon.db-wal /data/updmon.db-shm'
docker start lighthouse
```

The `master.key` in `/data` must be the one the snapshot was made with, otherwise stored credentials cannot be read and you will need to enter them again.

## Memory

The container is capped at 100 MB (`--memory 100m`, `mem_limit: 100m` in `compose.yml`) and the Go runtime is told to stay under 80 MB (`UPDMON_MEMLIMIT_MB`).
To apply the cap to a running container without recreating it: `docker update --memory 100m --memory-swap 100m lighthouse`.
