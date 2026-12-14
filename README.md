# OpenWake

OpenWrt Docker 程序：DDNS + Wake-on-LAN + SSH 开关机 + MCP agent 接入，
全部收进一个 5155 端口，**仅局域网**。

## 架构

- **只有一个端口 5155**：管理页（密码登录）+ MCP（`/mcp`）共用同一监听。
- **仅局域网是代码层强制的**：所有路由只允许私有网段 / 回环 / 链路本地来源 IP，公网来源直接 403。
  不要把 5155 直接转发到外网——管理页和 MCP 同端口，且公网来源会被拒绝。
  云端 agent 需要外网调用 MCP 时，用反向代理只放行 `/mcp` 一条路径，见下文
  “外网访问 MCP”一节；管理页始终只留在局域网。
- **AI agent 只走 MCP**：一把 Bearer 密钥。密钥在 5155 管理页
  “Agent 接入”卡片生成/轮换/吊销，只回显一次，服务端只存 SHA-256 哈希。
- 首次使用：在管理页设置管理密码、填好 PC 与 DDNS 配置，再生成 MCP 密钥给 agent 配置。

| 需求 | 实现 |
|---|---|
| 01 DDNS（IPv4 + IPv6，仅 Cloudflare API Token） | A / AAAA 记录独立开关，Token 权限 Zone:DNS:Edit，记录强制 DNS only，公网 IP 多源探测，默认 300 秒一轮 |
| 02 Wake-on-LAN | 魔术包（FF×6 + MAC×16）发往配置广播地址 + 255.255.255.255 + /24 广播，端口 9 和 7 双发 |
| 03 SSH 连局域网 Win PC | OpenSSH 直连，`shutdown /s /f /t 0` 关机、`shutdown /r /f /t 0` 重启，密码或私钥二选一 |
| 04 管理页 + MCP，端口 5155，仅局域网 | 内网 `http(s)://<内网IP>:5155`；http 默认，https 可用自带证书或自动生成自签名证书 |
| a 绑定 Win PC 开关机状态 | 每 15 秒 ping + 3389/445/135/22 端口探测，页面实时轮询 |
| b 一键开机 Win PC | WOL |
| c 一键关机 Win PC | SSH |
| d 一键重启 Win PC | SSH |
| e 一键关机 OpenWrt | SSH 到宿主机执行 `poweroff`（二次确认） |
| f AI agent 接管 | MCP（Streamable HTTP 无状态），Bearer 密钥，写操作 5 秒冷却 + 审计日志（最近 100 条，持久化） |

管理页有登录密码（bcrypt 存于容器内 `/data/config.json`），首次打开先设密码。
MCP 密钥与管理密码相互独立。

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
      "url": "http://<OpenWrt-IP>:5155/mcp",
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
      "args": ["-y", "mcp-remote", "http://<OpenWrt-IP>:5155/mcp",
               "--header", "Authorization: Bearer owk_你的密钥"]
    }
  }
}
```

注意：

- 写操作同一目标同一动作 5 秒内只放行一次，并记审计日志
  （`/data/audit.json`，最近 100 条，重启不丢）。
- 密钥丢失无法找回（服务端只有哈希），在管理页重新生成即可，旧密钥立即失效。

## 外网访问 MCP（可选：反向代理只放行 /mcp）

默认 MCP 只在局域网可达。云端 agent 需要从外网调用时，不要直接转发 5155
（管理页同端口，且服务端拒绝公网来源），用同机反向代理（以 Lucky 为例，
其它反代同理）只暴露 `/mcp` 一条路径：

```
agent ── https://<你的域名>:5155/mcp
      ── 光猫端口转发：外部 5155 → <OpenWrt-IP>:5055
      ── Lucky（监听 5055，TLS 终止）只代理 /mcp
      ── http://127.0.0.1:5155/mcp（OpenWake）
内网管理页仍是 http://<OpenWrt-IP>:5155，不变、不暴露。
```

为什么 Lucky 监听 5055 而不是 5155：OpenWake 已占用同机的 5155，
两个程序不能监听同一端口；外网端口由光猫转发做翻译，对外仍是 5155。
5055 可换任意空闲端口，光猫转发的内部端口同步改即可。

配置步骤：

1. 域名用 DDNS 指向家里公网 IP，并准备好该域名（或泛域名）的 TLS 证书。
2. Lucky 的 Web 服务加一条规则：监听端口 `5055`，开启 TLS 并选证书；
   子规则前端地址填 `<你的域名>/mcp`，后端地址填
   `http://127.0.0.1:5155/mcp`。**后端末尾必须带 `/mcp`**——Lucky 会剥掉
   前端路径前缀，后端不带后缀时请求会落到管理页首页而不是 MCP。
   默认规则保持 404 或关闭连接，确保只有 `/mcp` 被代理。
3. 光猫端口转发：TCP 外部 `5155` → 内部 `<OpenWrt-IP>:5055`。
   注意外部/内部端口别填反。
4. 在管理页“Agent 接入”卡片生成密钥，agent 客户端配置
   `url: https://<你的域名>:5155/mcp` 并带 `Authorization: Bearer <密钥>`。

验证（在外网环境测，如手机流量或云服务器；家里局域网访问外网域名可能被
光猫 NAT 回环挡住，不代表外网不通）：

```sh
# 无密钥应返回 401
curl -X POST https://<你的域名>:5155/mcp \
  -H 'Content-Type: application/json' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
# 以下两条应返回 404，说明管理页没有被暴露
curl -o /dev/null -w '%{http_code}\n' https://<你的域名>:5155/
curl -o /dev/null -w '%{http_code}\n' https://<你的域名>:5155/api/health
```

安全说明：暴露到公网的只有带 256 位随机密钥的 `/mcp`；密钥疑似泄露时
立即在管理页轮换，旧密钥随即失效。不要代理根路径，不要把管理页一起放出去。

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
4. **Agent 密钥**：管理页“Agent 接入”卡片生成密钥，填进 MCP 客户端。
5. **不要把 5155 直接转发到外网**；需要外网调用 MCP 时按“外网访问 MCP”一节用反向代理只放行 `/mcp`。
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
agent.go              MCP agent 接入、密钥、审计、冷却、局域网限制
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
- 不要把 5155 直接转发到外网；外网只经反向代理暴露带密钥的 `/mcp`，管理页不暴露。管理页密码不要与 PC/路由器密码复用；agent 密钥不要写进公开代码或文档。
- SSH HostKey 本服务不做严格校验（家用 LAN 内重装换 key 频繁），前提是只在可信局域网内使用。
