#!/bin/sh
# site_guard.sh —— SITE=all 批量门禁（docs/multisite_ops_design.md §5/§10：写动词禁止批量）。
#
# 为什么需要：Taskfile 的部署/签发类任务把 SITE 插值成 ops/sites/<SITE>/ 上下文。
# 若有人写 `task deploy:app SITE=all`，要么指向不存在的 ops/sites/all/（报错，尚可），
# 要么在脚本改版后静默回落到缺省 config/ 上下文——那会把版本推到错误的生产站点。
# 这里把「SITE=all 只允许只读动词」变成显式门禁：写动词一律拒绝并给出正确用法。
#
# 用法: site_guard.sh <任务名> [SITE]
#   SITE 不是 all        → 放行（单站或缺省 config/ 上下文，行为不变）
#   SITE=all + 只读批量动词 → 放行
#   SITE=all + 其它任务    → 报错 exit 1（不回落、不静默）
# 退出码：0 放行；1 拒绝；2 用法错误。
set -eu

TASK="${1:-}"
SITE="${2:-}"
if [ -z "$TASK" ]; then
    echo "用法: site_guard.sh <任务名> [SITE]" >&2
    exit 2
fi

# 归一化后再比较：SITE=ALL / All / 'all ' / ' all' 都必须被识别为批量并走门禁。
# 只做大小写敏感比较时，这些写法会 exit 0 放行写动词——下游 deploy_ssh.sh 虽有
# cert.yaml 缺失硬失败兜底，但报错会退化成通用信息，失去「写动词禁止批量」的指引。
SITE_NORM=$(printf '%s' "$SITE" | tr '[:upper:]' '[:lower:]' | sed -e 's/^[[:space:]]*//' -e 's/[[:space:]]*$//')

[ "$SITE_NORM" = "all" ] || exit 0

# 只读批量白名单：这些任务本身就是「全站点只读视图」或已实现逐站点只读批量。
BATCH_OK="ops:status license:due ops:backup:pull deploy:status deploy:verify ops:inspect"

for t in $BATCH_OK; do
    if [ "$TASK" = "$t" ]; then
        exit 0
    fi
done

{
    echo "错误: 任务 ${TASK} 不支持 SITE=all —— 写动词禁止批量（docs/multisite_ops_design.md §5/§10）。"
    echo "      SITE=all 仅限只读动词: ${BATCH_OK}"
    echo "      请显式指定站点: task ${TASK} SITE=<站点>"
    echo "      （不带 SITE 时作用于 config/ 单站上下文，不会静默回落到任何生产站点。）"
} >&2
exit 1
