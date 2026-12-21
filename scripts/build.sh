#!/bin/sh
# Builds the program for every platform into dist/, with checksums: scripts/build.sh 0.1.0
# Each file is named as its machine names itself (uname -sm), so one command fetches the right one anywhere.
set -eu
cd "$(dirname "$0")/.."
version=${1:?say which version, such as 0.1.0}
rm -rf dist && mkdir dist
export COPYFILE_DISABLE=1 # or a Mac adds files of its own to the archives
build() {
  mkdir "dist/$3"
  CGO_ENABLED=0 GOOS=$1 GOARCH=$2 go build -trimpath -ldflags "-s -w -X main.version=$version" -o "dist/$3/inferyard" .
  tar --no-xattrs -czf "dist/inferyard-$3.tar.gz" -C "dist/$3" inferyard -C ../.. LICENSE README.md
  rm -r "dist/$3"
}
build darwin arm64 Darwin-arm64
build darwin amd64 Darwin-x86_64
build linux arm64 Linux-aarch64
build linux amd64 Linux-x86_64
cd dist && { command -v sha256sum >/dev/null && sha256sum *.tar.gz || shasum -a 256 *.tar.gz; } > checksums.txt
cat checksums.txt
