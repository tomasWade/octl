# opencode v2 实测侦察笔记（v2.2.0，隔离环境）

> Phase 1 产出（2026-10-29）。方法：v2.2.0 官方 linux-x64 二进制 + `HOME=/tmp/opencode/v2home` 全 XDG 隔离运行，
> 免费模型 `opencode/flint-40b-free`（无需凭据）驱动真实会话。真机 v1 数据零污染。
> 本文档是 v2 重构的事实基础；结论与影响分析见文末。

## 1. 安装与路径

- v1/v2 共用 `opencode` 命令名，**curl 安装器会替换 v1 二进制**（不做 side-by-side）。
- 路径默认值与 v1 完全一致（`opencode debug paths` 实测）：

| 项 | 路径 |
|----|------|
| db | `~/.local/share/opencode/opencode.db`（`OPENCODE_DB` 可覆盖） |
| config | `~/.config/opencode/` |
| state | `~/.local/state/opencode/` |
| log | `~/.local/share/opencode/log/opencode.log` |

## 2. 共享后台 server（架构核心变化）

- 每用户一个共享 server，按需自动启动，也可 `opencode service start` 显式拉起。
- 端点信息在 `~/.local/state/opencode/service.json`：`{id, version, url, pid, password}`。
- HTTP Basic auth：用户名恒为 `opencode`，密码取 `service.json.password`。
- **跨目录**：一个 server 服务所有 location；`GET /api/session` 返回全部目录的 session（实测两个目录+repo 目录三 project 混列）。
- 自带 OpenAPI：`GET /openapi.json`（130 个路径）。

octl 相关关键端点：

| 端点 | 用途 |
|------|------|
| `GET /api/session`（游标分页） | 全量 session（含 cost/tokens/outcome/time.idle/title/location） |
| `GET /api/session/active` | 当前执行中的 session（BUSY 态） |
| `POST /api/session` | 建线（body 可带 `parentID`/`title`/`location{directory}`） |
| `GET/DELETE/PATCH /api/session/{id}` | 详情 / 删除（级联）/ 更新 |
| `POST /api/session/{id}/fork` | fork（boundary 语义） |
| `POST /api/session/{id}/prompt` | 发消息（`{"text": "..."}`） |
| `GET /api/session/{id}/message` | 消息（游标分页，`?types=` 过滤） |
| `GET /api/session/{id}/permission` | pending 权限请求列表 |
| `POST /api/session/{id}/permission/{rid}/reply` | 回权限：`{"decision":"once\|always\|reject"}` |
| `POST /api/session/{id}/interrupt` | 打断 |
| `GET /api/event` | **SSE 事件流**（`?types=` 过滤，heartbeat） |
| `GET /api/experimental/session/stats` | 用量统计 |

## 3. 事件系统（SSE）

- `GET /api/event` 为 SSE；事件信封 `{id, created, type, location, data, durable}`。
- 枚举 94 类（OpenAPI 可查全量）。**v1 的 11 类映射**：

| v1 事件 | v2 对应 | 实测 |
|---------|---------|------|
| session.created | session.created ✓ | ✓ |
| session.deleted | session.deleted ✓ | ✓（级联删除逐条发） |
| session.idle | session.idle（枚举有） | 正常流程**未发**；以 `session.execution.succeeded` + DB `time_idle`/`idle_outcome` 为准 |
| session.status | session.status（枚举有） | **从未触发**，疑似遗留；状态生命周期改走 execution.* |
| session.error | `session.execution.failed` / `session.step.failed` | 替代 |
| session.compacted | `session.compaction.started/delta/ended/failed` | 替代 |
| permission.asked | permission.asked ✓ | ✓，payload `{id, sessionID, action, resources[], save[], source{type,messageID,id}}` |
| permission.updated | `session.permissions`（近似） | — |
| permission.replied | permission.replied ✓ | ✓，payload `{sessionID, requestID, reply: once\|always\|reject}` |
| question.asked | `form.created` | 替代（form = v2 的 question 工具） |
| question.replied | form.replied | 替代 |
| question.rejected | form.cancelled | 替代 |

- **真实执行生命周期**（prompt 实测）：
  `session.inbox.enqueued → session.execution.started → session.inbox.delivered → session.step.started →
  session.reasoning.started → [reasoning.delta…] → session.text.started → [text.delta…] →
  session.reasoning.ended → session.text.ended → session.step.streamed → session.step.ended →
  session.usage.updated → session.execution.succeeded`（失败对应 `execution.failed`，重试有 `retry.scheduled`）。
- 流量注意：delta 类事件高频；octl 订阅时应使用 `?types=` 白名单过滤。
- `session.renamed`：标题自动生成完成后触发（免费模型，约 16s 延迟）。
- 事件里**没有 pid/tmux 附着信息**（location 只有 directory）——v1 hook 的 pid/tmux 上报在 v2 无对应物。

## 4. DB schema（破坏性变化）

v2 表清单：`session_v2`、`session_message`、`session_inbox`、`project`、`worktree`、`workspace`、
`blob`/`blob_ref`、`event`/`event_sequence`、`kv`、`permission`、`credential`、`instruction_*` 等。

### 与 v1 的关键差异

1. **`session` → `session_v2`**：列大体延续 v1（id/project_id/parent_id/slug/directory/title/version/
   summary_*/cost/tokens_*/time_* 等），新增 `fork_session_id`/`fork_boundary`/`time_idle`/`time_viewed`/
   `idle_outcome`/`time_suspended`/`resume_attempts`。**`time_idle`+`idle_outcome` 落库**——idle 态可从 DB 直读。
2. **`message` 与 `part` 表消失**：统一为 `session_message`（id/session_id/**type**/seq/time_created/time_updated/data）。
   - type 取值：`user` / `assistant` / `synthetic` / `idle` / compaction 相关等。
   - user 行 data：`{"time":{...}, "text":"..."}`（纯文本字段）。
   - assistant 行 data：`{"time":{created,streamed,completed}, "agent", "model":{id,providerID}, "content":[{"type":"reasoning"|"text"|...}]}`——**部件内嵌 content 数组**。
   - `idle` 行是执行结束标记：`{"time":{created}, "outcome":"succeeded"}`。
   - assistant 的完成态看 `time.completed`（data 内），`time_updated` 兼作水位线。
3. **`event` 表默认为空**（durable 事件未默认持久化；`event_sequence` 只记每聚合 seq）——重启回放不可依赖 DB event 表。
4. `project` 表加 `time_active`/`time_archived`，去 `sandboxes` 之外基本兼容。
5. `todo`/`session_share`/`__drizzle_migrations` 等消失。

### 树语义变化（重要）

- `parent_id` 仅用于显式建线（`POST /api/session {parentID}`，如 subagent 场景）。
- **fork 不再挂 parent_id**：fork 线记录 `fork_session_id`+`fork_boundary`，`parent_id` 为 NULL（实测）。
  v1 的"fork 是子节点"树语义在 v2 官方口径里不复存在；octl 的树渲染需决定是否用 fork_session_id 作第二层关系。
- `GET /api/session` 列表**不返回 parentID**——树结构必须从 DB（session_v2.parent_id）构建。

### 级联删除（server 内置）

- `DELETE /api/session/{id}`：实测删中间层后自身+全部后代一次清空（3 个 session.deleted 事件，HTTP 204）。
- `opencode session delete <sessionID>` CLI 同语义（"Delete a session and its child sessions"）。

## 5. CLI 变化

| 命令/flag | v1 | v2 |
|-----------|----|----|
| `opencode run "msg"` | ✓（`--dir` 指定目录） | ✓，**无 `--dir`**——location 取进程 cwd；`-s/--session`、`--fork`、`--title`、`--agent`、`--format json`、`--auto` 在 |
| `opencode session delete <id>` | ✓（不级联） | ✓（**级联**子线） |
| `opencode session list` | list 全部 | "List top-level sessions in the current project" |
| `opencode session export/import` | — | 新增 |
| `opencode service start` | — | 新增（共享 server 管理） |
| `opencode debug paths` | — | 新增（含 db 路径） |
| `opencode mini` | — | 新增 |

`opencode run --format json` 输出流式 part 事件（`prt_` 前缀 id）——run 的 stdout 协议与 v1 不同，octl 若解析 run 输出需重写；只看启动成功与否则无影响。

## 6. 插件机制（实测验证）

- 形态：`@opencode/plugin` 包，`export default Plugin.define({id, async setup(ctx)})`；事件走
  `ctx.event.subscribe({signal})` 异步迭代器，清理函数由 setup 返回。
- 本地插件：**目录**（`index.ts`/`server.ts`/`tui.tsx`），经 `~/.config/opencode/opencode.json` 的
  `plugins: ["<绝对路径目录>"]` 全局注册；server 会热监视插件文件（watcher）。
- 实测事件成功转发；注意 setup 会被调用 2 次（多 location/实例实例化），真实插件需幂等或去重。
- TUI 插件走 `@opencode/plugin/tui` + `cli.json`（本次未实测——sidebar 已决策放弃）。
- `OPENCODE_PASSWORD`/`service.json` 是 v2 服务端认证；v1 插件双导出形态（`server()` + `setup()`）支持 v1 ≥1.18.29。

## 7. 权限流（新能力）

- `permission.asked` → 挂起等待 → `POST /api/session/{id}/permission/{rid}/reply {"decision":"once|always|reject"}` →
  `permission.replied` → 执行继续。实测全链路。
- **octl TUI 可直接远程批权限**——v1 做不到（权限只在 opencode 进程内存里）。
- 默认策略：project 内 shell/edit 直接放行（未触发 ask）；`opencode.json` `permissions[]` 数组配置 ask 规则生效。

## 8. 免费模型

隔离环境无凭据时 `opencode` provider 的 `flint-40b-free` 可用（自动选中），适合测试与 CI。

## 9. 结论：v1→v2 对 octl 的影响清单

### 数据源（daemon）

- **实时状态/事件**：直订 `GET /api/event` SSE（带 types 白名单）+ `GET /api/session/active`。
  v1 的 `deriveFromDB` 启发式、30s DB 轮询接管、`state.json` 卡住态持久化全部可退役——
  server 权威 + DB `time_idle/idle_outcome` 双保险。
- **列表/树**：`GET /api/session`（跨目录全量）+ DB `session_v2.parent_id` 建树。
- **内容/骨架**：DB `session_message`（JSON 提取替代 message+part 双表 JOIN）。
- **服务发现/认证**：读 `~/.local/state/opencode/service.json`（url+password）；server 未跑时可提示或
  `opencode service start` 拉起。SSE 断线需重连（指数退避）。

### 需要删除/重写的 v1 遗产（与删除决策一致性核对）

| v1 遗产 | v2 处置 | 一致性 |
|---------|---------|--------|
| octl-hook.js 事件转发插件 | **退役**：daemon 直订 SSE 即可 | ✅ v2 无 pid/tmux 上报需求源，hook 存在意义消失 |
| sidebar 插件（tui.json 注册） | **放弃**（产品决策）；v2 TUI 插件体系（cli.json/@opencode/plugin/tui/OpenTUI 0.7）完全另起，不迁移 | ✅ 无遗留 |
| omarchy widget | **放弃**（产品决策），与 opencode 版本无关 | ✅ 无遗留 |
| Stats 视图 | **放弃**（产品决策）；cost/tokens 数据在 v2 依旧可得（session_v2 列 / API），无数据层障碍 | ✅ 无遗留 |
| internal/db 的 session/message/part 查询 | **重写**：session→session_v2、message+part→session_message JSON 提取 | 必然 |
| shadow 的 part 水位线 | **简化**：部件内嵌，只留 session/message 两条水位线（schema 不动） | 喂料源换 |
| manage 的 `--dir` 传参 | **改为 `cmd.Dir`**（v2 无 --dir flag） | 必然 |
| manage 的 expandSessionTree 级联 | **退役**：CLI/API 均内置级联 | 简化 |
| question.* 事件 | 改 form.*（若保留 PERMISSION 同义映射） | 改名 |
| shadow.db | **schema 不动**，喂料 SQL 换 v2 表 | 约束达成 |

### 新增机会（v2 独有）

- TUI 远程批权限（permission reply API）。
- `idle_outcome`（succeeded/failed/…）直接入库，日报/复盘可引用。
- `session.usage.updated` 实时费用流。
- `opencode session export/import`（备份/迁移线）。

## 10. 未尽事项 / 风险

- `form.*`（question 工具）未实测触发（机制与 permission 同构，风险低）。
- TUI 客户端行为（`session.viewed`、persistent-pty）未测——真机装 v2 后补。
- v2 迭代快（v2.0→v2.2 数周）：重构目标锁定 v2.2.0，升级前跑 `GET /openapi.json` diff 回归。
- `session.status`/`session.idle` 枚举存在但未触发：不依赖它们做状态机。
- run --format json 的流式输出协议未细究（octl 目前只关心启动与否）。
