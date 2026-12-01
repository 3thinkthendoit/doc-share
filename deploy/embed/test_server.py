"""sidecar 接口契约测试：不加载真实模型，用假 embedder 验证 OpenAI 兼容格式与边界。

运行：pytest deploy/embed -q    （需 fastapi/httpx/pytest，无需 fastembed 模型下载）
"""

from __future__ import annotations

import importlib
import sys
from pathlib import Path

import numpy as np
import pytest
from fastapi.testclient import TestClient


class _FakeModel:
    """按文本哈希生成稳定的 4 维向量，便于断言顺序与归一化。"""

    def embed(self, documents, batch_size=256, parallel=None):  # noqa: D401
        for d in documents:
            seed = sum(ord(c) for c in d) % 97 + 1
            yield np.array([seed, seed * 2, seed * 3, seed * 4], dtype=np.float32)


@pytest.fixture()
def client(monkeypatch):
    monkeypatch.setenv("EMBED_MODEL", "fake/model")
    monkeypatch.setenv("EMBED_API_KEY", "secret")
    sys.modules.pop("server", None)
    server = importlib.import_module("server")
    monkeypatch.setattr(server, "load_model", lambda: None)  # 不下载真实模型
    server.state.model = _FakeModel()
    server.state.dim = 4
    server.state.loaded_at = 1.0
    with TestClient(server.app) as c:
        c.server = server  # type: ignore[attr-defined]
        yield c


def test_health_and_models(client):
    r = client.get("/healthz")
    assert r.status_code == 200 and r.json()["dim"] == 4
    r = client.get("/v1/models")
    assert r.status_code == 200 and r.json()["data"][0]["id"] == "fake/model"


def test_requires_api_key(client):
    r = client.post("/v1/embeddings", json={"input": "x"})
    assert r.status_code == 401
    assert r.json()["error"]["type"] == "authentication_error"


def test_single_string_input(client):
    r = client.post("/v1/embeddings", json={"input": "hello", "model": "fake/model"},
                    headers={"Authorization": "Bearer secret"})
    assert r.status_code == 200
    body = r.json()
    assert body["object"] == "list" and body["model"] == "fake/model"
    assert len(body["data"]) == 1 and body["data"][0]["index"] == 0
    vec = body["data"][0]["embedding"]
    assert len(vec) == 4
    assert pytest.approx(sum(v * v for v in vec), abs=1e-5) == 1.0  # L2 归一化（余弦距离）


def test_model_mismatch_rejected(client):
    """只加载一个模型：model 名不匹配必须 400 并指出实际模型，不能静默忽略（doc-share 会把错名记进 doc_chunks）"""
    r = client.post("/v1/embeddings", json={"input": "x", "model": "text-embedding-3-small"},
                    headers={"Authorization": "Bearer secret"})
    assert r.status_code == 400
    err = r.json()["error"]
    assert err["type"] == "invalid_request_error"
    assert "text-embedding-3-small" in err["message"] and "fake/model" in err["message"]
    # 省略 model 仍可用
    r = client.post("/v1/embeddings", json={"input": "x"}, headers={"Authorization": "Bearer secret"})
    assert r.status_code == 200 and r.json()["model"] == "fake/model"


def test_max_batch_floor_is_16(monkeypatch):
    """doc-share 固定按 16 条一批请求：EMBED_MAX_BATCH 设得更低时钳到 16，而不是让所有批次 400"""
    monkeypatch.setenv("EMBED_MODEL", "fake/model")
    monkeypatch.setenv("EMBED_MAX_BATCH", "4")
    sys.modules.pop("server", None)
    server = importlib.import_module("server")
    assert server.MAX_BATCH == 16


def test_batch_preserves_order(client):
    texts = ["alpha", "beta", "gamma"]
    r = client.post("/v1/embeddings", json={"input": texts}, headers={"Authorization": "Bearer secret"})
    assert r.status_code == 200
    data = r.json()["data"]
    assert [d["index"] for d in data] == [0, 1, 2]
    singles = [client.post("/v1/embeddings", json={"input": t}, headers={"Authorization": "Bearer secret"})
               .json()["data"][0]["embedding"] for t in texts]
    assert [d["embedding"] for d in data] == singles


def test_empty_string_keeps_dimension(client):
    r = client.post("/v1/embeddings", json={"input": ["", "ok"]}, headers={"Authorization": "Bearer secret"})
    assert r.status_code == 200 and all(len(d["embedding"]) == 4 for d in r.json()["data"])


def test_base64_encoding(client):
    import base64
    r = client.post("/v1/embeddings", json={"input": "x", "encoding_format": "base64"},
                    headers={"Authorization": "Bearer secret"})
    assert r.status_code == 200
    raw = base64.b64decode(r.json()["data"][0]["embedding"])
    assert len(raw) == 4 * 4


@pytest.mark.parametrize("payload", [
    {},
    {"input": ""},
    {"input": []},
    {"input": [["a"], "b"]},
    {"input": [1, 2, 3]},
    {"input": "x", "encoding_format": "hex"},
    {"input": "x", "dimensions": 999},
])
def test_invalid_requests_return_400_openai_format(client, payload):
    r = client.post("/v1/embeddings", json=payload, headers={"Authorization": "Bearer secret"})
    assert r.status_code == 400, r.text
    assert "message" in r.json()["error"]


def test_dimensions_matching_model_is_accepted(client):
    r = client.post("/v1/embeddings", json={"input": "x", "dimensions": 4},
                    headers={"Authorization": "Bearer secret"})
    assert r.status_code == 200


def test_inference_error_becomes_502(client):
    server = client.server
    monkey_fail = RuntimeError("onnx down")

    def _fail(_texts):
        raise monkey_fail
    original = server._embed
    server._embed = _fail
    try:
        r = client.post("/v1/embeddings", json={"input": "x"}, headers={"Authorization": "Bearer secret"})
    finally:
        server._embed = original
    assert r.status_code == 502 and r.json()["error"]["type"] == "server_error"


def test_requirements_pins_fastembed():
    req = (Path(__file__).parent / "requirements.txt").read_text(encoding="utf-8")
    assert "fastembed~=" in req
