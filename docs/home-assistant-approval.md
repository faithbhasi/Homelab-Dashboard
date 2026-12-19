# Phone approval through Home Assistant

Lighthouse holds **no Home Assistant token**. It knows one secret webhook URL and one shared secret for the reply.

1. Pick a long random webhook id and a shared secret of 25+ characters.
2. In `secrets.yaml`: `updmon_push_secret: "<the shared secret>"`.
3. In `configuration.yaml`:

```yaml
rest_command:
  updmon_callback:
    url: "https://lighthouse.example.org/hook/ha-push"   # the dashboard
    method: POST
    headers:
      X-Updmon-Secret: !secret updmon_push_secret
    content_type: "application/json"
    payload: '{"challenge":"{{ challenge }}","number":"{{ number }}"}'
    # verify_ssl: false  # only if the dashboard uses its self-signed certificate on a trusted LAN
```

4. Two automations (replace `<webhook-id>` and `YOUR_PHONE`):

```yaml
- alias: updmon sign-in prompt
  triggers:
    - trigger: webhook
      webhook_id: "<webhook-id>"
      local_only: true
  actions:
    - action: notify.mobile_app_YOUR_PHONE
      data:
        title: "{{ trigger.json.title }}"
        message: "{{ trigger.json.message }}"
        data:
          ttl: 0
          priority: high
          actions:
            - action: "UPDMON_{{ trigger.json.challenge }}_{{ trigger.json.numbers[0] }}"
              title: "{{ trigger.json.numbers[0] }}"
            - action: "UPDMON_{{ trigger.json.challenge }}_{{ trigger.json.numbers[1] }}"
              title: "{{ trigger.json.numbers[1] }}"
            - action: "UPDMON_{{ trigger.json.challenge }}_{{ trigger.json.numbers[2] }}"
              title: "{{ trigger.json.numbers[2] }}"

- alias: updmon sign-in answer
  triggers:
    - trigger: event
      event_type: mobile_app_notification_action
  conditions:
    - "{{ trigger.event.data.action.startswith('UPDMON_') }}"
  actions:
    - action: rest_command.updmon_callback
      data:
        challenge: "{{ trigger.event.data.action.split('_')[1] }}"
        number: "{{ trigger.event.data.action.split('_')[2] }}"
```

5. Start updmon with `UPDMON_HA_PUSH_URL=http://<ha>:8123/api/webhook/<webhook-id>` and `UPDMON_HA_PUSH_SECRET=<the shared secret>`.
6. Under **Settings**, press *Send a test prompt* and tap the number shown. Only after a test has worked can you choose phone approval as your second check. The authenticator app always remains available.

The phone shows three numbers and the sign-in page shows one. Tapping the matching number approves. Tapping another number denies and burns the prompt. A prompt expires after 60 seconds. The right number is never sent to Home Assistant.
Android shows up to three action buttons, which is why there are three numbers.
