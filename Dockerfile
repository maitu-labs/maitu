# syntax=docker/dockerfile:1.7@sha256:a57df69d0ea827fb7266491f2813635de6f17269be881f696fbfdf2d83dda33e
# 标准三阶段多架构构建（零 QEMU，最终镜像基于 distroless/static:nonroot）：
#   Stage 1: 构建 React + Vite 前端产物 -> internal/webui/dist
#   Stage 2: 嵌入前端产物与时区库，纯 Go 静态交叉编译目标架构二进制并预备 rootfs
#   Stage 3: 最小化 distroless/static-debian12:nonroot（自带 CA 证书、非 root 65532、零 shell）

FROM --platform=$BUILDPLATFORM node:24-alpine@sha256:deb5d6677935319519001805859a80efb24b45a7e9e291f574809f3b938eba6f AS web-builder
WORKDIR /src/web
RUN corepack enable && corepack prepare pnpm@11.29.1 --activate
COPY web/package.json web/pnpm-lock.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS go-builder
ARG TARGETOS=linux
ARG TARGETARCH=amd64
ARG VERSION=dev
ARG COMMIT=none
ARG BUILD_DATE=unknown
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY --from=web-builder /src/internal/webui/dist ./internal/webui/dist
RUN mkdir -p /rootfs/app/data /rootfs/usr/local/bin \
    && CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
       go build -trimpath \
       -ldflags "-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.buildDate=${BUILD_DATE}" \
       -o /rootfs/usr/local/bin/mt ./cmd/mt \
    && chmod 755 /rootfs/usr/local/bin/mt \
    && chown -R 65532:65532 /rootfs/app

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab AS runtime
COPY --from=go-builder /rootfs/ /
# 随附许可证：AGPL-3.0 全文，以及内嵌第三方组件的许可证原文。
COPY LICENSE THIRD_PARTY_NOTICES /usr/share/doc/maitu/

WORKDIR /app
USER nonroot:nonroot

ENV TZ=Asia/Shanghai \
    MT_DB=/app/data/mt.db \
    MT_LISTEN=0.0.0.0:8080
# 如通过 Caddy/Nginx 使用域名访问，可在运行时设置 MT_ALLOWED_HOSTS=research.example.com

EXPOSE 8080
VOLUME ["/app/data"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
    CMD ["/usr/local/bin/mt", "healthcheck"]

ENTRYPOINT ["/usr/local/bin/mt"]
CMD ["serve"]
