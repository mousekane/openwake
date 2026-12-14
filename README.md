# OpenWake

OpenWrt Docker 程序：DDNS + Wake-on-LAN + SSH 开关机 + MCP agent 接入，
全部收进一个 5155 端口，**仅局域网**。

## 怎么用

- **管理页**：内网 `http://<OpenWrt-IP>:5155`，局域网打开，首次先设管理密码。
  在页面里填 PC、DDNS、OpenWrt 配置，一键开关机、看状态。
- **MCP**：只允许宿主机本机回环调用，没有其它途径（见下节）。
- **只有一个端口 5155**，管理页与 MCP 共用；公网来源一律拒绝，
  不要把 5155 转发到外网。

功能：Cloudflare DDNS（IPv4/IPv6 独立开关）、WOL 开机、SSH 关机/重启 Win PC、
一键关机 OpenWrt、PC 在线状态探测（ping + 端口）、MCP agent 接管
（写操作 5 秒冷却 + 审计日志最近 100 条）。

## MCP 接入（仅宿主机本机回环）

为了不把服务暴露在公网上，MCP 不对局域网开放、没有其它途径：
**只允许宿主机本机回环来源（`127.0.0.1` / `::1`）调用**。
agent 先 SSH 登录 OpenWrt 宿主机，再在宿主机本机调用：

```
agent ── SSH ──> OpenWrt 宿主机 ── http://127.0.0.1:5155/mcp ──> 开关机 / 查状态
```

局域网其它设备与公网来源调用 `/mcp` 一律返回 403。

在宿主机上直接调（Streamable HTTP，无状态）：

```sh
curl -X POST http://127.0.0.1:5155/mcp \
  -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"openwake_status","arguments":{}}}'
```

工具共 8 个：

| 工具 | 说明 |
|---|---|
| `openwake_health` | 健康检查，返回版本号 |
| `openwake_status` | 全部 PC + OpenWrt 在线状态（只给 id/名字/状态，不返回 IP/MAC） |
| `openwake_audit` | 最近写操作审计日志（参数 `limit`，最多 100 条，最新在前） |
| `openwake_pc_wake` | WOL 开机（参数 `pc_id`，默认 `pc1`） |
| `openwake_pc_shutdown` | SSH 关机（参数 `pc_id`） |
| `openwake_pc_restart` | SSH 重启（参数 `pc_id`） |
| `openwake_openwrt_poweroff` | SSH 关机 OpenWrt（关后本服务一起下线，慎用） |
| `openwake_ddns_refresh` | 立即刷新一次 DDNS |

注意：写操作同一目标同一动作 5 秒内只放行一次，并记审计日志。
不要用反向代理把 `/mcp` 暴露到公网（代理转发也是回环来源，会绕过限制）；
谁能 SSH 登录宿主机，谁就能调 MCP，登录权限只给可信的 agent。

## 一键部署（OpenWrt / Linux Docker）

```sh
curl -fsSL https://raw.githubusercontent.com/mousekane/openwake/main/install.sh | sh
# 之后打开 http://<OpenWrt-IP>:5155，首次设置管理密码
```

脚本会：备份已有 `data/config.json` 与旧 `docker-compose.yml`（带日期后缀，不清数据卷）、
下载最新 compose、拉镜像并启动。重复执行即为升级。脚本默认走镜像加速拉取镜像
（地址写进安装目录 `.env` 的 `OPENWAKE_IMAGE`，之后手动 `docker compose pull` 也走它），
加速拉取失败时自动回退 `ghcr.io` 直连。

或手动：

```sh
mkdir -p /opt/openwake && cd /opt/openwake
curl -fsSL -o docker-compose.yml https://raw.githubusercontent.com/mousekane/openwake/main/docker-compose.yml
docker compose pull && docker compose up -d
```

更新：`docker compose pull && docker compose up -d`

镜像：`ghcr.io/mousekane/openwake:latest`，多架构 `linux/amd64, linux/arm64, linux/arm/v7`，
由 GitHub Actions 自动构建推送（`.github/workflows/docker.yml`）。

## 最关键的一条：必须用 host 网络

`docker-compose.yml` 已默认 `network_mode: host`，不要改成桥接。

原因：WOL 魔术包是局域网广播，桥接网络的广播到不了局域网，WOL 一定失败；host 模式下
容器与宿主机同网段，广播、ping、网关探测才都正常。host 模式下 `ports` 段无效，
服务直接占宿主机 5155。

## 部署后配置（页面里填，不用改 compose）

1. **DDNS**：填 Cloudflare API Token + 域名（如 `wake.example.com`）。
   Token 在 Cloudflare 后台建：My Profile → API Tokens → Create Token，权限
   `Zone → DNS → Edit`，限定到该域名所在 Zone。域名须已托管在该 Cloudflare 账号。
   记录强制 `proxied=false`（DNS only）。
2. **Win PC**：填 IP、MAC、SSH 用户名/密码（或私钥）。
   PC 端先做一次：设置 → 应用 → 可选功能 → 添加 **OpenSSH 服务器**，服务设自动启动，
   防火墙放行 22 端口，用管理员账号。
   开机前置：BIOS 开 Wake-on-LAN、网卡属性开“允许此设备唤醒计算机”，并
   **关闭 Windows 快速启动**（快速启动下关机是混合休眠，WOL 常失效）。
3. **OpenWrt 关机**：宿主机 IP 留空时自动取容器默认网关（host 模式下即 OpenWrt 本身），
   填 root + 密码/私钥。
4. **Agent 接入**：给 agent 宿主机 SSH 登录权限，它登录后调本机回环 `http://127.0.0.1:5155/mcp`，没有其它途径。
5. **不要把 5155 转发到外网**。管理页想加 HTTPS 可在页面配置里切 `https`
   （无证书时自动生成自签名证书；正式证书放 `/data/cert.pem` + `/data/key.pem` 并重启）。

## 本地开发

```sh
go build -o openwake .
OW_DATA_DIR=./data ./openwake   # 打开 http://127.0.0.1:5155
```

## 目录结构

```
main.go / config.go   配置与持久化（/data/config.json）
agent.go              MCP agent 接入（仅本机回环）、审计、冷却、局域网限制
ddns.go               Cloudflare DDNS（A/AAAA 独立）
wol.go                魔术包构造与广播发送
ssh.go                SSH 执行 + ping/端口状态探测
web.go                管理页 API + 登录态 + TLS（自签名兜底）
web/index.html        管理页（无构建步骤，纯 HTML/JS）
Dockerfile            多架构静态编译，alpine 运行时
docker-compose.yml    host 网络一键部署
install.sh            一键拉取部署/升级脚本（自动备份配置与旧 compose）
```

## 排错速查

| 现象 | 先查 |
|---|---|
| WOL 发了但 PC 不开机 | 容器是不是 host 网络；BIOS/网卡 WOL；快速启动关了没；MAC 对不对；PC 是真关机还是休眠 |
| SSH 关机失败 | PC 的 OpenSSH 服务在跑吗；22 端口防火墙；账号是不是管理员；密码/私钥对不对 |
| DDNS 不更新 | Token 权限是不是 Zone:DNS:Edit 且 Zone 对；域名托管在该账号吗；页面 DDNS 错误栏写了什么 |
| 管理页打不开 | 容器在跑吗；是不是在局域网内访问（公网来源会被拒绝）；端口是不是 5155 |
| MCP 返回 403 | 是不是在宿主机本机调的 `127.0.0.1:5155/mcp`；局域网其它设备直连会被拒绝，先 SSH 登录宿主机 |
| MCP 连不上 | SSH 登录宿主机后在宿主机上调 `http://127.0.0.1:5155/mcp`；容器在跑吗 |
| OpenWrt 关机按钮没反应 | 宿主机 SSH 能连吗（root 密码/私钥）；容器是不是 host 网络（网关探测才准） |

## 安全提醒

- 配置文件 `/data/config.json` 含 SSH 密码和 Cloudflare Token，
  只存在容器数据卷里，不要公开分享该目录。
- 不要把 5155 直接转发到外网，也不要用同机反向代理暴露 `/mcp`（代理转发是回环来源，会绕过本机限制）。管理页密码不要与 PC/路由器密码复用；宿主机 SSH 权限只给可信 agent。
- SSH HostKey 本服务不做严格校验（家用 LAN 内重装换 key 频繁），前提是只在可信局域网内使用。
