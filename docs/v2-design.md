# octl v2 架构设计（opencode v2 专用重构）

> Phase 2 产出。事实依据见 `docs/v2-notes.md`（v2.2.0 隔离实测）。
> 本文只写决策与理由；SQL 细节落 `docs/data-model.md` 与代码。

## 0. 决策总表

| 决策点 | 结论 |
|--------|------|
| 兼容策略 | v2 专用（v1 线冻结于 tag v1.0.0） |
| sidebar 插件 | 放弃（不迁移 v2 TUI 插件体系） |
| omarchy widget | 放弃 |
| TUI Stats 视图 | 放弃（TUI = Manage + Favorites 两视图） |
| hook 插件 | 退役（daemon 直订 SSE） |
| shadow.db | schema 不动，喂料源换 v2 表 |
| wire 协议 | 保留（TUI/CLI 消费方不变；ViewSession 去 pid/tmux 字段） |
| tmux 跳转 | 随 sidebar 一起消失；pid/tmux 映射整体退役 |
| 目标版本 | 锁定 v2.2.0；连接时校验 `GET /api/info` 的 version |

## 1. 数据源分层（daemon）

```
┌─ 权威实时层 ── opencode v2 共享 server（SSE + REST）──────────┐
│  发现: ~/.local/state/opencode/service.json (url+password)    │
│  订阅: GET /api/event?types=<白名单>（SSE，指数退避重连）       │
│  补偿: GET /api/session/active（重启后执行中恢复）             │
│        GET /api/session/{id}/permission（重启后 ASK 态恢复）   │
├─ 内容层 ────── SQLite 只读（~/.local/share/opencode/opencode.db）┤
│  树: session_v2.parent_id（fork 是独立根，不嵌树）             │
│  消息/骨架/摘录: session_message（data JSON 在 Go 层解析）      │
│  影子库喂料: 水位线 session_v2.time_updated +                  │
│             session_message.time_updated（part 水位退役）      │
└──────────────────────────────────────────────────────────────┘
```

**server 不在跑时的降级**：v2 里执行态（BUSY/PERMISSION 等）只存在于 server 存活期间——
server 停了就没有在跑的线，DB 快照即完整真相。故 fallback 天然成立：
service.json 缺失 / 连接失败 → DB-only 模式（IDLE/ARCHIVED/UNKNOWN + daemon 在
ViewMsg 标记 serverOffline），恢复后自动重连补齐。**不自动 `opencode service start`**
（避免 daemon 副作用拉起用户没要的进程）。

## 2. 状态机（事件驱动，取代 v1 启发式）

| 事件 | 状态迁移 |
|------|----------|
| `session.execution.started` | → BUSY |
| `session.execution.succeeded` | → IDLE（DB `idle_outcome=succeeded` 双确认） |
| `session.execution.failed` | → ERROR（粘到下一个 execution.started） |
| `session.execution.interrupted` | → IDLE（用户打断不算错误） |
| `retry.scheduled` | → RETRY（execution.started/succeeded 清） |
| `permission.asked` | → PERMISSION（v1 同义显示 ASK） |
| `permission.replied`（该线无其他 pending） | → BUSY（执行仍在继续） |
| `form.created` / `form.replied` / `form.cancelled` | 同 permission 三段式（question 等价物） |
| `session.archived` / `session.unarchived` | → ARCHIVED / IDLE |
| `session.usage.updated` | 刷新 cost/tokens（不动状态） |
| `session.created` / `session.deleted` / `session.renamed` / `session.moved` / `session.forked` / `session.metadata.updated` / `project.updated` | 列表/树/标题维护 |
| `session.compaction.ended` | 触发该线 DB 重读 |

**SSE 白名单**（`?types=` 过滤，delta 类一律不订）：上表全部事件。

**退役清单**：`deriveFromDB` 启发式（只留 DB-only 降级时的兜底推导）、30s DB 接管轮询
（保留低频 DB 对账：每 5min 一次全量对账防事件丢失）、state.json 的卡住态持久化
（server 权威，daemon 重启经 active+permission 补偿恢复）、pid/tmux 进程映射。

**daemon 重启恢复序列**：读 service.json → GET /api/info（版本记录）→ GET /api/session/active
（标 BUSY）→ 逐 active 线 GET permission（标 PERMISSION）→ 订 SSE → 低频对账兜底。

## 3. 影子库（schema 不动）

- 喂料：session 水位（session_v2.time_updated）+ message 水位（session_message.time_updated，
  类型过滤 user/assistant/synthetic；assistant 部件在 Go 层从 data.content[] 抽 text/reasoning，
  与 v1 存量格式一致——tool 输出不存）。
- 删除：`session.deleted` 事件 → tombstone；启动全量对账时 shadow 有而 v2 DB 无的线补 tombstone
  （沿用 v1 机制）。
- 保留期 / purge 语义不变。

## 4. 管理操作（manage）

| 操作 | v1 | v2 |
|------|----|----|
| create | `opencode run <msg> --dir <dir>` | `opencode run <msg>` + `cmd.Dir`（**v2 无 --dir**） |
| fork | `run -s <id> --fork <msg> --dir` | `run -s <id> --fork <msg>` + `cmd.Dir` |
| send | `run -s <id> <msg> --dir` | `run -s <id> <msg>` + `cmd.Dir` |
| delete | CLI 逐条 + `expandSessionTree` 客户端级联 | `opencode session delete <id>`（**server 级联内置**，expandSessionTree 退役） |
| not-found 判定 | `Session not found` 子串 | **实测口径一致，`isSessionNotFound` 原样保留** |

目录解析（resolveActionDirectory）改为查 session_v2.directory。

## 5. wire 协议与 ViewMsg

- 协议消息（subscribe/request/action/progress/result）原样保留。
- `ViewSession` 删除 `pid`/`tmuxPane`/`tmuxSession` 字段（消费方 sidebar/omarchy 已放弃）。
- `ViewMsg.Stats` 增加 `ServerOnline bool`（TUI 状态栏显示 server 连接态；与 daemon 自身的
  socket 连接态是两回事）。
- 收藏机制不变（daemon 内存 + state.json v3 = 仅 favorites，迁移时丢弃卡住态/pid 段）。

## 6. 删除清单（Phase 3 执行序）

1. `internal/plugins/` 整包（hook/sidebar/omarchy 模板 + gen/install/align + 测试）
2. 根 `plugin/` bun 测试目录（hook/sidebar/omarchy 三摊全删，bun 依赖归零）
3. `octl install` / `octl plugins` 子命令（main.go + main_test.go + README 段落）
4. daemon 的 alignPlugins / 协议 MD5 / 版本协商（插件对齐机制整体退役）
5. `internal/tui/views/stats.go` + 测试；nav/keys/app 收敛两视图（`1`/`2` + Tab）
6. daemon 的 sessionProcess/pidIndex + state.json 卡住态段
7. `internal/db` 查询层重写（v2 schema）；shadow 喂料 SQL 同步换
8. `manage` 的 --dir/级联代码路径

## 7. 新能力（本轮实现）

- **TUI 远程批权限**：PERMISSION 态的线按 `a` → daemon 转发
  `POST /api/session/{id}/permission/{rid}/reply {"decision":"once"}`；
  pending 请求经 daemon 的 GET permission 拉取（ViewSession 增加 pendingPerm 摘要字段）。
  reject 用 `A`（shift）。form 类不批（agent 提问需人答，remote 回答语义未定义，只展示）。

## 8. 风险与对策

| 风险 | 对策 |
|------|------|
| v2 快速迭代 | 连接时记录 /api/info version；小版本漂移容忍，大版本不匹配在 ViewMsg 显式警告 |
| SSE 静默断连 | heartbeat 失效即重连；重连后 active+permission 全量补偿 |
| 事件丢失 | 低频 DB 对账（5min）兜底；shadow 对账本就存在 |
| fork 树语义 | 采用官方语义（fork=独立根）；TUI 树仅按 parent_id |
| `opencode run` 的 location 取 cwd | manage 一律显式 cmd.Dir；测试覆盖目录传递 |
