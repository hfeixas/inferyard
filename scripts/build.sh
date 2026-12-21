#!/bin/sh
# Builds the program for every platform into dist/, with checksums: scripts/build.sh 0.1.0
set -eu
cd "$(dirname "$0")/.."
version=${1:?say which version, such as 0.1.0}
rm -rf dist && mkdir dist
for target in darwin/arm64 darwin/amd64 linux/arm64 linux/amd64; do
  os=${target%/*} arch=${target#*/}
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$version" -o "dist/switchyard" .
  tar -czf "dist/switchyard-$version-$os-$arch.tar.gz" -C dist switchyard -C .. LICENSE README.md
  rm dist/switchyard
done
cd dist && { command -v sha256sum >/dev/null && sha256sum *.tar.gz || shasum -a 256 *.tar.gz; } > checksums.txt
cat checksums.txt
