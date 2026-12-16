#!/usr/bin/env bash
set -euo pipefail
version=${1:-dev}
export CGO_ENABLED=0 GOOS=linux
mkdir -p dist/data
for arch in amd64 arm64; do
 export GOARCH=$arch
 dir=dist/$arch
 mkdir -p "$dir"
 go build -trimpath -ldflags="-s -w -X main.version=$version" -o "$dir/autocfdns" .
 (cd engine && go build -trimpath -ldflags="-s -w -X main.version=v2.3.5-autocfdns" -o "../$dir/cfst" .)
 cp deploy/autocfdns.service LICENSE engine/NOTICE.md config.example.yaml "$dir/"
 tar -C "$dir" -czf "dist/autocfdns-linux-$arch.tar.gz" autocfdns cfst autocfdns.service LICENSE NOTICE.md config.example.yaml
done
cp /etc/ssl/certs/ca-certificates.crt dist/
cp deploy/install.sh compose.yaml dist/
(cd dist; sha256sum autocfdns-linux-*.tar.gz > SHA256SUMS)
