#!/usr/bin/env bash
# Run via make release after the web assets have been built locally.
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p bin/linux-amd64
(
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false -tags embed_ui \
    -ldflags="-s -w" -o bin/linux-amd64/zenmind-telemetry ./cmd/error-hub
)
version=$(cat bin/linux-amd64/zenmind-telemetry Dockerfile | shasum -a 256 | cut -c1-12)
image="zenmind-telemetry:$version"
out="bin/release-$version"
docker build --platform linux/amd64 --target packaged -t "$image" -f Dockerfile bin/linux-amd64
test "$(docker image inspect -f '{{.Os}}/{{.Architecture}}' "$image")" = linux/amd64
mkdir -p "$out"
sed "s|^    image: zenmind-telemetry:.*|    image: $image|" deploy/compose.yml > "$out/compose.yml"
install -m 0644 projects.yml "$out/projects.yml"
(
  cd "$out"
  docker compose config --quiet
  archive="zenmind-telemetry-$version.tar.gz"
  docker image save "$image" | gzip -n > "$archive"
  shasum -a 256 "$archive" projects.yml compose.yml > SHA256SUMS
  shasum -a 256 -c SHA256SUMS
)
printf 'Release %s in %s\n' "$image" "$out"
