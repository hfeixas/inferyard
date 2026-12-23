#!/bin/sh
# Inferyard one-line installer for macOS and Linux.
#
#   curl -fsSL https://inferyard.dev/install.sh | sh
#   curl -fsSL https://inferyard.dev/install.sh | sudo sh    # /usr/local/bin
#
# The installer picks the release for this operating system and architecture,
# verifies its SHA-256 checksum against the release's checksums.txt, and puts
# the binary on PATH. It installs to ~/.local/bin as your user, or to
# /usr/local/bin when run as root.
#
# Optional overrides (also work when piping through sh):
#   INFERYARD_VERSION=0.1.0       install a specific version instead of latest
#   INFERYARD_BIN=/some/dir       install into this directory
#   INFERYARD_REPO=owner/name     download from another GitHub repo
#   INFERYARD_RELEASE_BASE=URL    download from a mirror (used by tests)
set -eu

fail() {
  printf 'inferyard: %s\n' "$1" >&2
  exit 1
}

os=$(uname -s 2>/dev/null || true)
case "$os" in
  Darwin|Linux) ;;
  *) fail "unsupported operating system '$os' (Linux and macOS are supported)" ;;
esac

machine=$(uname -m 2>/dev/null || true)
case "$os:$machine" in
  Darwin:arm64|Darwin:aarch64) arch=arm64 ;;
  Darwin:x86_64|Darwin:amd64)  arch=x86_64 ;;
  Linux:x86_64|Linux:amd64)    arch=x86_64 ;;
  Linux:aarch64|Linux:arm64)   arch=aarch64 ;;
  *) fail "unsupported architecture '$machine' on $os (x86_64 and arm64 are supported)" ;;
esac

asset="inferyard-$os-$arch.tar.gz"
repo=${INFERYARD_REPO:-hfeixas/inferyard}
version=${INFERYARD_VERSION:-}
if [ -n "${INFERYARD_RELEASE_BASE:-}" ]; then
  base=${INFERYARD_RELEASE_BASE%/}
elif [ -n "$version" ]; then
  version=${version#v}
  base="https://github.com/$repo/releases/download/v$version"
else
  base="https://github.com/$repo/releases/latest/download"
fi

if [ -n "${INFERYARD_BIN:-}" ]; then
  bin_dir=$INFERYARD_BIN
elif [ "$(id -u)" = 0 ]; then
  bin_dir=/usr/local/bin
else
  [ -n "${HOME:-}" ] || fail "HOME is not set; set INFERYARD_BIN to choose the install directory"
  bin_dir=$HOME/.local/bin
fi

tmp=$(mktemp -d "${TMPDIR:-/tmp}/inferyard.XXXXXX") || fail "could not create a temporary directory"
cleanup() { rm -rf "$tmp"; }
trap cleanup EXIT HUP INT TERM

fetch() {
  url=$1
  out=$2
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL --retry 3 --connect-timeout 10 -o "$out" "$url"
  elif command -v wget >/dev/null 2>&1; then
    wget -q -T 15 -O "$out" "$url"
  else
    fail "installing needs curl or wget"
  fi
}

printf 'Installing Inferyard (%s)…\n' "$asset"
if ! fetch "$base/checksums.txt" "$tmp/checksums.txt"; then
  fail "could not download $base/checksums.txt (is a public release available?)"
fi
if ! fetch "$base/$asset" "$tmp/$asset"; then
  fail "could not download $base/$asset"
fi

tr -d '\r' < "$tmp/checksums.txt" > "$tmp/checksums.clean"
expected=$(awk -v asset="$asset" '{ name=$2; sub(/^\*/, "", name); if (name == asset) { print $1; exit } }' "$tmp/checksums.clean")
[ -n "$expected" ] || fail "checksums.txt has no checksum for $asset"
if command -v sha256sum >/dev/null 2>&1; then
  actual=$(sha256sum "$tmp/$asset" | awk '{print $1}')
elif command -v shasum >/dev/null 2>&1; then
  actual=$(shasum -a 256 "$tmp/$asset" | awk '{print $1}')
else
  fail "installing needs sha256sum or shasum to verify the download"
fi
[ "$actual" = "$expected" ] || {
  printf 'inferyard: checksum mismatch for %s\n  expected %s\n  got      %s\n' "$asset" "$expected" "$actual" >&2
  exit 1
}

tar -xzf "$tmp/$asset" -C "$tmp" inferyard || fail "could not unpack $asset"
[ -f "$tmp/inferyard" ] || fail "$asset did not contain the inferyard binary"

mkdir -p "$bin_dir" || fail "could not create $bin_dir"
dest="$bin_dir/inferyard"
staged="$bin_dir/.inferyard.$$"
if command -v install >/dev/null 2>&1; then
  install -m 755 "$tmp/inferyard" "$staged" || fail "could not install to $bin_dir"
else
  cp "$tmp/inferyard" "$staged" && chmod 755 "$staged" || { rm -f "$staged"; fail "could not install to $bin_dir"; }
fi
mv -f "$staged" "$dest" || { rm -f "$staged"; fail "could not replace $dest"; }

installed_version=$("$dest" version 2>/dev/null || true)
[ -n "$installed_version" ] || fail "installed $dest but it did not run"

printf 'Inferyard installed at %s\n' "$dest"
printf '%s\n' "$installed_version"
case ":${PATH:-}:" in
  *":$bin_dir:"*) ;;
  *)
    printf '\nAdd %s to your PATH:\n  export PATH="%s:$PATH"\n' "$bin_dir" "$bin_dir"
    ;;
esac
printf '\nNext:\n  inferyard install gateway --listen 127.0.0.1:4141\n  inferyard open\n'
