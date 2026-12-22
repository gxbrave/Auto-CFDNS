# Auto-CFDNS

基于 [CloudflareSpeedTest](https://github.com/XIU2/CloudflareSpeedTest) 的 IPv4 定时优选服务。支持直接测速和通过 [mihomo](https://github.com/MetaCubeX/mihomo) 节点测速。支持 Cloudflare 和阿里云混合解析，Web 和纯文件模式共用一份 [config.yaml 示例](config.example.yaml)。两种部署方式均支持 Linux AMD64、ARM64。

## Docker Compose

在群晖 Container Manager 中新建项目，选择专用项目文件夹，粘贴下面的 [Compose 配置](compose.yaml) 并启动。命令行部署时，将配置保存为 `compose.yaml`，执行 `docker compose up -d`。首次部署可让 Docker 自动创建 `data` 子目录，无需手动授权。

```yaml
services:
  autocfdns:
    image: ghcr.io/gxbrave/auto-cfdns:latest
    container_name: auto-cfdns
    restart: always
    ports: ["8080:8080"]
    volumes: ["./data:/data"]
```

打开 `http://群晖IP:8080` 或 [本机管理台](http://127.0.0.1:8080)。在 File Station 的项目目录下，用有读取权限的账户打开 `data/setup-token`，将初始化码填入网页并创建管理员。也可从 Docker 主机读取初始化码。

```sh
docker exec auto-cfdns /opt/autocfdns/autocfdns -data /data -setup-token
```

创建管理员后会删除初始化码。创建前若重启，请重新读取。**此示例在宿主机所有网络接口发布 8080 端口，请限制在可信内网使用。** 只需本机访问时可改为 `ports: ["127.0.0.1:8080:8080"]`。

## Linux 一键安装

适用于使用 systemd 的 Linux，需安装 curl、tar、sha256sum 和 sudo。使用 root 时可以省略 sudo。

```sh
curl -fsSL https://github.com/gxbrave/Auto-CFDNS/releases/latest/download/install.sh | sudo bash
```

安装脚本识别架构，校验发行包，注册并启动 `autocfdns.service`。首次打开 [管理台](http://127.0.0.1:8080) 创建管理员账户。可在 [Releases](https://github.com/gxbrave/Auto-CFDNS/releases) 下载对应架构的压缩包及校验清单。

原生安装默认只监听本机回环地址。远程访问可在本机运行 `ssh -N -L 18080:127.0.0.1:8080 user@server`，打开 http://127.0.0.1:18080 。若使用 HTTPS 反向代理，请保留原始 Host、关闭 SSE 缓冲、覆盖客户端传入的转发头，在系统设置里仅信任实际代理 IP。不要把未初始化的管理台公开发布。

## 挂载宿主机目录

Compose 将项目下的 `./data` 映射到容器的 `/data`。在群晖 File Station 中可以看到 `data/config.yaml`、`data/autocfdns.db` 和 `data/logs/`。重建项目时保留原目录和映射，账户、配置、历史和日志就会保留。配置含 API 密钥，文件默认仅允许所有者读写，实际访问还受 DSM 权限限制。

从 v0.1.3 开始，容器启动时短暂使用 root 检查挂载目录。只有目录为空时才会调整目录本身的归属和所有者权限。随后清除附加组，切换到 `10001:10001`，再加载配置、打开数据库和启动服务。已有内容的目录不会自动改归属。无需特权模式、额外能力或修改宿主机内核参数。支持无特权 ICMP 的 Docker 环境可直接使用 Ping。

**旧版出现 `open /data/.lock: permission denied` 时**，若已挂载专用空目录，在 Container Manager 拉取新镜像并重建容器，或执行 `docker compose pull && docker compose up -d`。仅重启旧容器不会更新镜像。旧版使用匿名卷且有数据时，先停服、备份并迁移数据，再更换映射。

如果升级后仍报错，请核对以下几项。

- 在 Container Manager 确认 `/data` 映射到正确的专用子目录且允许读写。File Station 的「属性 → 权限」中检查继承的拒绝规则。不要更改整个共享文件夹的权限。
- 隐藏文件、`@eaDir` 或已有的 `.lock` 都会使目录被视为非空。首次部署可换一个全新的专用目录。已有数据时先停服备份，检查目录和应用文件是否允许 `10001:10001` 读写，不要删除锁文件或将权限设为 777。
- 若显式指定非 root 的 `user`，容器会直接使用该身份，跳过自动初始化。使用用户命名空间映射时请核对宿主机上的实际 UID 和 GID。

## 首次优选

1. 在「解析设置」添加卡片，每行一个完整域名。拖动测速地址或用上下箭头调整顺序。解析卡片的顺序决定用于健康检测的首个域名。
2. 使用只读预检核对 A 记录和线路。**优选成功会把所有配置目标的同名同线路 A 记录合并为一条，关闭 Cloudflare 代理。** 请勿把需要保留多条 A 记录的域名加入配置。记录回读不符时，程序会停止该目标的清理，并继续处理其他目标。
3. 在「优选设置」配置测速参数。闪电按钮批量检查内置地址或检查当前自定义地址的 TCP 连通性。远端文件可能失效，端口可达并不保证文件可下载。下载全部失败时会尝试备用地址。建议优先使用自己维护的 HTTP 或 HTTPS 文件。
4. 在「触发设置」添加并启用规则。等待自动保存成功，再点右上角重启。可手动发起 IP 检测或直接优选。重启前继续按原配置运行，改密和注销即时生效。
5. 在「解析历史」按日期和任务查询、复制 IP 或导出测速结果。默认显示最近有测速结果的任务。系统日志支持实时查看、筛选及 TXT、JSON 下载。

### 节点优选

「优选设置」顶部可以切换 **CFST优选** 和 **节点优选**。两种模式分别保存地址、测速参数和自定义 IP，旧配置默认使用 CFST。节点模式固定一个节点，逐个替换它的连接 IP。写入 DNS 的始终是测速胜出的候选 IPv4。

1. 选择「节点优选」，粘贴单个 mihomo `proxies` YAML 或一条 VLESS、VMess、Trojan、Shadowsocks 分享链接。可使用 VLESS XHTTP（包括 `stream-one`）、WebSocket、gRPC 等传输。复杂参数建议直接用 YAML。仅接收单节点，暂不支持订阅、链式代理、外部插件、外部证书文件或单独指定 XHTTP 下行节点。
2. 点击「从 GitHub 安装」。程序按架构拉取 [mihomo 官方最新稳定版](https://github.com/MetaCubeX/mihomo/releases/latest)。也可点页面上的文件名，在其他设备下载官方包，再点「手动上传」。安装时校验 SHA-256、架构和版本，成功后原子替换，下次任务直接使用。正在使用内核时更新会被拒绝。CFST 模式不需要安装内核。
3. 设置 HTTP 或 HTTPS 文件地址和速度上下限。可先用「节点单 IP 下载测速」输入已知可用的 CF IP，通过已保存的节点预览各地址的速度。手动预览无需重启，不会写 DNS。**切换正式任务的优选模式和参数仍需重启。**
4. 重启后在「触发设置」执行「IP 连通性检测」或「直接优选」。原有的定时和间隔规则会自动使用已生效的模式。实时详情和历史都可以查看 TCP 延迟、204 延迟、下载速度、完成时间和未达标原因。

**IP 连通性检测** 通过服务商 API 取当前 A 记录，将首个 IP 代入节点，经 mihomo 请求 `https://www.google.com/generate_204` 共 5 次，每次限时 5 秒。只有 HTTP 204 算成功。至少成功一次、失败率不超过丢包率上限、成功请求平均延迟不超过触发阈值时结束。阈值默认 1000 ms。没有 A 记录、全部失败或超限时进入优选。节点模式无需 ICMP 权限。

**节点优选流程**

1. 按配置顺序找到 TCP 可达的测速地址。CFST 按节点原端口、TCP 丢包率和平均延迟初筛 IPv4。
2. **全部通过初筛的 IP** 各通过 mihomo 测 3 次 Google 204，每次限时 5 秒，最多同时检测 32 个 IP。保留节点的端口、TLS 域名和传输参数。每个 IP 取成功请求中的最低延迟，3 次全失败则跳过下载。全部检测结束后统一按最低延迟升序排列，延迟相同时沿用 TCP 排名。候选越多、超时越多，等待首个下载的时间越长。
3. 从延迟最低的 IP 开始逐个下载。速度按实际接收字节数和含连接时间的总耗时计算。速度必须为正且在上下限内，两端均含，上限 0 表示不限。测速不会跟随重定向或退回直连。没有有效下载数据时，在单 IP 的剩余测速时间内按顺序尝试可达的备用文件。若文件一直无响应直到超时，下个 IP 从后续地址开始尝试。后续优先使用下载成功的地址。速度超出范围时直接测下一个 IP。
4. **目标达标 IP 数量**（`node.download_count`，默认 10）只统计下载达标的 IP。达到目标或候选耗尽时停止，用达标结果中下载速度最快的 IP 更新全部域名。例如目标 10 个，前 10 个都未达标，会继续测第 11 个。如果最终仅 6 个达标，仍然保留这 6 个并使用最快的 IP。0 个达标时保留原解析。

**纯配置文件** 在 `config.yaml` 中使用下方结构。节点示例仅展示格式。网页输入框只需粘贴从 `proxies:` 开始的部分。若使用分享链接，将 `proxy` 的值直接设为带引号的完整链接。其他字段见 [config.example.yaml](config.example.yaml)。

```yaml
mode: node
node:
  proxy: |
    proxies:
      - name: example
        type: vless
        server: edge.example.org
        port: 443
        uuid: "替换为自己的 UUID"
        tls: true
        servername: edge.example.org
        network: xhttp
        xhttp-opts:
          host: edge.example.org
          path: /example
          mode: stream-one
  download_count: 10
  download_time_seconds: 10
  min_download_speed_mb_per_sec: 0
  max_download_speed_mb_per_sec: 0
  trigger_latency_threshold_ms: 1000
  max_loss_percent: 20
```

关闭 Web 时可在停服后通过命令安装。使用本地文件时，将 `github` 替换为服务用户可读的文件路径。Docker 中可将离线包放在映射目录内，并使用 `/data/文件名`。

```sh
# Docker Compose
docker compose stop autocfdns
docker compose run --rm --no-deps autocfdns -install-mihomo github
docker compose up -d

# Linux systemd
sudo systemctl stop autocfdns
sudo -u autocfdns /opt/autocfdns/autocfdns -data /var/lib/autocfdns -install-mihomo github
sudo systemctl start autocfdns
```

离线校验支持官方 `v1.19.35` 的 Linux AMD64 compatible 或 ARM64 标准版 `.gz` 及其解压文件。后续最新稳定版需上传官方 `.gz` 并联网核对 GitHub 发布摘要。反向代理需允许足够大的上传请求。内核保存在数据目录的 `mihomo` 文件中，挂载目录需要允许执行。沿用原有 Compose，无需增加映射端口或容器权限。

直接粘贴原节点即可，`server` 无需占位符。测速时程序只在临时副本里替换连接 IP，保存的节点原文保持不变。已登录的管理员再次打开「优选设置 → 节点优选」时，会看到完整 YAML 或分享链接，可直接编辑。输入框包含 UUID 或密码，请通过可信网络或 HTTPS 访问，避免分享截图。点击「删除节点」会同时切回 CFST。请保护配置和备份，仅使用可信节点及下载地址。测速会消耗节点流量。

### 立即重启

点击右上角「重启服务」并确认后，服务会先校验已保存的配置，随后立即中断 IP 检测、优选测速或 DNS 更新，清除排队任务并重新启动。中断的任务会记入历史，重启后不会续跑。若配置无效，当前服务继续运行。

**已发给 DNS 服务商的请求可能仍会生效。** 在解析更新期间重启后，请通过「解析设置 → 只读预检」核对各域名。

### 实时优选

任务运行时，点击任意页面右下角的浮动按钮或「触发设置 → 实时详情」查看进度。关闭详情后任务继续运行。

- 延迟检测并发执行，显示已完成数、候选总数、超时数及筛选后的合格数。
- 下载测速逐个执行。当前 IP 的速度每半秒采样一次，Web 约每秒刷新一次。曲线显示当前 IP 最近 20 秒内的采样。很快结束的 IP 可能直接进入列表。
- 已测速列表默认按完成时间倒序排列。点击 IP、最终速度、延迟、丢包、结果或完成时间表头可对全部数据排序，再次点击反向排序。手机上用下拉框选择字段。直接滚动就能查看全部结果，浏览器最多渲染 96 条明细。
- 「实时」默认开启。关闭后列表保留当前结果，可以滚动、排序、复制 IP。上方实时速度、曲线和进度继续更新。再次打开「实时」或重新打开面板即可查看最新列表。排序和暂停显示都不影响测速或解析。
- 节点优选全程使用一张表，每个 IP 一行。完成 3 次检测后显示最低成功延迟和检测时间，完成下载后在同一行更新速度、结果和完成时间。鼠标悬停在「节点 204」列可查看三次采样。未轮到下载的 IP 显示「待测速」，任务结束后显示「未测速」。切换备用文件保留已有结果。
- 任务结束后可从「触发设置 → 最近任务」查看本轮明细，直到下一任务开始或服务重启。从 v0.1.7 起，每轮结束时会把已完成的下载明细写入「解析历史」，包括低于下限、无有效速度的 IP 和完成时间，默认保存 90 天。节点优选还会保存仅完成 204 检测的 IP。CFST 多轮任务可切换测速地址查看。旧记录保持原样，实时曲线和未完成的单次下载不归档。CSV 和 JSON 仍导出最终优选结果。

### 单 IP 下载测速

在「优选设置」的测速地址下方输入一个公网 IPv4，并设置每个地址的最长测试时间（1–3600 秒）。点击「下载测速」后，服务器按当前页面上的顺序逐个测试所有地址，包括自定义地址。可随时停止。切换选项卡后仍在运行，刷新或关闭网页会中止测速。

CFST 模式每次请求连接指定 IP 和 URL 端口，保留原始域名和 HTTPS 证书校验。平均速度按收到的字节数和包含连接在内的实际耗时计算，文件提前下载完成时立即测试下一个。重定向和 HTTP 错误显示状态码，失败后继续测试。下载内容直接丢弃，仍会消耗流量。

手动对比与自动任务互斥，对比期间到点的任务会跳过。对比不会写 DNS、调整地址顺序或写入解析历史，结果只保留在当前页面。

### 自动保存

输入时可以随时停顿。移出输入框或在单行框按回车后，页面会自动保存。多行框按回车即可换行。开关、下拉选项和拖动排序仍自动保存。

右上角显示「待补全」或「请检查配置」时，点击查看缺少的内容或校验原因。**整份配置一起保存**，有未完成的项目时，修改只暂留在当前页面。可以切换选项卡继续填写，刷新或关闭页面前请确认显示「已保存，待重启」。网络故障时可在提示中重试。

### API 与权限

| 服务商 | 凭据 | 授权范围 | TTL |
| --- | --- | --- | --- |
| Cloudflare | API Token | 目标区域的 Zone Read 和 DNS Edit | auto 对应 1，通常可指定 60 到 86400 秒 |
| 阿里云 | RAM AccessKey ID 和 Secret | 查询托管域、查询子域解析、添加、更新、启用和删除指定记录 | auto 对应 600 秒，手动值取决于套餐 |

阿里云卡片的「解析线路」可直接选择以下八项，默认选中「默认」。YAML 的 `line` 字段使用[阿里云官方线路代码](https://help.aliyun.com/zh/dns/pubz-resolve-line-enumeration/)。已有其他线路代码时，下拉框会保留并显示该值。

| 解析线路 | 默认 | 中国移动 | 中国联通 | 中国电信 | 中国教育网 | 中国广电网 | 中国鹏博士 | 境外 |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `line` | `default` | `mobile` | `unicom` | `telecom` | `edu` | `btvn` | `drpeng` | `oversea` |

Cloudflare 同名已代理 AAAA 或 CNAME 冲突时会报错，不修改这些记录。API 凭据保存在权限为 0600 的本地配置中，网页读取时不返回原值。请保护备份并按域名限制密钥授权。

### 调度与优选规则

- 按周定时可选星期和时分秒。固定间隔从每次服务启动重新计时，到点按星期过滤。每次只执行一个任务，不补跑。直接优选仅可抢占仍在查询或检测当前 IP 的任务。
- 只用第一张卡片第一个域名的首条匹配 A 记录，调用服务商 API 获取。CFST 模式发送 20 个 ICMP 包，有应答且丢包率和平均延迟均未超过阈值则结束。无记录、超限或全丢包时进入优选。API 或本地权限错误会中止检测。
- [内置 IP](ip.txt) 与自定义 IP 合并。单 IP 和 /32 全部保留，更大的网段每个 /24 抽取一个，小网段从自身范围抽一个。最后去重。支持公网 IPv4，单段最大 /12，候选上限 100000。
- 默认丢包率上限 100%，填 20 表示 20%，设为 0 只通过零丢包。延迟单位 ms，下载速度单位 MB/s。下载数量针对下载测速阶段。只使用符合条件的正速度结果，取第一名。运行时限两小时，失败或无结果不会发布新 IP。

## 纯 YAML 模式与维护

原生数据目录为 `/var/lib/autocfdns`，容器内为 `/data`。目录包含 `config.yaml`、`autocfdns.db` 与 `logs/`。日志默认 Info、保留 30 天，任务历史保留 90 天。配置和数据库分别保存。示例中的凭据和域名仅用于演示，首次安装不启用任何自动任务。

将 `server.web_enabled` 设为 `false` 可关闭 Web。原生安装可先运行 `sudo -u autocfdns /opt/autocfdns/autocfdns -data /var/lib/autocfdns -check`，再执行 `sudo systemctl restart autocfdns`。Docker 可使用前述目录挂载直接编辑配置，容器开启 Web 时监听地址应为 `0.0.0.0:8080`。执行 `docker compose restart` 应用。配置无效时查看 `journalctl -u autocfdns` 或 `docker compose logs`。

| 操作 | Docker Compose | 原生 Linux |
| --- | --- | --- |
| 升级 | `docker compose pull && docker compose up -d`，保持原数据目录映射 | 重新执行一键安装命令，自动备份数据，保留上一版二进制 |
| 备份 | 在无运行任务时停止容器，执行 `docker cp auto-cfdns:/data ./acf-backup`，再启动 | 停服务后以服务用户运行下方备份命令 |
| 回退 | 使用原版本号替换 latest 并恢复匹配的数据备份 | 停机后恢复 `/opt/autocfdns` 下两份 .prev 文件及匹配备份，再启动 |
| 卸载 | 先备份，再执行 `docker compose down` | 执行 `sudo systemctl disable --now autocfdns`，移除服务单元和程序目录，保留数据目录 |

```sh
sudo systemctl stop autocfdns
sudo -u autocfdns /opt/autocfdns/autocfdns -data /var/lib/autocfdns -backup
sudo systemctl start autocfdns
```

忘记密码时，将上述备份命令的 `-backup` 替换为 `-reset-admin`，重新初始化。容器可在停止后用 `docker run --rm --volumes-from auto-cfdns ghcr.io/gxbrave/auto-cfdns:latest -reset-admin`，再启动原容器。白名单误配时在 YAML 中修正 `auth.allowed_ips` 并重启。

若页面提示 ICMP 不可用，请检查运行环境是否支持 Linux ping socket。应用不会修改宿主机内核参数。此时仍可使用直接优选或节点模式。若列表中第三方文件返回 404，请更换或移除相应地址。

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

节点测速参考了 [miaospeed](https://github.com/AirportR/miaospeed) 的测速思路。mihomo 为按需独立安装的外部程序，源码及许可见 [MetaCubeX/mihomo](https://github.com/MetaCubeX/mihomo)。

使用 [GPL-3.0](LICENSE)。[engine](engine) 保留 XIU2/CloudflareSpeedTest v2.3.5 的源代码与[修改说明](engine/NOTICE.md)。每个发行版的完整对应源码可从同一 Git 标签下载。
