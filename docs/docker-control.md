# Docker start, restart and stop

Off by default. Lighthouse normally reads Docker through a read-only socket proxy and cannot change anything. This optional feature adds **Start** and **Stop** buttons on the **Containers** category of **Systems**. Turning a container on or off needs write access, so it is a real trade-off. Read this page before you enable it.

## What you must change

The proxy has to allow write calls. With `tecnativa/docker-socket-proxy`:

```yaml
    environment:
      CONTAINERS: 1
      IMAGES: 1
      INFO: 1
      POST: 1            # allow anything other than GET
```

Then open the Docker system under **Systems**, tick **Allow start and stop from the Containers page**, and save.

**Be clear about the cost.** In that proxy, `POST=1` together with `CONTAINERS=1` allows every write under `/containers`, not just start and stop. That includes creating a container, which on a Docker host is as good as root on the host. `ALLOW_START` and `ALLOW_STOP` do not narrow this: they only matter when `CONTAINERS` is off (they still need `POST=1`), and Lighthouse needs `CONTAINERS=1` to list containers. So Lighthouse itself only ever sends start and stop, but anything else that can reach the proxy could do far more.

Keep the risk small:

- Run the writable proxy on a private Docker network that only Lighthouse joins, with no published port.
- Do not share it with other services. If another service needs read-only access, give it a second, read-only proxy.
- If you only want monitoring, change nothing. The Containers page stays empty and the proxy stays read-only.

## What Lighthouse does

- Only start, restart and stop. Nothing else is ever sent, and only to a container id that Lighthouse has just listed.
- Start, restart and stop need only that you are **signed in**. They are still protected by the CSRF token and a rate limit, and every attempt is in the audit log. Because Lighthouse acts only when you press the button, no extra password is asked. If you want one, switch on **Settings > Update now > Also require my password and a code** (off by default). Scheduling an action later always needs your password and a fresh code.
- Wrong attempts count against the same lockout as sign-in. Every attempt, allowed or refused, is in the **Audit** log.
- Lighthouse refuses to stop its own container.
- Single sign-on accounts work too. Where a password and code are required (arming and scheduling) they confirm with their identity provider again, or use a local account.
- Updating a container (pull and recreate) does not need this writable proxy. See [updates.md](updates.md).

## If it does not work

"The Docker socket proxy refused it" means the proxy still has `POST=0`.
