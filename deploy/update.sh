#!/usr/bin/env bash
# Keeps a server's gateway on the newest commit of its branch: fetches it, runs the Go tests, builds, and when they pass
# installs the binary and restarts the service. A commit whose tests fail is left alone (the gateway keeps running the
# last good one) until a newer one comes. Run every few minutes by inferyard-update.timer.
set -euo pipefail

src=$(cd "$(dirname "$0")/.." && pwd)
data=${INFERYARD_DATA_DIR:-/var/lib/inferyard}
etc=${INFERYARD_ETC:-/etc/inferyard}
branch=${INFERYARD_BRANCH:-main}
export PATH=/usr/local/go/bin:$PATH
export GOCACHE=${GOCACHE:-$data/go-build}
export GOPATH=${GOPATH:-$data/go}
mkdir -p "$data" "$GOCACHE" "$GOPATH" "$etc"
cd "$src"

git fetch -q origin "$branch"
next=$(git rev-parse "origin/$branch")
running=$(cat "$data/deployed" 2>/dev/null || true)
[ "$next" = "$running" ] && exit 0
[ "$next" = "$(cat "$data/failed" 2>/dev/null || true)" ] && exit 0

echo "Updating to $next (running ${running:-nothing})."
git checkout -q -f --detach "$next"
# This script may have just changed under itself: the commit's own copy runs instead, once, from the top.
if [ -z "${INFERYARD_UPDATE_AGAIN:-}" ]; then INFERYARD_UPDATE_AGAIN=1 exec "$src/deploy/update.sh" "$@"; fi

if ! go test ./... >"$data/test.log" 2>&1; then
  echo "$next" >"$data/failed"
  echo "Tests failed on $next: still running ${running:-nothing}."
  tail -n 60 "$data/test.log"
  exit 1
fi
install -d -m 755 /opt/inferyard
if ! go build -trimpath -ldflags "-s -w -X main.version=${next:0:7}" -o /opt/inferyard/inferyard.new . >>"$data/test.log" 2>&1; then
  rm -f /opt/inferyard/inferyard.new
  echo "$next" >"$data/failed"
  echo "Build failed on $next: still running ${running:-nothing}."
  tail -n 60 "$data/test.log"
  exit 1
fi
chmod 755 /opt/inferyard/inferyard.new
mv -f /opt/inferyard/inferyard.new /opt/inferyard/inferyard

install -d -m 755 /etc/systemd/system
install -m 644 "$src/deploy/inferyard-gateway.service" /etc/systemd/system/inferyard-gateway.service
install -m 644 "$src/deploy/inferyard-gateway.socket" /etc/systemd/system/inferyard-gateway.socket
systemctl daemon-reload
systemctl enable --now inferyard-gateway.socket >/dev/null
systemctl enable inferyard-gateway.service >/dev/null
systemctl restart inferyard-gateway.service

echo "$next" >"$data/deployed"
rm -f "$data/failed"
echo "Running $next."
