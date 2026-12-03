---
design_type: feature
created_at: 2026-11-30
---

# magpie `/mcp` 端点同源暴露设计（2026-11-30）

## Intent Contract

```
intent: 把 magpie 网关自带的 /mcp 端点经 nginx 同源暴露给租户 MCP 客户端，灵枢后端零改动
constraints: 不动 /v1 白名单既有 6 类点位；请求头零改动；MAGPIE_TRUST_PROXY 保持不设；剥头口径与 /v1 单一来源一致
success_criteria: /mcp 无凭据 → magpie 鉴权 401（非 SPA HTML）；带有效令牌 → MCP initialize 成功；
  /mcp 乱尾变体不进网关；v1-whitelist-selftest.sh 补 /mcp 断言后全绿
risk_level: medium（新增对外暴露面）
```

## Verification Contract

```
verify_steps:
  - run tests: bash frontend/scripts/v1-whitelist-selftest.sh（补 /mcp 断言）
  - check: /mcp 精确点位到达上游 stub；/mcp/x 乱尾变体 404；请求头（Authorization / Mcp-Session-Id）原样透传；SSE 会话流不缓冲；响应头零 magpie
  - confirm: SELFTEST PASS；真机验证（带令牌 MCP 客户端实连 initialize）归部署方，本窗不做
```

## Governance Contract

```
approval_gates: ① 设计批准（2026-11-30 对话拍板）② PR 评审合入
rollback: 删掉该 location 段 + reload，/mcp 回落 SPA 兜底（2026-11-30 之前的行为）；无数据/状态变更
ownership: spencer（合入拍板）；实施与自检证据由本次提交提供
```

## Scope

| In | Out |
|---|---|
| nginx.conf 新增 `location = /mcp` 放行点位（复用 v1-proxy.inc） | 灵枢后端任何改动（鉴权/计费/账本） |
| v1-proxy.inc 头部注释登记新消费方 | magpie 侧任何改动（`/mcp` 为其原生能力） |
| 自检脚本补 /mcp 断言（放行 + 乱尾 404 + 请求头透传） | 本地 docker 真机验证（用户明确豁免） |
| 设计文档本篇 | MCP 工具调用计费（计费目录已预留段，pending-tasks ④ 另窗） |

## Decisions

| # | 决策 | 选择 | 否决的替代 |
|---|---|---|---|
| 1 | 暴露方式 | nginx 精确放行 `location = /mcp`，复用 v1-proxy.inc 公共段 | 独立 mcp-proxy.inc：剥头清单复制必然漂移，违背「一份 include = 一段剥头」定案④；灵枢 Go handler：与 facade 重复实现，用户拍板 magpie 自理 |
| 2 | 鉴权与计费 | 全交 magpie：租户令牌明文 = callerKey 明文（callersync.go 口径），MCP 客户端带 `Authorization: Bearer <令牌>`，magpie 直接验；不计费不落账本 | 灵枢入口鉴权+预扣：重复实现且用户明确「mcp 又不计费，代理出来就好」 |
| 3 | 点位形状 | `location = /mcp`（精确匹配，无尾巴变体） | 前缀 `location /mcp`：违背白名单「默认拒绝」哲学，乱尾路径不该进网关 |
| 4 | 传输协议 | streamable HTTP（POST JSON-RPC + GET/DELETE SSE 会话流）全方法透传，magpie 自管会话 | 只放 POST：GET SSE 会话流/DELETE 会话终止会被拦断，MCP 传输不完整 |
| 5 | 本地验证 | 只跑 nginx 自检脚本（stub 面），docker 真机验证豁免 | 本地 compose 起全套：用户明确「不允许本地验证」 |

## Surface

**nginx.conf**：在 `/v1` 白名单段之后新增一段 `location = /mcp`，内容 = 安全响应头（与其它放行点位同清单）+ `include /etc/nginx/conf.d/v1-proxy.inc`。上游复用既有 `$magpie_gw`（magpie:3425），无新变量。该点位**不进** `/v1/` 兜底体系，独立存在；`/mcp` 之外的任意变体（`/mcp/x`、`/mcpX`）不匹配精确 location，落 SPA 兜底或静态资源，维持 2026-11-30 之前的行为。

**v1-proxy.inc**：头部注释的消费方清单从「5 个放行 location」更新为 6 个（登记 /mcp），说明 /mcp 的 SSE 长会话同样依赖 buffering off + 3600s 超时；其余指令零改动。

**v1-whitelist-selftest.sh**：新增 §11「/mcp 点位」：① GET/POST /mcp 到达上游 stub（回显 path 断言）；② `/mcp/x` 乱尾变体不进网关（落 SPA 兜底 200 HTML，与裸 `/v1` 同口径断言）；③ 带 Authorization + Mcp-Session-Id 请求头原样透传（stub 回显断言）；④ /mcp 响应头零 magpie。stub 零改动（现有回显/指纹/SSE 行为已覆盖）。

**风险与现状**：/mcp 是新增对外暴露面，凭据面与 /v1 相同（同一把令牌）；magpie 未验过其 /mcp 鉴权强度，若发现免密钥放行（TRUST_PROXY 类判定波及），回滚 = 删 location。请求头零改动契约下 `Mcp-Session-Id` / `Last-Event-ID` 自然透传，无需显式声明。
