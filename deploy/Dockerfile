# syntax=docker/dockerfile:1

# ---------- 构建阶段 ----------
# 使用构建机原生平台，通过 TARGETOS/TARGETARCH 交叉编译目标架构二进制，避免多架构 QEMU 编译过慢。
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build

ARG TARGETOS=linux
ARG TARGETARCH=amd64

WORKDIR /src

# 先复制依赖清单以充分利用构建缓存
COPY go.mod go.sum ./
RUN go mod download

# 复制源码并静态编译 IM 服务与迁移工具
COPY . .
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w" -o /out/im ./cmd/im \
    && CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w" -o /out/im-migrate ./cmd/im-migrate

# ---------- 运行阶段 ----------
FROM alpine:3.22

# 升级基础镜像安全补丁，并安装 CA 证书与 tzdata
RUN apk upgrade --no-cache \
    && apk add --no-cache ca-certificates tzdata \
    && addgroup -S im \
    && adduser -S -G im -h /app im

WORKDIR /app

COPY --from=build /out/im /usr/local/bin/im
COPY --from=build /out/im-migrate /usr/local/bin/im-migrate
# 内置一份默认配置，运行时由 docker-compose 的环境变量覆盖
COPY config/im.example.yaml /etc/im/im.yaml

USER im

EXPOSE 8081

ENTRYPOINT ["/usr/local/bin/im"]
CMD ["-config", "/etc/im/im.yaml"]
