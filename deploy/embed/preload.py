"""镜像构建阶段预下载模型到 EMBED_CACHE_DIR，运行时无需访问 HuggingFace。

用法：python preload.py   （需已设置 EMBED_MODEL / EMBED_CACHE_DIR）
"""

import os

from fastembed import TextEmbedding

model_name = os.environ.get("EMBED_MODEL", "BAAI/bge-small-zh-v1.5")
cache_dir = os.environ["EMBED_CACHE_DIR"]

model = TextEmbedding(model_name=model_name, cache_dir=cache_dir)
vec = next(iter(model.embed(["warmup"])))
print(f"preloaded {model_name}: dim={len(vec)} cache={cache_dir}")
