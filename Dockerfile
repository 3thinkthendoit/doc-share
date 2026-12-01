# DocShare all-in-one 镜像：应用 + 内置向量服务（fastembed + bge-small-zh，ONNX/CPU）
# 同一容器内运行 /app/main（8080）与 /app/embed/server.py（127.0.0.1:8000），
# 语义检索（RAG）开箱即用，无需另配 embedding 服务；仍需 PostgreSQL（pgvector + zhparser）。
#
#   docker build -t doc-share .
#   docker run -e DOC_SHARE_SESSION_SECRET=... -e DOC_SHARE_DB_DRIVER=postgres -e DOC_SHARE_DB_DSN=... -p 8080:8080 doc-share
#
# 不需要内置向量服务 / 想用独立 sidecar 时：
#   精简镜像：docker build -f Dockerfile.slim -t doc-share:slim .
#   独立 sidecar：docker build -t doc-share-embed deploy/embed（或 docker compose --profile split）
#   设 DOC_SHARE_EMBED_INTERNAL=0 可关闭容器内的向量进程，并把 DOC_SHARE_EMBED_BASE_URL 指向外部服务。
#
# 可选构建参数：
#   EMBED_MODEL   向量模型名（默认 BAAI/bge-small-zh-v1.5，需在 fastembed 支持列表内）
#   HF_ENDPOINT   模型下载镜像（默认 hf-mirror.com）
ARG EMBED_MODEL=BAAI/bge-small-zh-v1.5
ARG HF_ENDPOINT=https://hf-mirror.com

# ---- build stage 1：容器内从源码编译，无需本地预编译 ----
FROM golang:1.26-alpine AS builder

ENV GOPROXY=https://goproxy.cn,direct
WORKDIR /build

# 先拷贝依赖清单，利用构建缓存
COPY go.mod go.sum ./
RUN go mod download

# 拷贝源码并编译（web/ 模板与静态资源由 go:embed 编入二进制，纯 Go 依赖可关闭 CGO 静态编译）
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-w -s" -o main .

# ---- build stage 2：Python 依赖 + 预下载向量模型（运行时无需访问 HuggingFace）----
FROM python:3.12-slim AS embed-builder
ARG EMBED_MODEL
ARG HF_ENDPOINT
ENV EMBED_MODEL=${EMBED_MODEL} \
    EMBED_CACHE_DIR=/opt/models \
    HF_ENDPOINT=${HF_ENDPOINT} \
    HF_HUB_DISABLE_TELEMETRY=1 \
    PIP_NO_CACHE_DIR=1 \
    PYTHONDONTWRITEBYTECODE=1
WORKDIR /embed
COPY deploy/embed/requirements.txt ./
RUN pip install -r requirements.txt
COPY deploy/embed/preload.py ./
RUN python preload.py

# ---- runtime stage ----
# 与 embed-builder 同为 Debian slim（glibc），保证 onnxruntime 等 wheel 可直接复用。
FROM python:3.12-slim
ARG EMBED_MODEL

# ca-certificates：外链图片/HTTPS 必需；tzdata：日志时间用东八区。
# Chromium：HTML→PDF（复杂 CSS/彩图）；镜像体积会明显增大。
# Noto Sans SC（fontsource 简体子集）：Markdown PDF / Chromium 中文渲染 / 应急 htmlpdf。
# 应急：DOC_SHARE_HTML_PDF_LEGACY=1 才允许无 Chrome 时回退纯 Go htmlpdf（会叠字）。
ARG NOTO_SC_VER=5.2.5
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates tzdata wget chromium fontconfig \
    && mkdir -p /usr/share/fonts/noto-sc \
    && (wget -q -O /usr/share/fonts/noto-sc/NotoSansSC-Regular.ttf \
          "https://cdn.jsdelivr.net/fontsource/fonts/noto-sans-sc@${NOTO_SC_VER}/chinese-simplified-400-normal.ttf" \
        || wget -q -O /usr/share/fonts/noto-sc/NotoSansSC-Regular.ttf \
          "https://raw.githubusercontent.com/jsntn/webfonts/master/NotoSansSC-Regular.ttf") \
    && (wget -q -O /usr/share/fonts/noto-sc/NotoSansSC-Bold.ttf \
          "https://cdn.jsdelivr.net/fontsource/fonts/noto-sans-sc@${NOTO_SC_VER}/chinese-simplified-700-normal.ttf" \
        || cp /usr/share/fonts/noto-sc/NotoSansSC-Regular.ttf /usr/share/fonts/noto-sc/NotoSansSC-Bold.ttf) \
    && test -s /usr/share/fonts/noto-sc/NotoSansSC-Regular.ttf \
    && test -s /usr/share/fonts/noto-sc/NotoSansSC-Bold.ttf \
    && fc-cache -f \
    && CHROME="$(command -v chromium || command -v chromium-browser)" \
    && test -n "$CHROME" && test -x "$CHROME" \
    && ln -sf "$CHROME" /usr/bin/doc-share-chrome \
    && printf '%s\n' '<!DOCTYPE html><html><head><meta charset="utf-8"><title>smoke</title></head><body><p>ok</p></body></html>' > /tmp/chrome-smoke.html \
    && /usr/bin/doc-share-chrome --headless=new --no-sandbox --disable-gpu --disable-dev-shm-usage \
         --print-to-pdf=/tmp/chrome-smoke.pdf "file:///tmp/chrome-smoke.html" \
    && test -s /tmp/chrome-smoke.pdf \
    && rm -f /tmp/chrome-smoke.html /tmp/chrome-smoke.pdf \
    && apt-get purge -y wget \
    && apt-get autoremove -y \
    && rm -rf /var/lib/apt/lists/*
ENV TZ=Asia/Shanghai
ENV DOC_SHARE_FONT_DIR=/usr/share/fonts/noto-sc
ENV DOC_SHARE_CHROME_PATH=/usr/bin/doc-share-chrome

WORKDIR /app
COPY --from=builder /build/main /app/main

# 内置向量服务：Python 依赖、预下载模型与适配器
COPY --from=embed-builder /usr/local/lib/python3.12/site-packages /usr/local/lib/python3.12/site-packages
COPY --from=embed-builder /opt/models /opt/models
COPY deploy/embed/server.py /app/embed/server.py
COPY deploy/entrypoint.sh /app/entrypoint.sh
RUN chmod +x /app/entrypoint.sh

# 配置文件：仓库里的 config.yaml 全部为 ${VAR:-默认值} 占位符形式，不含真实密钥，
# 运行时通过环境变量注入（见下方变量说明）。
# 注意：若以后把真实密码写进 config.yaml，务必同步加入 .dockerignore 并改用挂载配置
COPY config.yaml /etc/doc-share/config.yaml

# 上传文件（图片/Logo）目录：建议挂卷持久化，容器重建不丢数据
RUN mkdir -p /app/uploads
ENV DOC_SHARE_UPLOAD_DIR=/app/uploads
VOLUME ["/app/uploads"]

# 内置向量服务：doc-share 通过 DOC_SHARE_EMBED_* 兜底配置指向容器内 8000 端口。
#   DOC_SHARE_EMBED_INTERNAL=0 关闭容器内向量进程（改用外部 / 独立 sidecar）
#   DOC_SHARE_EMBED_MODEL=    （空）关闭 RAG 兜底且不启动向量进程，仅控制台配置后启用
#   EMBED_API_KEY             可选，容器内回环访问默认无需鉴权
ENV EMBED_HOST=127.0.0.1 \
    EMBED_PORT=8000 \
    EMBED_MODEL=${EMBED_MODEL} \
    EMBED_CACHE_DIR=/opt/models \
    HF_HUB_OFFLINE=1 \
    PYTHONUNBUFFERED=1 \
    PYTHONDONTWRITEBYTECODE=1 \
    OMP_NUM_THREADS=4 \
    DOC_SHARE_EMBED_INTERNAL=1 \
    DOC_SHARE_EMBED_BASE_URL=http://127.0.0.1:8000/v1 \
    DOC_SHARE_EMBED_MODEL=${EMBED_MODEL}

EXPOSE 8080

# 健康检查：内置向量服务启用时探测 8000；关闭（DOC_SHARE_EMBED_INTERNAL=0 或 DOC_SHARE_EMBED_MODEL 为空）时直接通过，
# 否则 split / 外部向量服务部署下容器会被永久标记 unhealthy。
HEALTHCHECK --interval=30s --timeout=5s --start-period=120s --retries=3 \
  CMD ["CMD-SHELL", "if [ \"${DOC_SHARE_EMBED_INTERNAL:-1}\" = 1 ] && [ -n \"${DOC_SHARE_EMBED_MODEL:-}\" ]; then python -c \"import urllib.request,sys; sys.exit(0 if urllib.request.urlopen('http://127.0.0.1:8000/healthz', timeout=4).status==200 else 1)\"; else exit 0; fi"]

# 日志：两个进程都只写 stdout，用 docker logs -f <容器> 查看；
# 勿再挂文件日志卷。连库卡住时会先看到 "[boot] 连接数据库…"，便于区分「没日志」和「卡在数据库」。
#
# 必需环境变量（config.yaml 中 session_secret 为裸 ${VAR} 占位，未设置会拒绝启动）：
#   DOC_SHARE_SESSION_SECRET      —— 随机长字符串（>=32 位），生产必填
#   DOC_SHARE_DB_DRIVER + DOC_SHARE_DB_DSN —— postgres（RAG 必需）或 mysql DSN
# 可选：
#   DOC_SHARE_PORT                —— 监听端口（默认 :8080）
#   DOC_SHARE_ADMIN_USER/_PASSWORD —— 首次启动创建的默认管理员
#   DOC_SHARE_DEV                 —— 前端热载，生产保持 false
#   DOC_SHARE_FONT_DIR            —— PDF 导出中文字体目录（镜像默认已含 Noto Sans SC）
#   DOC_SHARE_CHROME_PATH         —— HTML→PDF 用 Chromium 路径（镜像默认 /usr/bin/doc-share-chrome）
#   DOC_SHARE_HTML_PDF_LEGACY     —— 1/true 时无 Chrome 才回退 htmlpdf（排版差，仅应急）
#   DOC_SHARE_DB_LOG              —— true 时输出 GORM SQL（默认关闭）
#   DOC_SHARE_EMBED_INTERNAL      —— 0 时不在容器内启动向量进程（见上方说明）
ENTRYPOINT ["/app/entrypoint.sh"]
CMD ["-config", "/etc/doc-share/config.yaml"]
