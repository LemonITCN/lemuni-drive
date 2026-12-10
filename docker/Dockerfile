# LemuniDrive 无头版镜像：前端构建 → Go 构建（纯 Go、CGO 关闭，前端嵌进程序）→ debian 运行镜像（非 root）。
#
# 构建上下文是仓库根目录：
#   docker build -f docker/Dockerfile -t lemuni-drive .
# 运行（推荐配合反向代理，见 docker/docker-compose.caddy.yml）：
#   docker logs lemuni-drive                 首次启动打印一次性初始化令牌
#   docker exec -it lemuni-drive lemuni-drive        进入交互式菜单
#
# Web 端在镜像里默认打开、监听 0.0.0.0:7800；按 docs/spec.md §10.2，非回环监听必须二选一：
#   LEMUNI_TRUSTED_PROXIES=<反向代理所在网段>（推荐，HTTPS 由反向代理负责）
#   LEMUNI_ALLOW_PLAIN_HTTP=true（只建议局域网；默认只接受私有网段来源）
# 两者都没设置时守护进程照常运行，但拒绝打开 Web 端并在日志里说明原因。
#
# 数据目录 /data 就是全部数据（元数据库、主密钥、加密的存储凭据），务必挂卷并备份；
# 用宿主机目录时先 chown 10001:10001。
# 官方镜像源慢时可以换，例如：
#   --build-arg NODE_IMAGE=docker.1panel.live/library/node:22-bookworm-slim
#   --build-arg GO_IMAGE=docker.1panel.live/library/golang:1.26-bookworm
#   --build-arg RUNTIME_IMAGE=docker.1panel.live/library/debian:bookworm-slim
#   --build-arg APT_MIRROR=mirrors.aliyun.com --build-arg GOPROXY=https://goproxy.cn,direct
#   --build-arg NPM_REGISTRY=https://registry.npmmirror.com/

ARG NODE_IMAGE=node:22-bookworm-slim
ARG GO_IMAGE=golang:1.26-bookworm
ARG RUNTIME_IMAGE=debian:bookworm-slim

# ---------- 前端 ----------
FROM --platform=$BUILDPLATFORM ${NODE_IMAGE} AS web
ARG NPM_REGISTRY=https://registry.npmjs.org/
WORKDIR /src/lemuni-drive-web
COPY lemuni-drive-web/package.json lemuni-drive-web/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm \
    npm config set registry "$NPM_REGISTRY" && npm config set replace-registry-host always && \
    npm ci --no-audit --no-fund
COPY lemuni-drive-web/ ./
RUN npm run build && test -f dist/index.html

# ---------- 内核 ----------
FROM --platform=$BUILDPLATFORM ${GO_IMAGE} AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=
ARG COMMIT=
ARG BUILD_DATE=
ARG GOPROXY=https://proxy.golang.org,direct
ENV GOPROXY=$GOPROXY CGO_ENABLED=0
WORKDIR /src/lemuni-drive-core
COPY lemuni-drive-core/go.mod lemuni-drive-core/go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY lemuni-drive-core/ ./
COPY --from=web /src/lemuni-drive-web/dist/ ./internal/web/dist/
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    set -eu; \
    M=github.com/LemonITCN/lemuni-drive/lemuni-drive-core/internal/version; \
    LDF="-s -w"; \
    if [ -n "$VERSION" ]; then LDF="$LDF -X $M.Version=$VERSION"; fi; \
    if [ -n "$COMMIT" ]; then LDF="$LDF -X $M.Commit=$COMMIT"; fi; \
    if [ -n "$BUILD_DATE" ]; then LDF="$LDF -X $M.Date=$BUILD_DATE"; fi; \
    GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "$LDF" -o /out/lemuni-drive ./cmd/lemuni-drive

# ---------- 运行 ----------
FROM ${RUNTIME_IMAGE}
ARG APT_MIRROR=
RUN set -eux; \
    if [ -n "$APT_MIRROR" ]; then sed -i "s|deb.debian.org|$APT_MIRROR|g" /etc/apt/sources.list.d/debian.sources; fi; \
    apt-get update; \
    apt-get install -y --no-install-recommends ca-certificates tzdata; \
    rm -rf /var/lib/apt/lists/*; \
    groupadd --system --gid 10001 lemuni; \
    useradd --system --uid 10001 --gid 10001 --home-dir /data --no-create-home --shell /usr/sbin/nologin lemuni; \
    mkdir -p /data; \
    chown 10001:10001 /data; \
    chmod 700 /data
COPY --from=build /out/lemuni-drive /usr/local/bin/lemuni-drive
# LEMUNI_IN_DOCKER：默认数据目录 /data、默认监听 0.0.0.0:7800、禁止程序自升级（换新镜像升级）
ENV LEMUNI_IN_DOCKER=1 \
    LEMUNI_DATA_DIR=/data \
    LEMUNI_SERVER_ENABLED=true \
    HOME=/data
USER 10001:10001
WORKDIR /data
VOLUME ["/data"]
EXPOSE 7800
# 经本机控制通道确认守护进程在运行（不依赖 Web 端是否打开）
HEALTHCHECK --interval=30s --timeout=10s --start-period=30s --retries=3 CMD ["/usr/local/bin/lemuni-drive", "status", "--json"]
STOPSIGNAL SIGTERM
ENTRYPOINT ["/usr/local/bin/lemuni-drive"]
CMD ["daemon"]
