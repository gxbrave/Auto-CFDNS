# Auto-CFDNS

基于 [CloudflareSpeedTest](https://github.com/XIU2/CloudflareSpeedTest) 的 IPv4 定时优选服务。支持 Cloudflare 和阿里云混合解析，Web 和纯文件模式共用一份 [config.yaml 示例](config.example.yaml)。两种部署方式均支持 Linux AMD64、ARM64。

## Docker Compose

保存为 `compose.yaml`，执行 `docker compose up -d`。

```yaml
services:
  autocfdns:
    image: ghcr.io/gxbrave/auto-cfdns:latest
    container_name: auto-cfdns
    restart: always
    ports: ["127.0.0.1:8080:8080"]
```

访问 [管理台](http://127.0.0.1:8080)。首次在 Docker 主机上用下列命令读取一次性初始化码，在网页创建管理员账户和密码。首次设置前重启会刷新初始化码。

```sh
docker exec auto-cfdns /opt/autocfdns/autocfdns -data /data -setup-token
```

镜像全程以普通用户 `10001:10001` 运行，使用 Docker 默认网络。在支持无特权 ICMP 的 Docker 环境中无需额外授权即可 Ping。默认配置由镜像声明 `/data` 匿名卷。重启和原地升级会保留它。**执行 `docker compose down` 后再启动不会自动关联旧匿名卷。** 长期部署建议在首次启动前按下节挂载宿主机目录。已有匿名卷时请先停服并备份数据，避免新挂载遮住原有配置。

### 挂载宿主机目录

在上面的 `autocfdns` 服务下增加一行 `volumes: ["./data:/data"]`，与 `ports` 同级。以下命令适用于常规 Linux Docker。请在 Compose 文件所在目录运行，并将 `./data` 换成实际挂载路径。

**首次启动或 Docker 已自动创建空目录时**，先准备应用专用目录。即使目录已存在，`install -d` 也会设置目录本身的归属和权限，保留目录中的文件。

```sh
sudo install -d -m 700 -o 10001 -g 10001 ./data
docker compose up -d
docker compose logs --tail=10 autocfdns
```

**出现 `open /data/.lock: permission denied` 时**，服务在启动阶段无法创建或打开进程锁。宿主机目录挂载到 `/data` 后会覆盖镜像中原有的目录权限。先确认挂载源和写权限，再检查现有文件。

```sh
docker inspect auto-cfdns --format '{{range .Mounts}}{{println .Source "->" .Destination "rw=" .RW}}{{end}}'
sudo ls -lan ./data
```

- 如果目录为空且属于 `0:0`，执行上面的首次启动命令。若容器正反复重启，先执行 `docker compose stop autocfdns`。
- 如果已有数据，先停服并备份。确认目录专用于 Auto-CFDNS 后，执行 `sudo chown -Rh 10001:10001 ./data` 和 `sudo chmod 700 ./data`，再执行 `docker compose up -d`。不要删除 `.lock` 或把含密钥的目录设为全员可写。
- 如果 `rw=false`，请取消该数据目录的只读挂载。使用 rootless Docker 或用户命名空间映射时，请按实际映射后的宿主机 UID/GID 设置归属。启用 SELinux 的主机还需检查目录安全标签。

### 群晖 DSM / Container Manager

打开容器的存储空间设置，确认映射到 `/data` 的文件夹允许读写。使用相对路径时，先用上面的 `docker inspect` 命令核对实际路径。以下示例假设首次部署，专用空目录为 `/volume1/docker/auto-cfdns/data`。

在 Container Manager 停止项目，通过 SSH 登录 DSM，在宿主机上执行以下命令，再启动项目。

```sh
DATA=/volume1/docker/auto-cfdns/data
sudo mkdir -p "$DATA" && sudo chown 10001:10001 "$DATA" && sudo chmod 700 "$DATA"
```

这里的 `sudo` 仅用于准备宿主机目录，容器继续使用默认用户。**仅调整专用数据子目录，不要更改整个共享文件夹。** 如果仍然报错，请检查 File Station 中该文件夹的「属性 → 权限」和继承的拒绝规则。若使用 DSM 专用普通账户管理 ACL，可通过 `id 用户名` 确认其数字 UID、GID，给该账户授予专用文件夹的读写权限，并在 Compose 服务中指定匹配的 `user: "UID:GID"`。更换身份前需核对已有文件的所有权。

## Linux 一键安装

适用于使用 systemd 的 Linux，需安装 curl、tar、sha256sum 和 sudo。使用 root 时可以省略 sudo。

```sh
curl -fsSL https://github.com/gxbrave/Auto-CFDNS/releases/latest/download/install.sh | sudo bash
```

安装脚本识别架构，校验发行包，注册并启动 `autocfdns.service`。首次打开 [管理台](http://127.0.0.1:8080) 创建管理员账户。可在 [Releases](https://github.com/gxbrave/Auto-CFDNS/releases) 下载对应架构的压缩包及校验清单。

两种方式均默认仅开放于宿主机回环地址。远程访问可在本机运行 `ssh -N -L 18080:127.0.0.1:8080 user@server`，打开 http://127.0.0.1:18080 。若使用 HTTPS 反向代理，请保留原始 Host、关闭 SSE 缓冲、覆盖客户端传入的转发头，在系统设置里仅信任实际代理 IP。不要把未初始化的管理台公开发布。

## 首次优选

1. 在「解析设置」添加卡片，每行一个完整域名。拖动测速地址或用上下箭头调整顺序。解析卡片的顺序决定用于健康检测的首个域名。
2. 使用只读预检核对 A 记录和线路。**优选成功会把所有配置目标的同名同线路 A 记录合并为一条，关闭 Cloudflare 代理。** 请勿把需要保留多条 A 记录的域名加入配置。记录回读不符时，程序会停止该目标的清理，并继续处理其他目标。
3. 在「优选设置」配置测速参数。闪电按钮批量检查内置地址或检查当前自定义地址的 TCP 连通性。远端文件可能失效，端口可达并不保证文件可下载。下载全部失败时会尝试备用地址。建议优先使用自己维护的 HTTP 或 HTTPS 文件。
4. 在「触发设置」添加并启用规则。等待自动保存成功，再点右上角重启。可手动发起 IP 检测或直接优选。重启前继续按原配置运行，改密和注销即时生效。
5. 在「解析历史」按日期和任务查询、复制 IP 或导出测速结果。默认显示最近有测速结果的任务。系统日志支持实时查看、筛选及 TXT、JSON 下载。

### API 与权限

| 服务商 | 凭据 | 授权范围 | TTL |
| --- | --- | --- | --- |
| Cloudflare | API Token | 目标区域的 Zone Read 和 DNS Edit | auto 对应 1，通常可指定 60 到 86400 秒 |
| 阿里云 | RAM AccessKey ID 和 Secret | 查询托管域、查询子域解析、添加、更新、启用和删除指定记录 | auto 对应 600 秒，手动值取决于套餐 |

阿里云按线路代码匹配，默认 `default`。Cloudflare 同名已代理 AAAA 或 CNAME 冲突时会报错，不修改这些记录。API 凭据保存在权限为 0600 的本地配置中，网页读取时不返回原值。请保护备份并按域名限制密钥授权。

### 调度与优选规则

- 按周定时可选星期和时分秒。固定间隔从每次服务启动重新计时，到点按星期过滤。每次只执行一个任务，不补跑。直接优选仅可抢占仍在查询或 Ping 的 IP 检测。
- 只用第一张卡片第一个域名的首条匹配 A 记录，调用服务商 API 获取。发送 20 个 ICMP 包，有应答且丢包率和平均延迟均未超过阈值则结束。无记录、超限或全丢包时进入优选。API 或本地权限错误会中止检测。
- [内置 IP](ip.txt) 与自定义 IP 合并。单 IP 和 /32 全部保留，更大的网段每个 /24 抽取一个，小网段从自身范围抽一个。最后去重。支持公网 IPv4，单段最大 /12，候选上限 100000。
- 默认丢包率上限 100%，填 20 表示 20%，设为 0 只通过零丢包。延迟单位 ms，下载速度单位 MB/s。下载数量针对下载测速阶段。只使用符合条件的正速度结果，取第一名。运行时限两小时，失败或无结果不会发布新 IP。

## 纯 YAML 模式与维护

原生数据目录为 `/var/lib/autocfdns`，容器内为 `/data`。目录包含 `config.yaml`、`autocfdns.db` 与 `logs/`。日志默认 Info、保留 30 天，任务历史保留 90 天。配置和数据库分别保存。示例中的凭据和域名仅用于演示，首次安装不启用任何自动任务。

将 `server.web_enabled` 设为 `false` 可关闭 Web。原生安装可先运行 `sudo -u autocfdns /opt/autocfdns/autocfdns -data /var/lib/autocfdns -check`，再执行 `sudo systemctl restart autocfdns`。Docker 可使用前述目录挂载直接编辑配置，容器开启 Web 时监听地址应为 `0.0.0.0:8080`。执行 `docker compose restart` 应用。配置无效时查看 `journalctl -u autocfdns` 或 `docker compose logs`。

| 操作 | Docker Compose | 原生 Linux |
| --- | --- | --- |
| 升级 | `docker compose pull && docker compose up -d`，保留现有容器和卷直至升级 | 重新执行一键安装命令，自动备份数据，保留上一版二进制 |
| 备份 | 在无运行任务时停止容器，执行 `docker cp auto-cfdns:/data ./acf-backup`，再启动 | 停服务后以服务用户运行下方备份命令 |
| 回退 | 使用原版本号替换 latest 并恢复匹配的数据备份 | 停机后恢复 `/opt/autocfdns` 下两份 .prev 文件及匹配备份，再启动 |
| 卸载 | 先备份，再执行 `docker compose down` | 执行 `sudo systemctl disable --now autocfdns`，移除服务单元和程序目录，保留数据目录 |

```sh
sudo systemctl stop autocfdns
sudo -u autocfdns /opt/autocfdns/autocfdns -data /var/lib/autocfdns -backup
sudo systemctl start autocfdns
```

忘记密码时，将上述备份命令的 `-backup` 替换为 `-reset-admin`，重新初始化。容器可在停止后用 `docker run --rm --volumes-from auto-cfdns ghcr.io/gxbrave/auto-cfdns:latest -reset-admin`，再启动原容器。白名单误配时在 YAML 中修正 `auth.allowed_ips` 并重启。

若页面提示 ICMP 不可用，请检查运行环境是否支持 Linux ping socket。应用不会修改宿主机内核参数。此时仍可使用直接优选。若列表中第三方文件返回 404，请更换或移除相应地址。

## 从源码构建

使用 Go 1.26.8 或更新版本、Node.js 22 和 npm。在仓库根目录运行以下命令。

```sh
(cd web && npm ci && npm run build)
(cd engine && go build -o ../dist/cfst .)
go build -o dist/autocfdns .
go test -race ./...
(cd web && npx playwright install chromium --only-shell && npm test)
./deploy/build.sh dev
docker build -t autocfdns:local .
```

`dist/autocfdns` 与同目录的 `cfst` 配合使用。发布脚本生成两种 Linux 架构的归档和 SHA256SUMS。GitHub Actions 在原生 AMD64、ARM64 环境分别验证安装、升级、Compose 启动和账户持久化。

使用 [GPL-3.0](LICENSE)。[engine](engine) 保留 XIU2/CloudflareSpeedTest v2.3.5 的源代码与[修改说明](engine/NOTICE.md)。每个发行版的完整对应源码可从同一 Git 标签下载。
