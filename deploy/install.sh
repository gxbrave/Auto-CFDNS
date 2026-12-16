#!/usr/bin/env bash
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "请使用 root 或 sudo 运行"; exit 1; }
[ -d /run/systemd/system ] || { echo "需要 systemd"; exit 1; }
case "$(uname -m)" in
 x86_64|amd64) arch=amd64;;
 aarch64|arm64) arch=arm64;;
 *) echo "暂不支持该架构"; exit 1;;
esac
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
cd "$work"
base=${ACF_RELEASE_URL:-https://github.com/gxbrave/Auto-CFDNS/releases/latest/download}
archive="autocfdns-linux-$arch.tar.gz"
curl -fsSL --retry 3 "$base/$archive" -o "$archive"
curl -fsSL --retry 3 "$base/SHA256SUMS" -o SHA256SUMS
grep "  $archive$" SHA256SUMS | sha256sum -c -
tar -xzf "$archive"
getent group autocfdns >/dev/null || groupadd --system autocfdns
id autocfdns >/dev/null 2>&1 || useradd --system --no-create-home --home-dir /var/lib/autocfdns -g autocfdns -s /usr/sbin/nologin autocfdns
install -d -o autocfdns -g autocfdns -m 700 /var/lib/autocfdns
dir=/opt/autocfdns
install -d "$dir"
if [ -x "$dir/autocfdns" ];then
 systemctl stop autocfdns
 runuser -u autocfdns -- "$dir/autocfdns" -data /var/lib/autocfdns -backup || { systemctl start autocfdns; exit 1; }
 cp "$dir/autocfdns" "$dir/autocfdns.prev"
 cp "$dir/cfst" "$dir/cfst.prev"
fi
install -m 755 autocfdns cfst "$dir/"
install -m 644 LICENSE NOTICE.md config.example.yaml "$dir/"
install -m 644 autocfdns.service /etc/systemd/system/
systemctl daemon-reload
systemctl enable --now autocfdns
sleep 1
systemctl is-active --quiet autocfdns || { journalctl -u autocfdns -n 15 --no-pager; exit 1; }
echo "Auto-CFDNS 已启动。首次安装访问 http://127.0.0.1:8080"
echo "配置 /var/lib/autocfdns/config.yaml"
gid="$(id -g autocfdns)"
read -r low high </proc/sys/net/ipv4/ping_group_range
if (( gid < low || gid > high ));then
 echo "ICMP 未授权。可为服务组 GID $gid 配置 net.ipv4.ping_group_range。直接优选不需要此权限。"
fi
