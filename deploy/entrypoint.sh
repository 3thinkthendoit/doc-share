#!/bin/sh
# all-in-one 容器入口：后台运行内置向量服务，再 exec 应用进程（作为 PID 1 接管信号）。
#
#   DOC_SHARE_EMBED_INTERNAL=0   不启动容器内向量进程（改用外部 / 独立 sidecar）
#   DOC_SHARE_EMBED_MODEL=       （空）关闭部署级兜底，同样不启动向量进程（仅控制台配置后启用 RAG）
#
# 向量服务若异常退出会在 5 秒后重启。模型加载约 1–3 秒，应用侧 RAG 在首次就绪前按 15s 起退避重试，
# 无需在此等待就绪。
set -eu

if [ "${DOC_SHARE_EMBED_INTERNAL:-1}" = "1" ] && [ -n "${DOC_SHARE_EMBED_MODEL:-}" ]; then
  (
    while true; do
      python /app/embed/server.py || echo "[entrypoint] embed service exited (code $?), restarting in 5s" >&2
      sleep 5
    done
  ) &
else
  echo "[entrypoint] built-in embed service disabled (DOC_SHARE_EMBED_INTERNAL=${DOC_SHARE_EMBED_INTERNAL:-1}, DOC_SHARE_EMBED_MODEL='${DOC_SHARE_EMBED_MODEL:-}')" >&2
fi

exec /app/main "$@"
