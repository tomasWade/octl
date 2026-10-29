# 数据模型（opencode v2 schema）

> v2.2.0 隔离实测（`docs/v2-notes.md` §4）。octl 只读打开
> `~/.local/share/opencode/opencode.db`（`?mode=ro`）。

## opencode v2 表（octl 读取的子集）

### `session_v2`（替代 v1 的 `session`）

与 v1 兼容列：`id` / `project_id` / `parent_id` / `slug` / `directory` /
`title` / `version` / `agent` / `model`（实际为空，模型随消息落库）/
`cost` / `tokens_input/output/reasoning/cache_read/cache_write` /
`time_created` / `time_updated` / `time_compacting` / `time_archived` /
`path` / `workspace_id` / `summary_*`。

v2 新增：`fork_session_id` / `fork_boundary`（fork 不挂 parent_id——fork 线
是独立根）、`time_idle` / `idle_outcome`（执行结果落库）、`time_viewed` /
`time_suspended` / `resume_attempts`。

### `session_message`（替代 v1 的 `message` + `part` 双表）

```sql
id TEXT PRIMARY KEY, session_id TEXT, type TEXT, seq INTEGER,
time_created INTEGER, time_updated INTEGER, data TEXT
```

- `type`：`user` | `assistant` | `synthetic` | `idle` | compaction 系。
  octl 的"内容消息"口径 = `('user','assistant','synthetic')`；`idle` 是执行
  结束标记（`{"time":{...},"outcome":"succeeded"}`），计数/末条推导/活动
  窗口一律排除。
- `data` JSON 按类型：
  - user/synthetic：`{"time":{"created":...}, "text":"..."}`（平铺文本）
  - assistant：`{"time":{"created":...,"streamed":...,"completed":...},
    "agent":"...", "model":{...}, "content":[{"type":"text"|"reasoning"|...,
    "text":"..."}]}`——**部件内嵌 content 数组**
  - assistant 的完成态看 `time.completed`（0 = 流式生成中）
- `(session_id, seq)` 唯一索引：末条消息按 `MAX(seq)` 无并列歧义
- octl 在 Go 层展开 content：PartID 为合成 ID `消息ID#下标`（幂等 upsert 依赖
  其确定性）

### `project`

v1 兼容 + `time_active` / `time_archived`；v2 无 `global` 哨兵（每 worktree
一个 project）。

### 其他（octl 不读）

`blob`/`blob_ref`（媒体）、`event`（默认空，durable 事件未持久化——重启
回放不可依赖）、`kv`（models-dev 缓存）、`session_inbox`、`worktree`、
`workspace`、`instruction_*`、`credential`、`permission`。

## 关键 SQL 口径

- 树：`session_v2.parent_id`（fork 线 parent_id 为 NULL，按独立根渲染）
- 消息数：`COUNT(*) WHERE session_id=? AND type IN ('user','assistant','synthetic')`
- 末条消息：`JOIN (SELECT session_id, MAX(seq) ...) latest`
- 用户骨架：`json_extract(data,'$.text')`（user 平铺）+ SQL substr 1000 预截断
- assistant 摘录：取末条 assistant 的 data JSON 在 Go 层抽 content 中
  `type='text'` 元素（reasoning 不进摘录）
- 模型用量：每线末条 assistant 消息的 `$.model.id/providerID`（session 列为空）

## 影子库（`~/.local/share/octl/shadow.db`）

schema 与 v1 线完全一致（不改）；变化仅在喂料来源：

- 水位线：`session`（session_v2.time_updated）+ `message`
  （session_message.time_updated）+ `part`（与 message 同源——部件内嵌后
  无独立水位，保留键做幂等双保险）
- 部件入库：content 数组展开为 text/reasoning 部件行，合成 ID `消息ID#下标`
- 删除：`session.deleted` 事件 → tombstone；启动对账（shadow 有而 v2 DB 无）
  → tombstone；`octl purge` 真删（保留期默认 180 天）

## 测试夹具

`internal/dbtest` 提供 v2 DDL 与 `InsertSession`/`InsertMessage`
（按 type 构造 data JSON），供 db/daemon/manage 测试共用，防手写 schema 漂移。
