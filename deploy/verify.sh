#!/usr/bin/env bash
# Only for clean, ephemeral systemd CI runners.
set -euo pipefail
[[ "$GITHUB_ACTIONS" == true ]]
arch=$1
mkdir -p "dist/$arch" dist/data
cp /etc/ssl/certs/ca-certificates.crt dist/
tar -xzf "dist/autocfdns-linux-$arch.tar.gz" -C "dist/$arch"
cp config.example.yaml dist/data/config.yaml
sed -i 's/127.0.0.1:8080/0.0.0.0:8080/' dist/data/config.yaml
"dist/$arch/autocfdns" -data dist/data -check
rm dist/data/config.yaml
sudo ACF_RELEASE_URL="file://$PWD/dist" bash deploy/install.sh
curl -fsS http://127.0.0.1:8080/healthz
sudo ACF_RELEASE_URL="file://$PWD/dist" bash deploy/install.sh
sudo systemctl stop autocfdns
sudo test -s /var/lib/autocfdns/config.yaml
sudo find /var/lib/autocfdns/backups -name autocfdns.db | grep autocfdns.db
docker build -t ghcr.io/gxbrave/auto-cfdns:latest .
bash deploy/check-mount.sh
docker compose up -d --pull never
trap 'docker compose logs; docker compose down -v' EXIT
curl -fsS --retry 10 --retry-delay 1 --retry-all-errors --max-time 4 http://127.0.0.1:8080/healthz
docker compose exec -T autocfdns /opt/autocfdns/autocfdns -data /data -setup-token > "$RUNNER_TEMP/token"
python3 - <<'PY'
import json, urllib.request as u, os, http.cookiejar, secrets
op=u.build_opener(u.HTTPCookieProcessor(http.cookiejar.CookieJar()))
token=open(os.environ['RUNNER_TEMP']+'/token').read().strip()
payload=dict(user="admin",password=secrets.token_hex(16),token=token)
op.open(u.Request('http://localhost:8080/api/auth/setup',json.dumps(payload).encode(),{'X-Auto-CFDNS':'1'}))
assert json.load(op.open('http://localhost:8080/api/status'))['ping']
PY
docker compose down
docker compose up -d --pull never
curl -fsS --retry 10 --retry-delay 1 --retry-all-errors --max-time 4 http://127.0.0.1:8080/api/auth/status | grep '"setup":false'
docker compose restart
curl -fsS --retry 10 --retry-delay 1 --retry-all-errors --max-time 4 http://127.0.0.1:8080/api/auth/status | grep '"setup":false'
