# Docker start, restart and stop

Off by default. This optional feature adds a button to every container row under **Systems**: **Stop** while it runs, **Start** while it is stopped. **Restart** is in the ⋯ menu. To switch it on, open the Docker system under **Systems**, tick **Allow start and stop from the Containers page**, and save.

There are two ways to do it. Lighthouse tries the proxy first and uses SSH when the proxy refuses.

## Over SSH (recommended)

The socket proxy stays read-only (`POST=0`). Lighthouse signs in to the Docker machine at its own address and runs `docker start`, `docker stop` or `docker restart` for that one container.

1. Open the Docker system's **Credentials**, enter the machine's IP address under **Update login** and confirm its host key.
2. Save a login there, or type it each time you press the button. A scheduled start or stop needs a saved one.

If your SSH user has a sudo allowlist or a restricted key from an older version, copy the sudoers file and `lighthouse-ssh-gate` again from the update settings: `docker start`, `stop` and `restart` are new in both.

## Through a proxy that allows writes

The proxy has to allow write calls. With `tecnativa/docker-socket-proxy`:

```yaml
    environment:
      CONTAINERS: 1
      IMAGES: 1
      INFO: 1
      POST: 1            # allow anything other than GET
```

**Be clear about the cost.** In that proxy, `POST=1` together with `CONTAINERS=1` allows every write under `/containers`, not just start and stop. That includes creating a container, which on a Docker host is as good as root on the host. `ALLOW_START` and `ALLOW_STOP` do not narrow this: they only matter when `CONTAINERS` is off (they still need `POST=1`), and Lighthouse needs `CONTAINERS=1` to list containers. So Lighthouse itself only ever sends start and stop, but anything else that can reach the proxy could do far more.

Keep the risk small:

- Run the writable proxy on a private Docker network that only Lighthouse joins, with no published port.
- Do not share it with other services. If another service needs read-only access, give it a second, read-only proxy.
- If you only want monitoring, change nothing. The rows have no start or stop button and the proxy stays read-only.

## What Lighthouse does

- Only start, restart and stop. Nothing else is ever sent, and only to a container id that Lighthouse has just listed. Opening the question also asks the proxy to start a container that cannot exist, to see whether it allows writes.
- **Start** needs only that you are signed in. **Restart** and **stop** ask for your password and a fresh authenticator code, unless you switched that off in **Settings > Security**. All of them keep the CSRF token and rate limit, and every attempt is in the audit log. Scheduling an action later also needs the password and a code.
- Wrong attempts count against the same lockout as sign-in. Every attempt, allowed or refused, is in the **Audit** log.
- Lighthouse refuses to stop its own container.
- Single sign-on accounts work too. Where a password and code are required (arming and scheduling) they confirm with their identity provider again, or use a local account.
- Updating a container (pull and recreate) does not need this writable proxy. See [updates.md](updates.md).

## If it does not work

"The Docker socket proxy is read-only" means the proxy has `POST=0` and the machine is not confirmed for SSH yet. Follow the SSH steps above. Or set `POST: 1` in its compose file and run `docker compose up -d` in that folder: a restart alone does not pick up a new setting.
