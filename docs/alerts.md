# Alerts

Under **Settings > Alerts** you add a channel (where messages go) and tick what to send.

## What can be sent

| Group | Boxes |
| --- | --- |
| Sign-in | signs in, signs out, wrong login or code, security change (password, switches, alerts, backups) |
| Looking for updates | check ran (with the result of each system), check fails, updates available |
| An app or system | stops, starts, fails, not answering |
| An automatic update | starts, succeeds, fails or is skipped |
| Your update or job | is scheduled, starts, succeeds, fails or is skipped |

On from the start: updates available, check fails, and both kinds of failed update. Everything else is off until you tick it.

- Each message names the app or system and the time. Messages that come within a few seconds are sent as one.
- **Stops, starts and failures** are read from Docker and Proxmox, about once a minute, also when nobody has Lighthouse open. With **Refresh usage** off they are only noticed at the next check. Something that stops and starts again between two readings is not noticed.
- **Fails** means a container that ended with an error code, keeps restarting or is unhealthy. Codes 137 and 143 count as a normal stop. After a failure, "Started" is sent once it was seen running twice in a row.
- What an update stops and starts is not reported, only the update itself.
- **A check fails** is sent once, when a system starts failing.
- **Signs out** is sent for the button, not when a session ends by itself.
- A message that cannot be sent is not tried again and is in the audit log as "Could not send an alert". Only available updates and failed checks are tried again at the next check.

## Your phone through Home Assistant

One automation passes on every kind of alert. What is sent is decided by the boxes in Lighthouse, so you never have to change it in Home Assistant.

1. Install the Home Assistant app on the phone, sign in and allow notifications.
2. Make a long random id, for example with `openssl rand -hex 24`. Treat it like a password: whoever has it can send you notifications.
3. Find the name of your phone: in Home Assistant open **Developer tools > Actions** and type `notify.mobile_app`.
4. Open **Settings > Automations & scenes > Create automation > Create new automation**, then the three dots and **Edit in YAML**. Replace everything with this, put in your id and phone, and save:

```yaml
alias: Lighthouse alerts
description: Sends every Lighthouse alert to the phone
triggers:
  - trigger: webhook
    webhook_id: "YOUR_SECRET_ID"
    allowed_methods:
      - POST
    local_only: true
actions:
  - action: notify.mobile_app_YOUR_PHONE
    data:
      title: "{{ trigger.json.title }}"
      message: "{{ trigger.json.message }}"
mode: queued
max: 20
```

5. In Lighthouse open **Settings > Alerts > Add a channel**. Name it `Phone` and use this address, with your own Home Assistant address and id (`generic+https://` if yours starts with `https://`, and no port if yours has none):

```text
generic+http://homeassistant.example:8123/api/webhook/YOUR_SECRET_ID?template=json
```

6. Press **Save and send a test**. When it arrives, tick what you want under **What to send** and press **Save**.

### Nothing arrives

Home Assistant answers "OK" even when no automation uses that id, so Lighthouse can say "sent" while nothing happens. Open the automation and look at **Traces**:

| Traces | Reason |
| --- | --- |
| No trace | The id differs, the automation is off or not saved, or `local_only` refused the message because it seemed to come from outside. Use the local address of Home Assistant, or set `local_only: false` and keep the id secret. |
| A trace with an error | Usually the name of the phone is wrong. |

"Connection refused" in Lighthouse means that nothing answers at that address and port.
