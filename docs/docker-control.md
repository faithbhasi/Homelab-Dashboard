# Docker start and stop

Off by default. Lighthouse normally reads Docker through a read-only socket proxy and cannot change anything. This optional feature adds **Start** and **Stop** buttons on the **Containers** page (account menu). Turning a container on or off needs write access, so it is a real trade-off. Read this page before you enable it.

## What you must change

The proxy has to allow writes. With `tecnativa/docker-socket-proxy`, add these to its environment, next to the existing `CONTAINERS=1`, `IMAGES=1`, `INFO=1`:

```yaml
    environment:
      CONTAINERS: 1
      IMAGES: 1
      INFO: 1
      POST: 1            # allow write calls at all
      ALLOW_START: 1     # only if you want Start
      ALLOW_STOP: 1      # only if you want Stop
```

Then open the Docker system under **Systems**, tick **Allow start and stop from the Containers page**, and save.

`POST=1` is not limited to start and stop on every proxy version. Newer versions of the proxy gate start, stop and restart separately (`ALLOW_START`, `ALLOW_STOP`, `ALLOW_RESTARTS`); on an older one `POST=1` also lets a caller create and delete containers. Check the version you run, and keep the proxy on a private Docker network with no published port, reachable only by Lighthouse. If you only want read-only monitoring, change nothing: the Containers page stays empty.

## What Lighthouse does

- Only start and stop. Nothing else is ever sent, and only to a container id that Lighthouse has just listed.
- Every action asks for your **Lighthouse password and a fresh authenticator code** (or a backup code), typed for that one action. The code works once, so two actions in a row need two codes. Nothing is remembered.
- Wrong attempts count against the same lockout as sign-in. Every attempt, allowed or refused, is in the **Audit** log.
- Lighthouse refuses to stop its own container.
- Single sign-on accounts have no password to confirm with, so they cannot use it. Sign in with a local account.

## If it does not work

"The Docker socket proxy refused it" means the proxy still has `POST=0` or lacks `ALLOW_START` or `ALLOW_STOP`.
