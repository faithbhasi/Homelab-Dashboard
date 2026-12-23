#!/bin/bash
# Runs the browser checks, each against its own server, a few at a time.
#   e2e/browser/run.sh <folder for pictures> [script ...]      WIDTHS="1440 390" JOBS=4
cd "$(dirname "$0")/../.." || exit 1
out=$(realpath -m "${1:-/tmp/lighthouse-shots}"); shift
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
go test -c -o "$tmp/web.test" ./internal/web || exit 1
export NODE_PATH=${NODE_PATH:-$(npm root -g)} out tmp
one() {
  s=$1 w=$2 n=$s-$w
  case $s in
    security|found) t=Security ;;
    popups|systems|systemstable|layout) t=Systems ;;
    updatedialog|newflow) t=UpdateDialog ;;
    updateopeners) t=UpdateOpeners ;;
    logos2|rearrange|overview2) t=Apps ;;
    *) t= ;;
  esac
  (cd internal/web && exec env UPDMON_BROWSER_INFO="$tmp/$n" UPDMON_BROWSER_SECS=170 "$tmp/web.test" -test.run "^TestServe${t}ForBrowser\$") >"$tmp/$n.srv" 2>&1 &
  srv=$!
  for _ in $(seq 100); do [ -s "$tmp/$n" ] && break; sleep .1; done
  timeout 160 node "e2e/browser/$s.js" "$tmp/$n" "$out/$s" "$w" >"$tmp/$n.log" 2>&1; code=$?
  kill $srv 2>/dev/null
  echo "$n: $([ $code = 0 ] && echo ok || echo "FAILED ($code)")"
  [ $code = 0 ] || { grep -v '^ok' "$tmp/$n.log" | head -20; exit 1; }
}
export -f one
[ $# -gt 0 ] || set -- $(basename -s .js -a e2e/browser/*.js)
for s; do for w in ${WIDTHS:-1440 390}; do echo "$s $w"; done; done | xargs -P "${JOBS:-4}" -L1 bash -c 'one "$0" "$1"'
