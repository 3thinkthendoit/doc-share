# doc-share 内置向量服务（sidecar）：OpenAI 兼容 /v1/embeddings，fastembed + bge-small-zh（ONNX，CPU）
#
#   docker build -t doc-share-embed deploy/embed
#   docker run -p 8000:8000 -e EMBED_API_KEY=secret doc-share-embed
#
# 模型在构建期预下载到 /opt/models，运行时无需访问 HuggingFace。
# 可选构建参数：
#   EMBED_MODEL   模型名（默认 BAAI/bge-small-zh-v1.5，需在 fastembed 支持列表内）
#   HF_ENDPOINT   模型下载镜像（默认 hf-mirror.com，国内直连）

FROM python:3.12-slim AS build
ARG EMBED_MODEL=BAAI/bge-small-zh-v1.5
ARG HF_ENDPOINT=https://hf-mirror.com
ENV EMBED_MODEL=${EMBED_MODEL} \
    EMBED_CACHE_DIR=/opt/models \
    HF_ENDPOINT=${HF_ENDPOINT} \
    HF_HUB_DISABLE_TELEMETRY=1 \
    PIP_NO_CACHE_DIR=1 \
    PYTHONDONTWRITEBYTECODE=1
WORKDIR /app
COPY requirements.txt ./
RUN pip install -r requirements.txt
COPY preload.py ./
RUN python preload.py

FROM python:3.12-slim
ENV EMBED_MODEL=${EMBED_MODEL} \
    EMBED_CACHE_DIR=/opt/models \
    HF_HUB_OFFLINE=1 \
    PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    OMP_NUM_THREADS=4
RUN groupadd -r app && useradd -r -g app -d /app -s /sbin/nologin app
WORKDIR /app
COPY --from=build /usr/local/lib/python3.12/site-packages /usr/local/lib/python3.12/site-packages
COPY --from=build /usr/local/bin /usr/local/bin
COPY --from=build --chown=app:app /opt/models /opt/models
COPY server.py ./
USER app
EXPOSE 8000
HEALTHCHECK --interval=30s --timeout=5s --start-period=120s --retries=3 \
  CMD python -c "import urllib.request,sys; sys.exit(0 if urllib.request.urlopen('http://127.0.0.1:8000/healthz', timeout=4).status==200 else 1)"
CMD ["python", "server.py"]
