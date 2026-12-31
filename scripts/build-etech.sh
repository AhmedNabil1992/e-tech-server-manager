#!/usr/bin/env bash
# Build local E-Tech images. No push, no registry login, no deploy.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."
command -v docker >/dev/null || { echo "Docker is required"; exit 1; }
if [[ -n "$(git status --porcelain)" ]]; then
  echo 'Commit or stash changes before building a reviewable image.' >&2; exit 1
fi
version="$(git rev-parse --short=12 HEAD)"
docker build --target core --build-arg VERSION="etech-$version" -t e-tech-server-manager:local .
docker build --target agent --build-arg VERSION="etech-$version" -t e-tech-server-manager-agent:local .
if [[ "${1:-}" == "--with-runner" ]]; then
  docker build --target runner --build-arg VERSION="etech-$version" -t e-tech-server-manager-runner:local .
fi
echo "Local images built from $version; nothing has been deployed or pushed."
