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
expect_failure "$work/data:/data:ro" '数据目录为只读'
# Foreign files (even hidden ones) prevent automatic ownership changes.
touch "$work/data/.hidden"
before=$(stat -c '%u:%g:%a' "$work/data" "$work/data/.hidden")
expect_failure "$work/data:/data" 'UID:GID 为 10001:10001'
[[ $(stat -c '%u:%g:%a' "$work/data" "$work/data/.hidden") == "$before" ]]
touch "$work/data/.lock"
chmod 600 "$work/data/.lock"
expect_failure "$work/data:/data" '已有的 .lock'
"${admin[@]}" chown 10001:10001 "$work/data" "$work/data/.lock"
"${admin[@]}" chmod 700 "$work/data"
cid=$(docker run --rm -d -p 127.0.0.1::8080 -v "$work/data:/data" "$image")
curl -fsS --retry 5 --retry-all-errors --retry-delay 1 "http://$(docker port "$cid" 8080/tcp)/healthz"
"${admin[@]}" test -s "$work/data/config.yaml"
expect_failure "$work/data:/data" '数据目录已被占用'

# A Docker-created root-owned directory must just work, including after recreation.
docker stop "$cid" >/dev/null
cid=
for attempt in 1 2; do
  cid=$(docker run --rm -d -p 127.0.0.1::8080 -v "$work/fresh:/data" "$image")
  curl -fsS --retry 5 --retry-all-errors --retry-delay 1 "http://$(docker port "$cid" 8080/tcp)/healthz"
  pid=$(docker inspect "$cid" --format '{{.State.Pid}}')
  awk '/^Uid:|^Gid:/{ for(i=2;i<=5;i++) if($i!=10001) exit 1; seen++ }
       /^Groups:/{ if(NF!=1) exit 1; seen++ }
       /^CapEff:/{ if($2 !~ /^0+$/) exit 1; seen++ }
       END { if(seen!=4) exit 1 }' "/proc/$pid/status"
  for file in . .lock config.yaml autocfdns.db; do
    [[ $("${admin[@]}" stat -c '%u:%g' "$work/fresh/$file") == 10001:10001 ]]
  done
  docker stop "$cid" >/dev/null
  cid=
done
