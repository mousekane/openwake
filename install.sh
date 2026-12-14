#!/bin/sh
# OpenWake 一键部署/升级：在 OpenWrt / Linux 上执行
#   curl -fsSL https://raw.githubusercontent.com/mousekane/openwake/main/install.sh | sh
# v2.0.0 起只有一个端口 5155（管理页 + MCP + REST），仅局域网，不要转发到外网。
# 重复执行即升级：会先备份已有配置与旧 compose，不清数据卷、配置不丢。
set -e
DIR="${OPENWAKE_DIR:-/opt/openwake}"
STAMP="$(date +%Y%m%d-%H%M%S)"
echo "==> 安装目录：$DIR"
mkdir -p "$DIR/data"
cd "$DIR"
if [ -f data/config.json ]; then
  cp data/config.json "data/config.json.bak-$STAMP"
  echo "==> 已备份现有配置：data/config.json.bak-$STAMP"
fi
if [ -f docker-compose.yml ]; then
  cp docker-compose.yml "docker-compose.yml.bak-$STAMP"
  echo "==> 已备份旧 docker-compose.yml：docker-compose.yml.bak-$STAMP"
fi
echo "==> 下载最新 docker-compose.yml"
curl -fsSL -o docker-compose.yml https://raw.githubusercontent.com/mousekane/openwake/main/docker-compose.yml
echo "==> 拉取并启动（host 网络模式，端口 5155，仅局域网）"
docker compose pull
docker compose up -d
echo ""
echo "完成！内网管理页：http://<OpenWrt-IP>:5155（有密码、有设置）"
echo "首次打开先设置管理密码；然后在页面填：Cloudflare Token + 域名、Win PC 的 IP/MAC/SSH 账号。"
echo "AI agent 接入：在管理页 Agent 接入卡片生成密钥，MCP 地址 http://<OpenWrt-IP>:5155/mcp。"
echo "不要把任何端口转发到外网；从 v1.x 升级的请删掉路由器/光猫上旧的 5055 转发。"
echo "更新：重跑本脚本，或 cd $DIR && docker compose pull && docker compose up -d"
