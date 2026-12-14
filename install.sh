#!/bin/sh
# OpenWake 一键部署/升级：在 OpenWrt / Linux 上执行
#   通用：
#     curl -fsSL https://raw.githubusercontent.com/mousekane/openwake/main/install.sh | sh
#   大陆加速（脚本与 compose 走自建 gh-proxy，镜像默认走 dockerproxy 镜像）：
#     curl -fsSL https://gh.19901980.xyz/https://raw.githubusercontent.com/mousekane/openwake/main/install.sh | sh
# 只有一个端口 5155（管理页 + MCP），仅局域网，不要转发到外网。
# 重复执行即升级：会先备份已有配置与旧 compose，不清数据卷、配置不丢。
#
# 可选环境变量：
#   OPENWAKE_DIR       安装目录，默认 /opt/openwake
#   OPENWAKE_IMAGE     镜像地址，默认 ghcr.dockerproxy.net/mousekane/openwake:latest
#                      （ghcr.io 的大陆镜像，拉取快；失败自动回退 ghcr.io 直连）
#   OPENWAKE_GH_PROXY  GitHub 文件加速前缀，默认 https://gh.19901980.xyz/
#                      设为空字符串则直连 raw.githubusercontent.com
set -e
DIR="${OPENWAKE_DIR:-/opt/openwake}"
GH_PROXY="${OPENWAKE_GH_PROXY-https://gh.19901980.xyz/}"
COMPOSE_URL="https://raw.githubusercontent.com/mousekane/openwake/main/docker-compose.yml"
if [ -n "${OPENWAKE_IMAGE:-}" ]; then
  IMAGE="$OPENWAKE_IMAGE"
  IMAGE_DEFAULTED=0
else
  IMAGE="ghcr.dockerproxy.net/mousekane/openwake:latest"
  IMAGE_DEFAULTED=1
fi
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
# 先下到临时文件、验过是新版（带 OPENWAKE_IMAGE 占位）才替换，失败不动现有 compose。
# gh-proxy 有边缘缓存，刚推的新版可能还没刷新，所以带时间戳参数绕缓存；
# 大陆直连 raw.githubusercontent.com 不可靠，只作最后兜底。
TMP_COMPOSE="docker-compose.yml.download"
rm -f "$TMP_COMPOSE"
DOWNLOAD_OK=0
if [ -n "$GH_PROXY" ]; then
  for URL in "${GH_PROXY}${COMPOSE_URL}?t=$(date +%s)" "${GH_PROXY}${COMPOSE_URL}"; do
    if curl -fsSL -o "$TMP_COMPOSE" "$URL" && grep -q 'OPENWAKE_IMAGE' "$TMP_COMPOSE"; then
      DOWNLOAD_OK=1
      break
    fi
  done
fi
if [ "$DOWNLOAD_OK" != "1" ]; then
  echo "==> 加速地址没拿到新版 compose，改直连 GitHub"
  if curl -fsSL -o "$TMP_COMPOSE" "$COMPOSE_URL" && grep -q 'OPENWAKE_IMAGE' "$TMP_COMPOSE"; then
    DOWNLOAD_OK=1
  fi
fi
if [ "$DOWNLOAD_OK" != "1" ]; then
  echo "下载 docker-compose.yml 失败，现有 compose 未动，请稍后重跑本脚本。" >&2
  rm -f "$TMP_COMPOSE"
  exit 1
fi
mv "$TMP_COMPOSE" docker-compose.yml
# 把镜像地址写进 .env，compose 读它；以后手动 docker compose pull 也走同一镜像。
write_image_env() {
  if [ -f .env ]; then
    grep -v '^OPENWAKE_IMAGE=' .env > .env.tmp || true
    mv .env.tmp .env
  fi
  echo "OPENWAKE_IMAGE=$1" >> .env
}
write_image_env "$IMAGE"
echo "==> 拉取并启动（host 网络模式，端口 5155，仅局域网；镜像 $IMAGE）"
if ! docker compose pull; then
  if [ "$IMAGE_DEFAULTED" = "1" ]; then
    echo "==> 镜像加速拉取失败，回退 ghcr.io 直连"
    IMAGE="ghcr.io/mousekane/openwake:latest"
    write_image_env "$IMAGE"
    docker compose pull
  else
    exit 1
  fi
fi
docker compose up -d
echo ""
echo "完成！内网管理页：http://<OpenWrt-IP>:5155（有密码、有设置）"
echo "首次打开先设置管理密码；然后在页面填：Cloudflare Token + 域名、Win PC 的 IP/MAC/SSH 账号。"
echo "AI agent 接入：MCP 仅宿主机本机回环，SSH 登录宿主机后调 http://127.0.0.1:5155/mcp，没有其它途径。"
echo "不要把任何端口转发到外网。"
echo "更新：重跑本脚本，或 cd $DIR && docker compose pull && docker compose up -d"
