#!/usr/bin/env bash
# Exercise the image against isolated, disposable bind mounts.
set -euo pipefail
image=${1:-ghcr.io/gxbrave/auto-cfdns:latest}
work=$(mktemp -d)
admin=()
if (( EUID != 0 )); then admin=(sudo); fi
cid=
cleanup() {
  if [[ -n $cid ]]; then docker stop "$cid" >/dev/null; fi
  "${admin[@]}" rm -r -- "$work"
}
trap cleanup EXIT
[[ $(docker image inspect "$image" --format '{{.Config.User}}') == 10001:10001 ]]
mkdir "$work/data"
chmod 755 "$work/data"
expect_failure() {
  local result
  if result=$(timeout 12 docker run --rm --network none -v "$1" "$image" 2>&1); then
    echo "expected a permission error" >&2
    exit 1
  fi
  echo "$result"
  grep -Fq "$2" <<<"$result"
}
expect_failure "$work/data:/data" 'UID:GID 为 10001:10001'
expect_failure "$work/data:/data:ro" '数据目录为只读'
touch "$work/data/.lock"
chmod 600 "$work/data/.lock"
expect_failure "$work/data:/data" '已有的 .lock'
"${admin[@]}" chown 10001:10001 "$work/data" "$work/data/.lock"
"${admin[@]}" chmod 700 "$work/data"
cid=$(docker run --rm -d -p 127.0.0.1::8080 -v "$work/data:/data" "$image")
curl -fsS --retry 5 --retry-all-errors --retry-delay 1 "http://$(docker port "$cid" 8080/tcp)/healthz"
"${admin[@]}" test -s "$work/data/config.yaml"
expect_failure "$work/data:/data" '数据目录已被占用'
