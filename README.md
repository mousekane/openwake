# OpenWake

OpenWrt Docker 程序：DDNS + Wake-on-LAN + SSH 开关机 + MCP/REST agent 接入，
全部收进一个 5155 端口，**仅局域网**。

## v2.0.0 架构（重要，破坏性变更）

- **只有一个端口 5155**：管理页（密码登录）+ MCP（`/mcp`）+ REST（`/api/v1/agent/*`）共用同一监听。
- **v1.x 的 5055 外网无密码操作页已彻底删除**：不再监听 5055，没有公开页、没有 `/api/public/*`。
- **仅局域网是代码层强制的**：所有路由只允许私有网段 / 回环 / 链路本地来源 IP，公网来源直接 403。
  不要把 5155（或任何端口）转发到外网——转发了公网也进不来，但没必要开这个口。
- **AI agent 走 MCP 或 REST 双通道**：同一批能力、同一把 Bearer 密钥。密钥在 5155 管理页
  “Agent 接入”卡片生成/轮换/吊销，只回显一次，服务端只存 SHA-256 哈希。
- 从 v1.5 升级：拉新镜像重启即可，旧 `config.json` 直接兼容（残留的 `public_port` 字段会被忽略）；
  记得**删掉路由器/光猫上旧的 5055 端口转发**，并在管理页生成 MCP 密钥后给 agent 配置。

| 需求 | 实现 |
|---|---|
| 01 DDNS（IPv4 + IPv6，仅 Cloudflare API Token） | A / AAAA 记录独立开关，Token 权限 Zone:DNS:Edit，记录强制 DNS only，公网 IP 多源探测，默认 300 秒一轮 |
| 02 Wake-on-LAN | 魔术包（FF×6 + MAC×16）发往配置广播地址 + 255.255.255.255 + /24 广播，端口 9 和 7 双发 |
| 03 SSH 连局域网 Win PC | OpenSSH 直连，`shutdown /s /f /t 0` 关机、`shutdown /r /f /t 0` 重启，密码或私钥二选一 |
| 04 管理页 + MCP + REST，端口 5155，仅局域网 | 内网 `http(s)://<内网IP>:5155`；http 默认，https 可用自带证书或自动生成自签名证书 |
| a 绑定 Win PC 开关机状态 | 每 15 秒 ping + 3389/445/135/22 端口探测，页面实时轮询 |
| b 一键开机 Win PC | WOL |
| c 一键关机 Win PC | SSH |
| d 一键重启 Win PC | SSH |
| e 一键关机 OpenWrt | SSH 到宿主机执行 `poweroff`（二次确认） |
| f AI agent 接管 | MCP（Streamable HTTP 无状态）+ REST，Bearer 密钥，写操作 5 秒冷却 + 审计日志（最近 100 条，持久化） |

管理页有登录密码（bcrypt 存于容器内 `/data/config.json`），首次打开先设密码。
MCP/REST 密钥与管理密码相互独立。

## MCP 接入

地址：`http://<OpenWrt-IP>:5155/mcp`（Streamable HTTP，无状态；仅局域网可达）。
请求头带 `Authorization: Bearer <密钥>`，无密钥或密钥错误返回 401。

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

MCP 客户端配置示例（以支持远程 MCP + 自定义请求头的客户端为准，密钥换成你生成的）：

```json
{
  "mcpServers": {
    "openwake": {
      "url": "http://192.168.1.3:5155/mcp",
      "headers": { "Authorization": "Bearer owk_你的密钥" }
    }
  }
}
```

只支持 stdio 的旧客户端可用 `mcp-remote` 桥接：

```json
{
  "mcpServers": {
    "openwake": {
      "command": "npx",
      "args": ["-y", "mcp-remote", "http://192.168.1.3:5155/mcp",
               "--header", "Authorization: Bearer owk_你的密钥"]
    }
  }
}
```

## REST 接入

与 MCP 同一批能力、同一把密钥，统一 JSON 返回（`ok` 字段）。地址基址
`http://<OpenWrt-IP>:5155/api/v1/agent`：

| 接口 | 方法 | 说明 |
|---|---|---|
| `/health` | GET | 健康检查，返回版本号 |
| `/status` | GET | 全部 PC + OpenWrt 状态（不返回 IP/MAC） |
| `/audit?limit=20` | GET | 审计日志 |
| `/pc/{id}/wake` | POST | 发送 WOL 魔术包 |
| `/pc/{id}/shutdown` | POST | SSH 关机 Win PC |
| `/pc/{id}/restart` | POST | SSH 重启 Win PC |
| `/openwrt/poweroff` | POST | SSH 关机 OpenWrt |
| `/ddns/refresh` | POST | 立即刷新 DDNS |

```bash
KEY=owk_你的密钥
curl -H "Authorization: Bearer $KEY" http://192.168.1.3:5155/api/v1/agent/status
curl -X POST -H "Authorization: Bearer $KEY" http://192.168.1.3:5155/api/v1/agent/pc/pc1/wake
```

注意：

- 写操作同一目标同一动作 5 秒内只放行一次（超限返回 429），并记审计日志
  （`/data/audit.json`，最近 100 条，重启不丢）。
- 密钥丢失无法找回（服务端只有哈希），在管理页重新生成即可，旧密钥立即失效。

## 一键部署（OpenWrt / Linux Docker）

```sh
curl -fsSL https://raw.githubusercontent.com/mousekane/openwake/main/install.sh | sh
# 之后打开 http://<OpenWrt-IP>:5155，首次设置管理密码
```

脚本会：备份已有 `data/config.json` 与旧 `docker-compose.yml`（带日期后缀，不清数据卷）、
下载最新 compose、拉镜像并启动。重复执行即为升级。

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
4. **Agent 密钥**：管理页“Agent 接入”卡片生成密钥，填进 MCP/REST 客户端。
5. **不要转发任何端口到外网**；从 v1.x 升级的，删掉旧的 5055 转发。
   想给管理页加 HTTPS 可在页面配置里把协议切到 `https`（无证书时自动生成自签名证书，
   浏览器会提示不安全；要去掉提示就把正式证书放到 `/data/cert.pem` + `/data/key.pem` 并重启）。

## 本地开发

```sh
go build -o openwake .
OW_DATA_DIR=./data ./openwake   # 打开 http://127.0.0.1:5155
```

## 目录结构

```
main.go / config.go   配置与持久化（/data/config.json）
agent.go              MCP + REST agent 接入、密钥、审计、冷却、局域网限制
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
| MCP 返回 401 | 密钥生成了吗；`Authorization: Bearer <密钥>` 头带对了吗；轮换后客户端换新密钥了吗 |
| MCP 连不上 | 客户端和 OpenWrt 在同一局域网吗；地址是不是 `http://<OpenWrt-IP>:5155/mcp` |
| OpenWrt 关机按钮没反应 | 宿主机 SSH 能连吗（root 密码/私钥）；容器是不是 host 网络（网关探测才准） |

## 安全提醒

- 配置文件 `/data/config.json` 含 SSH 密码、Cloudflare Token 和 agent 密钥哈希，
  只存在容器数据卷里，不要公开分享该目录。
- 不要把 5155 转发到外网；管理页密码不要与 PC/路由器密码复用；agent 密钥不要写进公开代码或文档。
- SSH HostKey 本服务不做严格校验（家用 LAN 内重装换 key 频繁），前提是只在可信局域网内使用。
