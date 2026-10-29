# octl 架构（opencode v2 专用）

> 事实依据：`docs/v2-notes.md`（v2.2.0 隔离实测）；设计决策：`docs/v2-design.md`。
> 本文只描述模块关系与数据流；SQL 与 schema 细节见 `docs/data-model.md`。

## 总览

```
┌────────────────────────────────────────────────────────────┐
│ opencode v2 共享 server（每用户一个，常驻/按需）              │
│   SSE 事件流 · REST API · Basic auth（service.json 发现）    │
└──────────────┬─────────────────────────────────────────────┘
               │ SSE 订阅（事件白名单） / REST（active/权限/回复）
┌──────────────▼─────────────────────────────────────────────┐
│ octl daemon（唯一数据中心）                                  │
│  ├─ occlient.go   服务发现 + SSE + REST 封装                 │
│  ├─ 状态机        execution.* → BUSY/IDLE/ERROR；permission/ │
│  │                form.* → PERMISSION（等待用户）            │
│  ├─ SQLite 只读   session_v2/session_message/project        │
│  ├─ 影子库        shadow.db（schema 不变，v2 喂料）          │
│  └─ Unix socket   ViewMsg 推送 + action 执行                 │
└──────┬──────────────────┬───────────────────────────────────┘
       │ wire 协议         │ wire 协议
┌──────▼──────┐   ┌───────▼────────┐
│ octl TUI    │   │ octl query/    │
│ (Manage/    │   │ report/delete/ │
│  Favorites/ │   │ create/fork/   │
│  Help)      │   │ send/purge CLI │
└─────────────┘   └────────────────┘
```

## 模块依赖

```
main → tui → views → daemon → {db, dbtest, manage, shadow, types}
main --daemon → daemon → {db, manage, shadow, types}
```

- `internal/db`：只读查询层（v2 schema：`session_v2` / `session_message` /
  `project`）。`session_message.data` 的 content 数组在 Go 层展开（v1 的
  message+part 双表已消失）。
- `internal/dbtest`：测试夹具共享包（v2 DDL + session/message 构造 helper）。
- `internal/manage`：管理操作（`opencode` CLI 调用；v2 无 `--dir` flag，
  目录一律 `cmd.Dir`；删除级联 server 内置）。
- `internal/shadow`：影子库（`~/.local/share/octl/shadow.db`），schema 与
  v1 线一致；喂料水位线：session_v2.time_updated + session_message.time_updated。
- `internal/daemon`：状态机、SSE 客户端、wire 协议、action 执行、日报聚合。
- `internal/tui` + `internal/tui/views`：Bubble Tea MVU；不直接读库，数据
  全部来自 daemon 推送的 `ViewMsg`。三视图：Manage（`1`）/ Favorites（`2`）/
  Help（`3`）。

## 数据源分层

1. **权威实时层**（opencode 共享 server）：
   - 发现：`~/.local/state/opencode/service.json`（url + password）
   - 订阅：`GET /api/event?types=...`（SSE，重复键参数；白名单 21 类，
     delta 高频流不订）
   - 补偿：每次（重）连后 `GET /api/session/active`（BUSY 恢复）+ 逐线
     `GET /api/session/{id}/permission`（PERMISSION 恢复）
2. **内容层**（SQLite 只读）：树（`session_v2.parent_id`；fork 是独立根）、
   消息/骨架/摘录（`session_message` JSON 提取）、影子库喂料
3. **降级**：server 不在跑时（无人使用 opencode 是常态）DB-only 模式，
   `ViewStats.ServerOnline=false`；`service.json` 缺失每 10s 重试发现

## 状态机（事件驱动）

| 事件 | 迁移 |
|------|------|
| `session.execution.started` | → BUSY |
| `session.execution.succeeded` | → IDLE（清错误） |
| `session.execution.failed` | → ERROR（粘到下一个 started） |
| `session.execution.interrupted` | → IDLE |
| `session.retry.scheduled` | → RETRY |
| `permission.asked` | → PERMISSION（记 PermRequestID/Action/Resources） |
| `permission.replied` | → BUSY（清权限字段） |
| `form.created` | → PERMISSION（question 等价物，记问题文本/选项） |
| `form.replied` / `form.cancelled` | → BUSY |
| `session.archived` / `unarchived` | → ARCHIVED / IDLE |
| `session.created` / `deleted` / `renamed` | 条目维护 |
| usage/moved/forked/metadata/compaction/project | 状态不动，DB 对账收敛 |

DB 同步（30s）：保留 v1 的接管/豁免规则（PERMISSION/ERROR 豁免 DB 接管）
作为事件丢失的兜底；`deriveFromDB` 启发式只在 DB-only 降级时起作用。

## Wire 协议（Unix socket，JSON Lines）

- 客户端 → daemon：`subscribe`（channels: snapshot/view/query）、`ping`、
  `request`（snapshot | listSessions | messages | daily | report）、
  `action`（delete | export | create | fork | send | favorite | unfavorite |
  purge | **permissionReply**）
- daemon → 客户端：`subscribed`、`view`、`pong`、`response`、`progress`、`result`
- socket 连接**只接受订阅者**：第一条消息不是 subscribe 直接断开（v1 的
  hook 事件源角色已随插件退役）

## 新能力：远程批权限

`permissionReply` action：daemon 经 REST 回复 server 的挂起权限请求
（decision: once | always | reject）。TUI Manage 视图对 PERMISSION 态的线按
`a`（once）/ `A`（reject）。这是 v2 架构白送的能力——v1 权限只在 opencode
进程内存里，外部无法干预。

## 升级语义

- 目标版本锁定 v2.2.0；daemon 连接时记录 `GET /api/info` 的 version。
- 升级 opencode 后若事件类型有变（如 v2.0→v2.2 的 `retry.scheduled` →
  `session.retry.scheduled` 重命名），症状是 SSE 400 拒绝订阅——daemon 日志
  会打印 server 期望的枚举全集，据此更新 `sseEventTypes` 白名单即可。
