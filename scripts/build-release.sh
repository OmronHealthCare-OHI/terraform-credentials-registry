#!/usr/bin/env bash
# Builds the release archives and their checksums in dist/.
# Usage: scripts/build-release.sh <version>
set -euo pipefail

version=${1:?usage: scripts/build-release.sh <version>}
if [[ ! $version =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "not a version like 1.2.3: $version" >&2
  exit 1
fi
cd "$(dirname "${BASH_SOURCE[0]}")/.."
name=terraform-credentials-registry

rm -rf dist
for platform in darwin_amd64 darwin_arm64 linux_amd64 linux_arm64; do
  mkdir -p "dist/$platform"
  CGO_ENABLED=0 GOOS=${platform%_*} GOARCH=${platform#*_} go build -trimpath \
    -ldflags "-s -w -X main.version=$version" -o "dist/$platform/$name" .
  # No version in the file name, so releases/latest/download/<file> always works.
  tar -czf "dist/${name}_$platform.tar.gz" -C "dist/$platform" "$name"
  rm -r "dist/$platform"
done
cd dist
if command -v sha256sum >/dev/null; then sha256sum -- *.tar.gz; else shasum -a 256 -- *.tar.gz; fi >checksums.txt
