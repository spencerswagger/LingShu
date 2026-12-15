# magpie 升级契约冒烟

升 `MAGPIE_IMAGE` 前后跑一遍，确认灵枢依赖的 6 个接触面没被上游破坏。2026-12-15 用
`ghcr.io/yetone/magpie:0.1.6525` 实测通过。

## 用法（仓库根目录，需 Docker + compose v2）

```sh
bash backend/scripts/acceptance/magpie-upgrade/run.sh
# 指定候选镜像：
MAGPIE_IMAGE=ghcr.io/yetone/magpie:0.1.6525 bash backend/scripts/acceptance/magpie-upgrade/run.sh
```

脚本只起 compose 里的 `magpie` / `magpie-init` / `magpie-secret-init` 三个服务，端口默认绑
`127.0.0.1`。跑完容器与卷保留；清理用 `docker compose down -v`（会删卷，生产机器上别对环境跑）。

## 检查项

| # | 检查 | 对应灵枢接触面 |
|---|---|---|
| 1 | 镜像能起来且 healthy | `docker-compose.yml` 的 entrypoint + 卷里页面口令 |
| 2 | `magpie-init` 校验 `/v1/models` 通过 | 网关密钥自举（`deploy/compose-scripts/magpie-key-init.sh`） |
| 3 | 共享卷里页面口令 ≥16 位、管理密钥存在 | `magpie-secret-init.sh` |
| 4 | 页面无口令 401；带口令 303/302/200 | 管理台口令闸门 |
| 5 | `Set-Cookie: magpie_web_<页面端口>` | nginx `00-magpie-key.conf` 的 map 依赖 |
| 6 | 带 cookie 打开页面 200 | `/magpie/` 子路径反代 |
| 7 | `/api/groups` 200 且含 `groups` | 拓扑同步（`internal/domain/topology`） |
| 8 | `/v1/models` 200 且含 `data` | 拓扑同步 + 转发模型清单 |
| 9 | `usage/requests?cursor=` 200，含 `rows/next_cursor` | 账本 cursor feed（`upstream/magpie_ledger.go`） |
| 10 | `usage/requests?period=` 200，含 `rows/period` | 账本 offset 模式 |
| 11 | `POST usage/requests` 后 feed 里有 `origin=reported` 行 | 校验来源字段；灵枢账本按 `origin` 过滤，只收网关行 |

## 升级步骤

1. 改 `docker-compose.yml` / `.env.example` / `README.md` / `docs/deploy/magpie-container.md` 里的
   `MAGPIE_IMAGE` 到候选版本，跑本脚本；
2. `docker compose pull magpie magpie-init magpie-secret-init && docker compose up -d`；
3. 线上冒烟：拓扑页有数据、账本同步日志 `账本同步完成 fetched=…`、`/magpie/` 能打开且能保存；
4. 回滚：tag 改回旧版本 `up -d`，`magpie_config` / `magpie_secret` 卷保留即可。
