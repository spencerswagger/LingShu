#!/bin/bash
# magpie 升级契约冒烟（2026-12-15 实测 0.1.6525）
#
# 用途：升 magpie 镜像前后跑一遍，验证灵枢依赖的接触面没被上游破坏：
#   1) 镜像能起来且 healthy（我们的 entrypoint + 卷里的页面口令）
#   2) magpie-secret-init（gateway-key CLI）能自举网关密钥
#   3) magpie-init 用真实 /v1/models 验密钥通过
#   4) 页面无口令 401；带口令 303 + cookie 名 magpie_web_<页面端口>（nginx map 依赖）
#   5) 带 cookie 能读到页面 HTML（200）
#   6) /api/groups（拓扑源）200
#   7) /v1/models（网关密钥）200，形状含 data
#   8) 账本 cursor feed 200，形状含 rows / next_cursor
#   9) 账本 offset 模式 200，形状含 rows / period
#  10) 客户端上报（reported）行能在 feed 里看到（灵枢账本会按 origin 过滤掉它）
#
# 用法（仓库根目录，有 Docker 的机器/CI）：
#   bash backend/scripts/acceptance/magpie-upgrade/run.sh
#
# 可选环境变量：
#   MAGPIE_IMAGE     覆盖镜像 tag（默认取 docker-compose.yml 钉的版本）
#   MAGPIE_GW_PORT   网关发布端口（默认 3425）
#   MAGPIE_UI_PORT   管理面发布端口（默认 3430）
#   MAGPIE_UI_BIND   管理面绑定地址（默认 127.0.0.1，避免把测试实例暴露出去）
#   MAGPIE_GW_BIND   网关绑定地址（默认 127.0.0.1）
set -u

GW_PORT=${MAGPIE_GW_PORT:-3425}
UI_PORT=${MAGPIE_UI_PORT:-3430}
UI_BASE="http://127.0.0.1:${UI_PORT}"
GW_BASE="http://127.0.0.1:${GW_PORT}"
export MAGPIE_UI_BIND=${MAGPIE_UI_BIND:-127.0.0.1}
export MAGPIE_GW_BIND=${MAGPIE_GW_BIND:-127.0.0.1}

fail=0
pass() { printf '  PASS %-52s %s\n' "$1" "${2:-}"; }
bad()  { printf '  FAIL %-52s %s\n' "$1" "$2"; fail=1; }

command -v docker >/dev/null 2>&1 || { echo "需要 docker"; exit 2; }
docker compose version >/dev/null 2>&1 || { echo "需要 docker compose v2"; exit 2; }
[ -f docker-compose.yml ] || { echo "请在仓库根目录运行（找不到 docker-compose.yml）"; exit 2; }

echo "== 启动 magpie（${MAGPIE_IMAGE:-compose 默认}）"
docker compose up -d magpie >/dev/null || { echo "up magpie 失败"; exit 1; }

echo "== 等 healthy"
cid=$(docker compose ps -q magpie)
ok=0
for _ in $(seq 1 60); do
  st=$(docker inspect -f '{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}' "$cid" 2>/dev/null || echo unknown)
  [ "$st" = "healthy" ] && { ok=1; break; }
  sleep 2
done
if [ "$ok" = 1 ]; then pass "magpie healthy" "image=$(docker inspect -f '{{.Config.Image}}' "$cid")"
else bad "magpie healthy" "state=$st（看 docker compose logs magpie）"; fi

echo "== magpie-init 实测 /v1/models"
if docker compose run --rm magpie-init >/tmp/magpie-upgrade-init.log 2>&1; then
  pass "magpie-init 密钥校验" "$(grep -o '\[magpie-init\].*' /tmp/magpie-upgrade-init.log | tail -1)"
else
  bad "magpie-init 密钥校验" "见 /tmp/magpie-upgrade-init.log"
fi

webkey=$(docker compose run --rm --no-deps -T --entrypoint cat magpie-secret-init /secret/admin_web_key 2>/dev/null | tr -d '\r\n')
adminkey=$(docker compose run --rm --no-deps -T --entrypoint cat magpie-secret-init /secret/admin_key 2>/dev/null | tr -d '\r\n')
if [ "${#webkey}" -ge 16 ] && [ -n "$adminkey" ]; then
  pass "共享卷密钥" "web_key_len=${#webkey} admin_prefix=${adminkey:0:14}…"
else
  bad "共享卷密钥" "web_key_len=${#webkey} admin_len=${#adminkey}"
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

echo "== 页面口令 / cookie"
code=$(curl -s -o /dev/null -w '%{http_code}' "$UI_BASE/")
[ "$code" = 401 ] && pass "页面无口令 → 401" || bad "页面无口令 → 401" "实际 $code"

curl -s -D "$tmp/hdr" -o /dev/null -c "$tmp/cj" "$UI_BASE/?k=$webkey"
code=$(awk 'NR==1{print $2}' "$tmp/hdr")
cookie=$(grep -io "set-cookie: *magpie_web_${UI_PORT}" "$tmp/hdr" | head -1 | awk '{print $2}' | tr -d '\r')
if [ "$code" = 303 ] || [ "$code" = 302 ] || [ "$code" = 200 ]; then pass "页面带口令 → ${code}"; else bad "页面带口令" "实际 $code"; fi
if [ -n "$cookie" ]; then pass "cookie 名" "$cookie（nginx map 依赖）"; else bad "cookie 名" "未见 magpie_web_${UI_PORT}（看 $tmp/hdr）"; fi

code=$(curl -s -b "$tmp/cj" -o "$tmp/page.html" -w '%{http_code}' "$UI_BASE/")
if [ "$code" = 200 ] && [ -s "$tmp/page.html" ]; then pass "带 cookie 打开页面" "200 ($(wc -c <"$tmp/page.html") B)"; else bad "带 cookie 打开页面" "实际 $code"; fi

echo "== 拓扑源 /api/groups"
code=$(curl -s -b "$tmp/cj" -o "$tmp/groups.json" -w '%{http_code}' "$UI_BASE/api/groups")
if [ "$code" = 200 ] && grep -q '"groups"' "$tmp/groups.json"; then pass "/api/groups" "200，含 groups"; else bad "/api/groups" "code=$code body=$(head -c 120 "$tmp/groups.json")"; fi

echo "== 网关 /v1/models"
code=$(curl -s -H "Authorization: Bearer $adminkey" -o "$tmp/models.json" -w '%{http_code}' "$GW_BASE/v1/models")
if [ "$code" = 200 ] && grep -q '"data"' "$tmp/models.json"; then pass "/v1/models" "200，含 data"; else bad "/v1/models" "code=$code body=$(head -c 120 "$tmp/models.json")"; fi

echo "== 账本 cursor feed"
code=$(curl -s -H "Authorization: Bearer $adminkey" -o "$tmp/feed.json" -w '%{http_code}' "$GW_BASE/v1/magpie/usage/requests?cursor=start&limit=5")
if [ "$code" = 200 ] && grep -q '"rows"' "$tmp/feed.json" && grep -q '"next_cursor"' "$tmp/feed.json"; then
  pass "usage/requests?cursor=" "200，含 rows/next_cursor"
else
  bad "usage/requests?cursor=" "code=$code body=$(head -c 160 "$tmp/feed.json")"
fi

echo "== 账本 offset 模式"
code=$(curl -s -H "Authorization: Bearer $adminkey" -o "$tmp/ledger.json" -w '%{http_code}' "$GW_BASE/v1/magpie/usage/requests?period=today&limit=5")
if [ "$code" = 200 ] && grep -q '"rows"' "$tmp/ledger.json" && grep -q '"period"' "$tmp/ledger.json"; then
  pass "usage/requests?period=" "200，含 rows/period"
else
  bad "usage/requests?period=" "code=$code body=$(head -c 160 "$tmp/ledger.json")"
fi

echo "== 客户端上报（reported）行"
rid="req_lingshu_upgrade_$(date +%s)"
body="[{\"t\":\"$(date -u +%Y-%m-%dT%H:%M:%SZ)\",\"agent\":\"lingshu-smoke\",\"provider\":\"anthropic\",\"model\":\"claude-sonnet-4-6\",\"in\":1200,\"out\":340,\"cache_read\":9000,\"cache_write\":100,\"status\":200,\"rid\":\"$rid\"}]"
code=$(curl -s -X POST -H "Authorization: Bearer $adminkey" -H 'Content-Type: application/json' \
  -o "$tmp/post.json" -w '%{http_code}' --data "$body" "$GW_BASE/v1/magpie/usage/requests")
# 上报行进 feed 有短暂延迟（磁盘索引异步刷新），最多等 15s
found=0
for _ in $(seq 1 15); do
  curl -s -H "Authorization: Bearer $adminkey" -o "$tmp/feed2.json" "$GW_BASE/v1/magpie/usage/requests?cursor=start&limit=200"
  if grep -q "\"rid\":\"$rid\"" "$tmp/feed2.json" && grep -q '"origin":"reported"' "$tmp/feed2.json"; then
    found=1; break
  fi
  sleep 1
done
if [ "$code" = 200 ] && [ "$found" = 1 ]; then
  pass "reported 行可写入且带 origin=reported" "（灵枢账本按 origin 过滤，不把它算进对账）"
else
  bad "reported 行" "post=$code $(head -c 160 "$tmp/post.json")"
fi

echo
if [ "$fail" = 0 ]; then echo "冒烟结论：PASS"; else echo "冒烟结论：FAIL"; fi
echo "（容器与卷保留；清理：docker compose down -v）"
exit "$fail"
