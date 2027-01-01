package updater

import (
	"fmt"
	"strings"
)

// HelperPath is where the optional root helper lives on a machine.
const HelperPath = "/usr/local/sbin/lighthouse-arm"

// GatePath is the forced command that an SSH key restricted with command= runs.
const GatePath = "/usr/local/sbin/lighthouse-ssh-gate"

// Sudoers is the sudoers allowlist for a dedicated update user. It names the exact programs and
// argument shapes Lighthouse runs, and nothing else: no shell, no apt but its list of waiting updates, no editor.
func Sudoers(user string) string {
	dc := "/usr/bin/docker compose -p * --project-directory *"
	return strings.Join([]string{
		"# /etc/sudoers.d/lighthouse   (create it with: sudo visudo -f /etc/sudoers.d/lighthouse)",
		"# A dedicated user that can run only the commands Lighthouse shows you before every update.",
		"Cmnd_Alias LIGHTHOUSE_COMPOSE = \\",
		"    " + dc + " pull *, \\",
		"    " + dc + " build *, \\",
		"    " + dc + " up -d *, \\",
		"    " + dc + " up -d --force-recreate *, \\",
		"    " + dc + " -f * pull *, \\",
		"    " + dc + " -f * build *, \\",
		"    " + dc + " -f * up -d *, \\",
		"    " + dc + " -f * up -d --force-recreate *, \\",
		"    /usr/bin/" + strings.Join(SelfUp, " ") + " docker compose -p * --project-directory * up -d *, \\",
		"    /usr/bin/docker tag sha256\\:* *, \\",
		"    /usr/bin/docker start [0-9a-f]*, \\",
		"    /usr/bin/docker stop [0-9a-f]*, \\",
		"    /usr/bin/docker restart [0-9a-f]*",
		"Cmnd_Alias LIGHTHOUSE_OS = " + HelperPath + " *",
		fmt.Sprintf("%s ALL=(root) NOPASSWD: LIGHTHOUSE_COMPOSE, LIGHTHOUSE_OS", user),
		"",
	}, "\n")
}

// AuthorizedKeyExample is an authorized_keys line that limits the key to the gate script.
func AuthorizedKeyExample(user string) string {
	return fmt.Sprintf("# ~%s/.ssh/authorized_keys: this key can run only what the gate script allows\ncommand=%q,no-port-forwarding,no-X11-forwarding,no-agent-forwarding,no-pty ssh-ed25519 AAAA...yourkey lighthouse",
		user, GatePath)
}

// GateScript is the forced command: it runs the original command only when it is one Lighthouse sends.
func GateScript() string {
	return `#!/bin/sh
# ` + GatePath + ` (root:root, mode 0755). Used by an authorized_keys line with command="...".
# Lighthouse sends plain, single-quoted arguments on one line. Anything else is refused.
nl='
'
case "$SSH_ORIGINAL_COMMAND" in
  *"$nl"*) echo "refused" >&2; exit 1 ;;
  *'` + "`" + `'*|*'$('*|*';'*|*'&'*|*'|'*|*'>'*|*'<'*) echo "refused" >&2; exit 1 ;;
  "sudo -n -- 'docker' 'compose' "*|"sudo -n -- 'systemd-run' '--quiet' '--wait' '--collect' '--unit=lighthouse-self' 'docker' 'compose' "*|"sudo -n -- 'docker' 'tag' "*|"sudo -n -- 'docker' 'start' "*|"sudo -n -- 'docker' 'stop' "*|"sudo -n -- 'docker' 'restart' "*|"sudo -n -- '` + HelperPath + `' "*) ;;
  "'df' '-Pk' "*|"'tail' '-n' "*|"'systemctl' 'is-active' "*|"'systemctl' 'list-timers' "*|"'test' '-x' "*|"'env' 'LC_ALL=C' 'apt' 'list' '--upgradable'") ;;
  "'git' '-C' '/"*)
    d=${SSH_ORIGINAL_COMMAND#"'git' '-C' '"}; d=${d%%"'"*}
    case "${SSH_ORIGINAL_COMMAND#"'git' '-C' '$d' "}" in
      "'pull' '--ff-only'"|"'config' '--get' 'remote.origin.url'"|"'rev-parse' '--abbrev-ref' '@{u}'"|"'rev-parse' '@{u}'") ;;
      *) echo "refused" >&2; exit 1 ;;
    esac ;;
  *) echo "refused" >&2; exit 1 ;;
esac
exec /bin/sh -c "$SSH_ORIGINAL_COMMAND"
`
}

// HelperScript is the root-owned helper that makes OS updates possible without a root shell. It
// contains the whole update script itself and takes only an id, a delay, a mode and a reboot choice.
func HelperScript() string {
	return `#!/bin/sh
# ` + HelperPath + ` (root:root, mode 0755)
# usage: lighthouse-arm ID DELAY_SECONDS MODE REBOOT
#   ID      8 lower-case hex characters
#   MODE    debian | proxmox
#   REBOOT  never | if-needed | always   (always and if-needed are refused for proxmox)
# It arms one one-shot systemd timer that runs the update below as root. It cannot run anything else.
set -eu
umask 022
id=${1:-}; delay=${2:-}; mode=${3:-}; reboot=${4:-}
case "$id" in
  [0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]) ;;
  *) echo "bad id" >&2; exit 2 ;;
esac
case "$delay" in ''|*[!0-9]*) echo "bad delay" >&2; exit 2 ;; esac
case "$mode" in debian|proxmox) ;; *) echo "bad mode" >&2; exit 2 ;; esac
case "$reboot" in never|if-needed|always) ;; *) echo "bad reboot" >&2; exit 2 ;; esac
if [ "$mode" = proxmox ] && [ "$reboot" != never ]; then echo "reboot a Proxmox host yourself" >&2; exit 2; fi
mkdir -p /run/updmon
s=/run/updmon/$id.sh
{
  echo '#!/bin/sh'
  echo "exec >>/var/log/updmon-$id.log 2>&1"
  echo 'echo "== start $(date -Is)"'
  echo 'set -e'
  echo 'export DEBIAN_FRONTEND=noninteractive'
  echo 'apt-get update'
  if [ "$mode" = proxmox ]; then
    echo 'apt-get -y -o Dpkg::Options::=--force-confold dist-upgrade'
  else
    echo 'apt-get -y -o Dpkg::Options::=--force-confold upgrade'
  fi
  case "$reboot" in
    always) echo 'echo "== rebooting"'; echo 'systemctl reboot' ;;
    if-needed) echo 'if [ -f /run/reboot-required ]; then echo "== rebooting"; systemctl reboot; fi' ;;
  esac
  echo 'echo "== done $(date -Is)"'
} > "$s"
chmod 700 "$s"
systemd-run --quiet --unit="updmon-$id" --on-active="${delay}s" --collect /bin/sh "$s"
`
}
