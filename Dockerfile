# OmniReview —— 一个镜像，两个进程（serve / worker）。
#
# 镜像里只有静态二进制 + git + ocr：面板由 Node 阶段构建好、embed 进 Go 二进制，
# 运行期不需要 Node。升级 OCR 版本只改下面两个 ARG。
#
# 注意：本文件需要能拉 golang / node / alpine 三个基础镜像。
# 内网或 Docker Hub 不可达时改用 docker/Dockerfile.prebuilt（用仓库里已提交的面板产物）。

FROM node:22-alpine AS web
WORKDIR /web
ARG NPM_REGISTRY=https://registry.npmmirror.com
COPY web/package.json web/package-lock.json ./
RUN npm config set registry "$NPM_REGISTRY" && npm ci --no-audit --no-fund
COPY web/ ./
# vite 的 outDir 配成 ../internal/webui/dist，所以产物落在 /internal/webui/dist
RUN npm run build


FROM golang:1.27-alpine AS build
WORKDIR /src

# 国内构建默认走代理；海外可直接 --build-arg GOPROXY=https://proxy.golang.org,direct
ARG GOPROXY=https://goproxy.cn,direct
ENV GOPROXY=${GOPROXY} CGO_ENABLED=0

COPY go.mod go.sum ./
RUN go mod download

COPY . .
# 用 Node 阶段刚构建的面板覆盖仓库里已提交的产物，保证镜像与源码一致
COPY --from=web /internal/webui/dist ./internal/webui/dist
# 静态二进制：不依赖镜像里的 libc 版本
RUN go build -trimpath -ldflags="-s -w" -o /out/omnireview ./cmd/omnireview


FROM alpine:3.21

# git 是必需品（ocr 要读 git 历史），tini 负责把信号正确转给子进程
RUN apk add --no-cache git ca-certificates tzdata tini su-exec curl

# OpenCodeReview 的版本与校验和**固定在这里**。
# 为什么不用 npm：npm wrapper 会在后台自动更新，同一个 tag 的镜像今天能跑、
# 明天就可能换了行为。直接取官方的平台二进制并校验 sha256，镜像才是可复现的。
# 校验和来自 https://github.com/alibaba/open-code-review/releases/download/v<版本>/sha256sum.txt
ARG OCR_VERSION=1.14.12
ARG TARGETARCH=amd64
ARG OCR_SHA256_amd64=233f436d90f22e5e38e01a5dc62f61516f34285a887de696253ebdff3475731f
ARG OCR_SHA256_arm64=92859f19b18f1782062f5dd7f3f9969a193c6cb8b9e79ffac16e3a1c987007dc
RUN set -eux; \
    sha="${OCR_SHA256_amd64}"; \
    if [ "${TARGETARCH}" = "arm64" ]; then sha="${OCR_SHA256_arm64}"; fi; \
    curl -fsSL -o /usr/local/bin/ocr \
      "https://github.com/alibaba/open-code-review/releases/download/v${OCR_VERSION}/opencodereview-linux-${TARGETARCH}"; \
    echo "${sha}  /usr/local/bin/ocr" | sha256sum -c -; \
    chmod +x /usr/local/bin/ocr; \
    ocr --version

COPY --from=build /out/omnireview /usr/local/bin/omnireview

# 进程以非 root 运行：worker 会克隆并读取外部仓库、把代码发给 LLM，权限越小越好。
# 但 /data 常常是 bind mount（宿主属主不是 10001），所以由入口脚本先修属主再降权，
# 因此这里**不写 USER**。
RUN addgroup -g 10001 -S app && adduser -u 10001 -S app -G app \
    && mkdir -p /data && chown -R app:app /data

COPY docker/docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
RUN chmod +x /usr/local/bin/docker-entrypoint.sh

ENV OMNIREVIEW_DATA_DIR=/data \
    OMNIREVIEW_ADDR=0.0.0.0:7788 \
    OMNIREVIEW_OCR_BIN=/usr/local/bin/ocr \
    OMNIREVIEW_OCR_HOME=/data/ocr-home \
    TZ=Asia/Shanghai

VOLUME ["/data"]
EXPOSE 7788

# tini 作为 1 号进程：让我们发给容器的 SIGTERM 能传到 omnireview，
# 再经 cmd.Cancel 传到 ocr —— 这是「中断可续跑」这条链路的第一环。
ENTRYPOINT ["/sbin/tini", "--", "/usr/local/bin/docker-entrypoint.sh"]
CMD ["/usr/local/bin/omnireview", "serve"]
