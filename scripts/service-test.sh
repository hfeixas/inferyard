#!/bin/sh
# Installs the gateway and the agent as real background services on this machine, kills them, sees that they come back, and
# removes them again. It refuses to run where Inferyard is already installed.
set -eu
cd "$(dirname "$0")/.."
port=4143 at=http://127.0.0.1:4143
work=$(mktemp -d)
go build -o "$work/inferyard" .
it="$work/inferyard"
for kind in gateway agent; do
  for f in "$HOME/Library/LaunchAgents/dev.inferyard.$kind.plist" "$HOME/.config/systemd/user/inferyard-$kind.service" "/etc/systemd/system/inferyard-$kind.service"; do
    if [ -e "$f" ]; then echo "Inferyard is already installed here: $f"; exit 1; fi
  done
done
[ -e "$HOME/.inferyard" ] && had=1 || had=
clean() { "$it" uninstall agent >/dev/null 2>&1 || true; "$it" uninstall gateway >/dev/null 2>&1 || true; rm -rf "$work"; if [ -z "$had" ]; then rm -f "$HOME/.inferyard/gateway.log" "$HOME/.inferyard/agent.log"; rmdir "$HOME/.inferyard" 2>/dev/null || true; fi; }
trap clean EXIT
until_true() { # what, then a command
  what=$1; shift; n=0
  until "$@" >/dev/null 2>&1; do n=$((n + 1)); if [ $n -gt 80 ]; then echo "FAILED: $what"; exit 1; fi; sleep 0.5; done
  echo "ok: $what"
}
up() { curl -fsS -m 2 "$at/health"; }
down() { ! up; }
joined() { curl -fsS -m 2 -H "Authorization: Bearer $admin" "$at/api/fleet" | grep -q '"name":"service-test".*"online":true'; }
running() { pgrep -f "$it $1" | head -1; }
another() { now=$(running "$1"); [ -n "$now" ] && [ "$now" != "$2" ]; }

"$it" install gateway --listen "127.0.0.1:$port" --data "$work/gateway" > "$work/said"
admin=$(grep -o 'iy_admin_[A-Za-z0-9_-]*' "$work/said"); (umask 077; grep -o 'iy_join_[A-Za-z0-9_.-]*' "$work/said" > "$work/join")
until_true "the gateway answers" up
agent() { "$it" install agent --gateway "$at" --token-file "$work/join" --data "$work/agent" --name service-test >/dev/null; }
agent
until_true "the agent has joined" joined
for kind in gateway agent; do
  was=$(running $kind); kill -9 "$was"
  until_true "the $kind came back after being killed" another $kind "$was"
done
until_true "the gateway answers again" up
until_true "the agent has joined again" joined
if [ "$(uname)" = Linux ]; then # systemd holds the port while the gateway is replaced
  askers=
  for asker in 1 2 3 4; do
    (until [ -e "$work/enough" ]; do curl -fsS -m 10 "$at/health" >/dev/null 2>>"$work/refused" && echo >> "$work/answered" || echo refused >> "$work/refused"; done) &
    askers="$askers $!"
  done
  for i in 1 2 3 4 5 6; do systemctl --user restart inferyard-gateway; sleep 0.5; done
  touch "$work/enough"
  wait $askers
  if [ -s "$work/refused" ]; then echo "FAILED: refused while it restarted: $(sort "$work/refused" | uniq -c | head -3)"; exit 1; fi
  echo "ok: none of $(wc -l < "$work/answered" | tr -d " ") was refused while it restarted six times"
  until_true "the agent is back after that" joined
fi
agent
until_true "installing over itself works" joined
"$it" uninstall agent >/dev/null; "$it" uninstall gateway >/dev/null
until_true "both are gone after uninstalling" down
if [ -n "$(running gateway)$(running agent)" ]; then echo "FAILED: something is still running"; exit 1; fi
echo "all good"
