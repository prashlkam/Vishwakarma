#!/usr/bin/env bash
# Builds the canvas and a self-contained program for every platform into dist/.
#
#   scripts/build.sh 1.2.3
set -euo pipefail

version="${1:?usage: scripts/build.sh <version>}"
cd "$(dirname "$0")/.."

(cd web && npm ci --ignore-scripts && npm run build)

mkdir -p dist
names=()
for os in linux darwin windows; do
  for arch in amd64 arm64; do
    name="vishwakarma_${os}_${arch}"
    if [ "$os" = windows ]; then name="$name.exe"; fi
    echo "building $name"
    CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath \
      -ldflags "-s -w -X main.version=$version" -o "dist/$name" ./cmd/vishwakarma
    names+=("$name")
  done
done

cd dist
if command -v sha256sum >/dev/null; then sum=(sha256sum); else sum=(shasum -a 256); fi
"${sum[@]}" "${names[@]}" > checksums.txt
