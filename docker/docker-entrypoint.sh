#!/bin/sh
# 容器入口：修正数据目录属主后，降权到非 root 运行。
#
# 为什么需要这一步：/data 通常是宿主目录 bind mount，属主是宿主的普通用户
# （比如 uid 1000），而容器内进程跑在 uid 10001。不修的话首启必然
# `mkdir /data/ocr-home: permission denied` —— 每个用户都会踩一次。
#
# 修完立刻 su-exec 降权：绝不让 OCR 读外部仓库、把代码发给 LLM 的这个进程
# 以 root 身份运行。
set -e

# 支持 `command: ["serve"]` 这种只写子命令的写法（compose 会覆盖镜像的 CMD，
# 于是 CMD 里的完整路径就丢了）。只改写已知子命令，其它一律原样执行。
case "${1:-}" in
    serve|worker|doctor|version|help)
        set -- /usr/local/bin/omnireview "$@"
        ;;
esac

if [ "$(id -u)" = "0" ]; then
    data_dir="${OMNIREVIEW_DATA_DIR:-/data}"
    mkdir -p "$data_dir" "${OMNIREVIEW_OCR_HOME:-$data_dir/ocr-home}"

    # 只在属主不对时才 chown，避免每次启动都递归遍历仓库缓存
    if [ "$(stat -c '%u' "$data_dir")" != "10001" ]; then
        chown -R 10001:10001 "$data_dir" 2>/dev/null || \
            echo "警告: 无法修正 $data_dir 的属主，进程可能无法写入" >&2
    fi

    exec su-exec 10001:10001 "$@"
fi

exec "$@"
