#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
[[ -z "$(git status --porcelain)" ]] || { echo "Refusing dirty checkout; build a reviewed commit." >&2; exit 1; }
export GOTOOLCHAIN=local
[[ "$(go env GOOS)" == linux ]] || { echo "Build on Linux (or set GOOS=linux with GOARCH matching the target)." >&2; exit 1; }
go mod verify
version="$(git rev-parse --short=12 HEAD)"
mkdir -p dist
CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$version" -o dist/etech-gate ./cmd/gate
CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$version" -o dist/etech-agent ./cmd/agent
CGO_ENABLED=0 go build -trimpath -o dist/etech-backup ./cmd/nativebackup
(cd dist && sha256sum etech-gate etech-agent etech-backup > SHA256SUMS)
echo "Built revision $version in dist; review and transfer binaries and SHA256SUMS together."
