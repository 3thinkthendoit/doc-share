"""doc-share 内置向量服务（sidecar）。

提供 OpenAI 兼容的 POST /v1/embeddings，供 doc-share 知识库 RAG 使用。
默认模型 BAAI/bge-small-zh-v1.5（中文，512 维，ONNX，CPU 推理 ~400MB 内存）。

环境变量：
  EMBED_HOST / EMBED_PORT   监听地址，默认 0.0.0.0:8000
  EMBED_MODEL               模型名，默认 BAAI/bge-small-zh-v1.5（须在 fastembed 支持列表内）
  EMBED_CACHE_DIR           模型缓存目录；镜像内预置为 /opt/models，未设置则用 fastembed 默认缓存
  EMBED_THREADS             ONNX 推理线程数；默认交给 onnxruntime
  EMBED_MAX_BATCH           单次请求最多文本条数，默认 64，下限 16（doc-share 按批 16 请求，设得更低会全部 400）
  EMBED_MAX_CONCURRENCY     同时推理的请求数，默认 2（CPU 上更多并发只会互相抢核）
  EMBED_API_KEY             可选；设置后要求 Authorization: Bearer <key>

运行：python server.py
"""

from __future__ import annotations

import asyncio
import base64
import hmac
import logging
import os
import time
from contextlib import asynccontextmanager
from typing import Any

import numpy as np
import uvicorn
from fastapi import FastAPI, HTTPException, Request
from fastapi.concurrency import run_in_threadpool
from fastapi.exceptions import RequestValidationError
from fastapi.responses import JSONResponse
from fastembed import TextEmbedding
from pydantic import BaseModel, field_validator

MODEL_NAME = os.environ.get("EMBED_MODEL", "BAAI/bge-small-zh-v1.5")
CACHE_DIR = os.environ.get("EMBED_CACHE_DIR") or None
THREADS = int(os.environ.get("EMBED_THREADS") or 0) or None
MAX_BATCH = max(16, int(os.environ.get("EMBED_MAX_BATCH", "64")))  # doc-share 固定按 16 条一批请求，低于 16 会让所有批次 400
MAX_CONCURRENCY = max(1, int(os.environ.get("EMBED_MAX_CONCURRENCY", "2")))
API_KEY = os.environ.get("EMBED_API_KEY", "").strip()
HOST = os.environ.get("EMBED_HOST", "0.0.0.0")
PORT = int(os.environ.get("EMBED_PORT", "8000"))

log = logging.getLogger("embed")
logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")


class _State:
    model: TextEmbedding | None = None
    dim: int = 0
    loaded_at: float = 0.0


state = _State()
sem = asyncio.Semaphore(MAX_CONCURRENCY)


def _openai_error(status: int, message: str, err_type: str = "invalid_request_error") -> JSONResponse:
    """与 OpenAI 一致的错误体，doc-share 侧按 error.message 透传。"""
    return JSONResponse({"error": {"message": message, "type": err_type, "code": None}}, status_code=status)


def load_model() -> None:
    """加载模型并探测维度。启动时同步执行；失败则进程退出（容器重启策略接管）。"""
    started = time.time()
    model = TextEmbedding(model_name=MODEL_NAME, cache_dir=CACHE_DIR, threads=THREADS)
    probe = next(iter(model.embed(["维度探测"])))
    state.model = model
    state.dim = int(np.asarray(probe).shape[0])
    state.loaded_at = time.time()
    log.info(
        "embed service ready: model=%s dim=%d threads=%s max_batch=%d max_concurrency=%d load_ms=%d",
        MODEL_NAME, state.dim, THREADS, MAX_BATCH, MAX_CONCURRENCY, int((time.time() - started) * 1000),
    )


@asynccontextmanager
async def lifespan(_: FastAPI):
    await run_in_threadpool(load_model)
    yield


app = FastAPI(title="doc-share embed", version="1.0.0", lifespan=lifespan, docs_url=None, redoc_url=None, openapi_url=None)


@app.exception_handler(RequestValidationError)
async def validation_handler(_: Request, exc: RequestValidationError) -> JSONResponse:
    # 参数校验失败按 OpenAI 惯例返回 400（FastAPI 默认 422），首条错误信息即原因
    first = exc.errors()[0] if exc.errors() else {}
    msg = first.get("msg", "invalid request")
    if first.get("type") == "missing":
        msg = "input is required"
    return _openai_error(400, msg)


@app.middleware("http")
async def auth_middleware(request: Request, call_next):  # type: ignore[no-untyped-def]
    if API_KEY and request.url.path.startswith("/v1/embeddings"):  # /v1/models 为公开的模型清单
        auth = request.headers.get("Authorization", "").encode()
        if not hmac.compare_digest(auth, f"Bearer {API_KEY}".encode()):
            return _openai_error(401, "Invalid API key", "authentication_error")
    return await call_next(request)


class EmbeddingRequest(BaseModel):
    input: str | list[str]
    model: str | None = None
    encoding_format: str | None = "float"
    dimensions: int | None = None
    user: str | None = None

    @field_validator("input")
    @classmethod
    def _check_input(cls, v: str | list[str]) -> str | list[str]:
        if isinstance(v, str):
            if not v.strip():
                raise ValueError("input must not be empty")
            return v
        if not v:
            raise ValueError("input must not be an empty array")
        if len(v) > MAX_BATCH:
            raise ValueError(f"input must contain at most {MAX_BATCH} items")
        for item in v:
            if not isinstance(item, str):
                raise ValueError("input items must be strings (token-id arrays are not supported)")
        return v

    @field_validator("encoding_format")
    @classmethod
    def _check_format(cls, v: str | None) -> str:
        v = v or "float"
        if v not in ("float", "base64"):
            raise ValueError("encoding_format must be 'float' or 'base64'")
        return v

    @field_validator("dimensions")
    @classmethod
    def _check_dims(cls, v: int | None) -> int | None:
        if v is not None and state.dim and v != state.dim:
            # bge 非 Matryoshka 模型，不能截断；静默忽略会导致与 pgvector 列维度不一致
            raise ValueError(f"this model outputs {state.dim} dimensions; truncation is not supported")
        return v


def _embed(texts: list[str]) -> list[np.ndarray]:
    assert state.model is not None
    # 空串交给分词器会得到 [CLS][SEP]，与「空内容」语义不符；用单空格占位保持维度一致
    safe = [t if t.strip() else " " for t in texts]
    vecs = list(state.model.embed(safe, batch_size=MAX_BATCH))
    out: list[np.ndarray] = []
    for v in vecs:
        arr = np.asarray(v, dtype=np.float32).reshape(-1)
        norm = float(np.linalg.norm(arr))
        out.append(arr / norm if norm > 0 else arr)  # doc-share 用余弦距离，统一归一化
    return out


def _encode(arr: np.ndarray, fmt: str) -> list[float] | str:
    if fmt == "base64":
        return base64.b64encode(arr.astype(np.float32).tobytes()).decode("ascii")
    return arr.tolist()


def _estimate_tokens(texts: list[str]) -> int:
    # fastembed 不回传 token 数；中文约 1 字 ≈ 1 token，英文约 4 字符 ≈ 1 token，取上界估算
    return sum(max(1, len(t)) for t in texts)


@app.get("/healthz")
async def health() -> dict[str, Any]:
    return {
        "status": "ok",
        "model": MODEL_NAME,
        "dim": state.dim,
        "loaded_at": state.loaded_at,
    }


@app.get("/v1/models")
async def models() -> dict[str, Any]:
    return {
        "object": "list",
        "data": [{"id": MODEL_NAME, "object": "model", "created": int(state.loaded_at), "owned_by": "doc-share-embed"}],
    }


@app.post("/v1/embeddings")
async def embeddings(req: EmbeddingRequest) -> dict[str, Any]:
    texts = [req.input] if isinstance(req.input, str) else req.input
    if state.model is None:  # 防御：lifespan 失败时不应到达此处
        raise HTTPException(status_code=503, detail="model not loaded")
    if req.model and req.model != MODEL_NAME:
        # 本服务只加载一个模型；静默忽略 model 名会让控制台填错模型时「看起来能用」，
        # 且 doc-share 会把错误模型名记进 doc_chunks.embedding_model，导致后续切换时误判需要全量重建
        return _openai_error(400, f"model '{req.model}' is not served here; this embed service serves '{MODEL_NAME}'",
                             "invalid_request_error")
    try:
        async with sem:  # CPU 上并发推理只会互相抢核；排队而非拒绝
            vecs = await run_in_threadpool(_embed, texts)
    except Exception as exc:  # 推理异常 → 502，调用方（doc-share worker）会退避重试
        log.exception("embed failed: %s", exc)
        return _openai_error(502, "embedding failed", "server_error")
    if len(vecs) != len(texts):  # 顺序与数量必须与输入一致（doc-share 依赖 index 回排）
        return _openai_error(502, "embedding count mismatch", "server_error")
    data = [
        {"object": "embedding", "index": i, "embedding": _encode(v, req.encoding_format or "float")}
        for i, v in enumerate(vecs)
    ]
    tokens = _estimate_tokens(texts)
    return {
        "object": "list",
        "data": data,
        "model": MODEL_NAME,
        "usage": {"prompt_tokens": tokens, "total_tokens": tokens},
    }


if __name__ == "__main__":
    # 多 worker 共享同一份模型权重；CPU 上 1 个进程 + 有限并发已足够（参考 README 数据）
    uvicorn.run(app, host=HOST, port=PORT, workers=1, log_level="info")
