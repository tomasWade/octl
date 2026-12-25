# octl — opencode Session Manager

> 本文档面向 AI coding agent。假设读者对项目一无所知，请从本文件开始了解。

## 项目概述

`octl` 是一个终端 TUI 工具，用于**浏览和管理**本机 opencode **v2** 的会话（session）。

核心设计原则：

- **daemon 是唯一数据中心**：读 DB、状态推导、数据聚合、管理操作（delete/export/create/fork/send/purge）与收藏维护（favorite/unfavorite，内存态）全部集中在 `internal/daemon`。
- **实时层直连 opencode v2 共享 server**：daemon 自动发现本机 opencode 后台服务（`~/.local/state/opencode/service.json`），订阅其 SSE 事件流（21 类白名单）+ REST 补偿（active/permission），server 权威、事件驱动。**不依赖任何 opencode 插件**。
- **内容层 SQLite 只读**：daemon 通过 `?mode=ro` 只读打开 `~/.local/share/opencode/opencode.db`（v2 schema：`session_v2` / `session_message` / `project`），驱动层拒绝任何 SQL 写入。
- **删除走 opencode CLI**：`opencode session delete`（v2 server 内置级联"Delete a session and its child sessions"）；project 删除经 `manage.Manager.DeleteProject` 用独立可写连接清理 `project` 表。
- **TUI 与 CLI 只做渲染**：通过 Unix socket 接收 daemon 推送的完整 `ViewMsg`，不直接读库。
- **双进程运行**：必须先用 `octl --daemon` 启动 daemon，再启动 TUI（默认行为）。

> v1 线（hook/sidebar 插件、Stats 视图、omarchy widget）冻结在 tag `v1.0.0`，文档快照见 `docs/v1/`。

## 技术栈

- **语言**：Go 1.25+（`go.mod` 中 `go 1.25.0`）
- **TUI 框架**：Bubble Tea（`github.com/charmbracelet/bubbletea`）+ bubbles / lipgloss
- **数据库**：SQLite，通过 `modernc.org/sqlite`（纯 Go，CGO-Free）访问
- **无 ORM / 无 Makefile / 无 CI lint 以外配置**

## 项目结构

```
main.go
  ├── query.go               "octl query" 子命令：一次性查询 daemon（snaps/sessions/messages/daily/find）
  ├── action.go              "octl delete/create/fork/send/purge" 动作子命令
  └── main.go 内 runDaemon/runTUI
├── internal/tui/            Bubble Tea 应用外壳
│     ├── app.go             顶层模型：视图切换、daemon 连接、消息路由、favoritesMap
│     ├── nav.go             左侧导航（Manage / Favorites / Help 三视图）
│     ├── keys.go            全局按键（1/2/3 切视图）
│     └── views/
│           ├── dashboard.go  Manage 视图：树、管理操作、f 收藏、a/A 远程批权限
│           ├── favorites.go  Favorites 视图
│           └── help.go       Help 视图
├── internal/daemon/
│     ├── daemon.go          StateManager：事件状态机、DB 同步、ViewMsg、action 执行
│     ├── occlient.go        opencode v2 客户端：服务发现 + SSE 订阅 + REST（active/permission/reply）
│     ├── state.go           收藏持久化（state.json v3，仅收藏）
│     ├── daily.go           "daily" 时间窗口聚合 + 骨架附加（--skeletons）
│     ├── find.go            "find" 内容检索（影子库 session 级汇总）
│     ├── purge.go           shadowPurgeAction（影子库真删除出口）
│     ├── shadow.go          影子库对账（水位线 + 事件定向 + 删除标记 + 保留期）
│     ├── client.go          TUI 侧 Unix socket 客户端
│     ├── query.go           QueryOnce（CLI 一次性查询）
│     ├── action.go          ActionOnce（CLI 一次性动作）
│     └── types.go           SessionState、ViewMsg、wire 协议消息
├── internal/db/             只读 SQLite 查询层（v2 schema；content 数组 Go 层展开）
├── internal/dbtest/         测试夹具共享包（v2 DDL + InsertSession/InsertMessage）
├── internal/manage/         管理操作封装（delete/export/create/fork/send，走 opencode CLI）
├── internal/paths/          octl 自有数据路径唯一出处（~/.local/share/octl/）
├── internal/shadow/         影子库（~/.local/share/octl/shadow.db）
├── internal/types/          纯数据模型
├── cmd/dbtest/              针对真实数据库的手动集成测试工具
├── scripts/
│     ├── octl.service       systemd 用户服务示例
│     └── hooks/pre-push     github remote 只放行 main/tags
├── docs/
│     ├── v2-notes.md        v2.2.0 隔离实测事实（侦察产出，重构依据）
│     ├── v2-design.md       v2 重构设计决策
│     ├── architecture.md    模块依赖与数据流（v2）
│     ├── data-model.md      v2 schema 与 SQL 口径
│     └── v1/                v1 线文档快照（README/AGENTS/架构/数据模型等）
├── examples/skills/六耳/     日报 skill 消费方示例
└── private/                 （不追踪）私有运维仓 clone
```

### 依赖规则

```
main → tui → views → daemon → {db, dbtest, manage, shadow, types}
main --daemon → daemon → {db, manage, shadow, types}
```

`internal/db` 和 `internal/manage` 是仅有的依赖 `internal/types` 的包。`internal/tui` 不依赖 `internal/db` / `internal/manage`。

## 构建与运行

```bash
go build -o octl .
octl --daemon     # 前台启动 daemon
octl              # 启动 TUI（默认）
```

### 命令行参数

| 参数 | 默认值 | 说明 |
|------|--------|------|
| `--daemon` | `false` | 前台启动 daemon 服务 |
| `--tui` | `false` | 显式启动 TUI（默认） |
| `--version` | `false` | 打印版本号后退出 |
| `--socket` | `~/.local/share/octl/octl.sock` | Unix socket 路径 |
| `--refresh-time` | `5` | 已废弃；刷新由 daemon 推送驱动 |
| `--retention-days` | `180` | 影子库保留期（天），0=永不过期 |

子命令：`query`（snaps/sessions/messages/daily/find）、`delete`/`create`/`fork`/`send`/`purge`。flags 位置不限（reorderArgs 重排后交标准 flag 包）；退出码 `0` 成功 / `1` 运行错误 / `2` 用法错误；stdout 只出结果。

### query 子命令

- `snaps`：全部 session 实时状态（supervisorctl 风格表格；`--json` 全量）。
- `sessions`：project/session 树。
- `messages <sessionId>`：对话内容；模糊匹配（小写子串，唯一命中才执行）。`--nums` 选择器（`1`/`0`/`-1`/`3-5`/`1,3,-1`/`all`，客户端解析）。
- `daily`：时间窗口聚合。缺省=今天；`--date` 单日（与 `--from/--to` 互斥）；`--from` 可单独用；`from >= to` 报错；窗口 `[from, to)` 毫秒。聚合见 `internal/daemon/daily.go`：活跃=窗口内有内容消息；摘录名额=全局按窗口消息数前 100（用户首条 120 rune / assistant 末条 500 rune）；僵尸=未归档且闲置>48h 且 30d 内有活动（上限 20）；StuckStates=内存态 PERMISSION/ERROR。**octl 只输出事实，叙事总结由消费方完成**。
- `daily --skeletons`：为活跃线附带窗口内用户消息骨架（`--skeleton-limit N` 按窗口消息数降序取前 N 条线，0=全部；空骨架线——窗口内无用户消息——不占名额；打开时默认超时放宽 30s）。这是旧底片文件机制的替代——要文件就 `octl query daily --json --skeletons > day.md` 重定向，octl 不落盘。
- `find`：影子库内容检索（session 级汇总）。`--contains`（text/reasoning 子串，LIKE ASCII 大小写不敏感、通配符字面转义）与 `--title` 至少一个；`--role user|assistant`、`--project`（id 或项目名精确匹配）、`--from/--to` 过滤命中消息时间、`--limit` 默认 20。返回命中数（仅标题检索恒为 0，排序退化为末次活动时间降序）/首末命中时间/首处片段（~200 rune），覆盖全史含已删线（`[deleted]` 标记）；数据新鲜度受影子库对账约束（回合结束即镜像，最坏滞后约 5 分钟）。原文深读走 `messages`。

### 动作子命令

- `octl delete <sessionId>...`：模糊匹配（与 query messages 同一套），全部解析成功才执行，tty 下 `[y/N]` 确认（`--yes` 跳过）。**级联由 server 内置**——请求 ID 直接下发，不做客户端子树展开。
- `octl create <message>`：新建；`--dir` 默认当前目录。
- `octl fork/send <sessionId> <message>`：`--dir` 缺省由 daemon 经 `resolveActionDirectory` 从 DB 补全。
- 通用 flags：`--json`、`--socket`、`--timeout`（默认 60s）。
- create/fork/send 的 result 只表示"进程已启动"（daemon 侧 `cmd.Start()` 后即回）。

### 运行依赖

- octl 自有数据统一住 `~/.local/share/octl/`（`internal/paths`）：`octl.sock`、`state.json`（仅收藏）、`shadow.db`。
- opencode v2 数据：`~/.local/share/opencode/opencode.db`（内容层）+ `~/.local/state/opencode/service.json`（服务发现：url + password）。
- TUI 未连上 daemon 时右上角 `🔴 OFFLINE`，指数退避重连（250ms→5s）。
- daemon 未发现 opencode server 时 DB-only 降级（`ViewStats.ServerOnline=false`），每 10s 重试发现。

## Daemon 架构

### 启动序列（`StateManager.Run`）

探活拒绝双实例 → 清 stale socket → `net.Listen` 先于初次 DB 同步 → 初次 `syncFromDB` + `restoreState` → 广播首帧 → `startSSE`（服务发现 + SSE 订阅 + active/permission 补偿）→ 事件循环（eventCh / 30s DB 同步 / 影子库对账 / SIGTERM flush）。

### opencode v2 客户端（occlient.go）

- **发现**：读 `service.json`（url + password）；失败进 DB-only，10s 重试。
- **SSE**：`GET /api/event?types=...`（**types 是重复键参数**——逗号拼接会被 400 拒绝；白名单 21 类，delta 不订）；非 200 不能当作已连接（退避重连）；断流后清缓存重发现（service.json 可能换端口）。
- **补偿**：每次（重）连后 `GET /api/session/active`（标 BUSY）+ 逐 active 线 `GET /api/session/{id}/permission`（恢复 PERMISSION）。
- **REST**：`ReplyPermission`（once/always/reject）。

### 状态机（事件驱动）

| 事件 | 迁移 |
|------|------|
| `session.execution.started` | → BUSY |
| `session.execution.succeeded` | → IDLE（清错误；触发影子库定格） |
| `session.execution.failed` | → ERROR（粘到下一个 started；带 error 消息） |
| `session.execution.interrupted` | → IDLE |
| `session.retry.scheduled` | → RETRY |
| `permission.asked` | → PERMISSION（PermRequestID=per_…、PermType=action、PermTitle=resources 摘要） |
| `permission.replied` | → BUSY（清权限字段） |
| `form.created` | → PERMISSION（question 等价物；Question*=form.title+字段标题/选项） |
| `form.replied` / `form.cancelled` | → BUSY |
| `session.archived` / `unarchived` | → ARCHIVED / IDLE |
| `session.created` / `deleted` / `renamed` | 条目维护（deleted 联动收藏剪枝 + 影子库抢救/标记） |
| usage/moved/forked/metadata/compaction.ended/project.updated | 状态不动，DB 对账收敛（compaction 触发定向对账） |

注意事件名陷阱：v2.0→v2.2 曾把 `retry.scheduled` 更名为 `session.retry.scheduled`；SSE 400 的错误体会打印 server 期望的枚举全集，按其更新 `sseEventTypes`。

### DB 同步规则（每 30 秒，兜底事件丢失）

保留 v1 语义：DB 有内存无→新建（derive）；事件态 60s 内保留；超时 DB 接管（PERMISSION/ERROR 豁免——权限请求与错误只活在 server 内存里）；tombstone 两周期确认删除。`deriveFromDB` 只在 DB-only 降级时实质起作用。

### 连接角色

socket **只接受订阅者**：第一条消息必须是 `{"type":"subscribe"}`，否则直接断开（v1 的 hook 事件源角色已退役；事件唯一来源是 SSE）。

### Wire Protocol（JSON Lines）

- 客户端 → daemon：`subscribe`（channels: snapshot/view/query）、`ping`、`request`（snapshot|listSessions|messages|daily|find）、`action`（delete|export|create|fork|send|favorite|unfavorite|purge|**permissionReply**）
- daemon → 客户端：`subscribed`、`view`（含 favorites/isFavorite/serverOnline）、`pong`、`response`、`progress`、`result`（写回发起连接，不广播）
- `permissionReply` action：`sessionId` + `permissionDecision`（once|always|reject）+ 可选 `permissionRequestId`（缺省用内存态锚点，再查 API）

### DB 层（internal/db，v2 schema）

- 表：`session_v2` / `session_message` / `project`。**v1 的 `message`+`part` 表已消失**——部件内嵌在 `session_message.data` 的 `content` 数组，Go 层展开（PartID 合成 `消息ID#下标`）。
- 内容消息口径：`type IN ('user','assistant','synthetic')`；`idle` 是执行结束标记，一律排除。
- 末条消息按 `(session_id, seq)` 唯一索引 `MAX(seq)`（无并列歧义）；assistant 完成态看 `data.time.completed`。
- user 文本平铺 `$.text`；assistant 部件在 `$.content[]`（text/reasoning）。
- 模型用量取每线末条 assistant 的 `$.model`（`session_v2.model` 列实际为空）。
- 所有可空列 `COALESCE`；不显式 `_journal_mode=wal`（opencode 可能以不同锁模式持库）。
- `time_*` 列均为 unix 毫秒。

### 影子库（shadow archive）

`~/.local/share/octl/shadow.db`（schema 与 v1 线一致，不动）；喂料换 v2 源：

- 水位线：`session`（session_v2.time_updated）+ `message`（session_message.time_updated）+ `part`（与 message 同源，保留键做双保险）。
- 部件入库：content 数组展开 text/reasoning（tool 不存）；合成 ID 幂等。
- 删除：`session.deleted` 事件 → tombstone（先抢救后标记）；启动对账 shadow 有而 v2 DB 无 → tombstone；`octl purge` 真删（保留期默认 180 天，0=永不，按天节流，跳过 opencode 里仍活的线）。
- 读取：`query messages` 活线读活库、死线读影子库（`[deleted]` 标记）；`daily` 口径含被删线。

### 收藏

daemon 内存维护（`favorites` + `favoritesSet`），持久化 `state.json`（**schema v3：仅收藏**；v1/v2 旧文件正常加载，stuck/processes 段静默忽略）。TUI 乐观更新 + daemon 推送调和；删除联动剪枝。

## TUI 视图与按键

| 按键 | 视图 |
|------|------|
| `1` | Manage — project/session 树 |
| `2` | Favorites — 收藏列表 |
| `3` | Help — 操作指南 |
| `Tab` / `Shift+Tab` | 切换视图 |

### Manage 视图按键

| 按键 | 作用 |
|------|------|
| `j`/`k`/`↓`/`↑` | 移动光标（滚动跟随） |
| `h`/`l`/`←`/`→`/`Enter` | 收起/展开 |
| `Space` | 多选（project 全选/反选后代） |
| `d` | 删除：多选批量；无选中删当前子树（session 只发自身 ID——**server 级联**；project 收集其 session） |
| `e` | 导出 JSON 到 `/tmp/octl-exports` |
| `m` | 查看对话历史 |
| `n` | 新建（project）/ fork（session） |
| `s` | 发消息 |
| `f` | 收藏切换（多选批量） |
| `a` / `A` | **远程批权限**：光标在 PERMISSION 态 session 上，`a`=once、`A`=reject（发 `permissionReply` action） |
| `Ctrl+x` / `Ctrl+C` | 退出 |

### Favorites 视图按键

`j`/`k` 移动、`Space` 多选、`f` 取消收藏、`d` 删除（tea.Sequence 先 delete 后收藏移除）。

## v1 → v2 重构要点（为什么是现在这个形状）

| v1 遗产 | v2 处置 |
|---------|---------|
| octl-hook.js 事件转发插件 | 退役——daemon 直订 SSE（hook 体系连同 `octl install`/插件生成/协议 MD5 全部删除） |
| sidebar 插件（tui.json） | 放弃（v2 TUI 插件体系 cli.json/OpenTUI 0.7 完全另起，不迁移） |
| omarchy widget | 放弃 |
| Stats 视图 | 放弃（TUI 三视图 Manage/Favorites/Help） |
| session/message/part 表查询 | 重写为 session_v2/session_message（content Go 层展开） |
| `--dir` CLI flag | v2 `opencode run` 无此 flag——目录经 `cmd.Dir` |
| expandSessionTree 客户端级联 | 退役——v2 server 内置级联 |
| question.* 事件 | form.*（PERMISSION 同义复用不变） |
| state.json 卡住态/pid 持久化 | 退役（server 权威 + active/permission 补偿）；v3 仅收藏 |
| deriveFromDB 启发式 | 降级为 DB-only 兜底 |
| shadow part 水位线 | 与 message 水位同源（部件内嵌），保留键做幂等双保险 |

新增能力：`permissionReply`（TUI `a`/`A` + wire action）；`ViewStats.ServerOnline`；form 问题文本捕获（Question* 字段）。

## 分支模型与发布

两仓模型：

- **产品仓（本仓库）**：单一历史，唯一长期分支 `main`，双 upstream——`github`（git@github.com:tomasWade/octl.git，公开正典）与 `origin`（http://nas:30000/haotianyu/opencode-monitor.git，Gitea 私有镜像）。**push 即发布**：`git push github main` 后跟 `git push origin main`。
- **私有运维仓 `octl-local`**（Gitea 私有）：clone 到 `private/`，由 `.git/info/exclude` 排除（`private/setup.sh` 幂等维护）；私有仓改动随手 push 到 Gitea（`git clean -fdx` 会删 private/）。
- **WIP 纪律**：未整备的分支/试错 commit 只推 `origin`；推 `github` 前自行 squash/整理。
- **防误推**：`.git/hooks/pre-push`（源在 `scripts/hooks/pre-push`）对 github remote 只放行 `refs/heads/main` 与 `refs/tags/*`。
- **发版**：`git tag -a v2.x.y main && git push github v2.x.y`——release.yml 自动交叉编译 linux/darwin × amd64/arm64 并创建 GitHub Release。
- **版本线**：`v1.0.0` = v1 兼容线终点（v1 文档快照 docs/v1/）；v2 线从 `v2.x.y` 起。

## 测试

```bash
go test ./...          # 全部单元测试
go run ./cmd/dbtest    # 手动检查真实数据库（可选）
```

### 测试约定

- **共享 v2 夹具**：`internal/dbtest` 提供 v2 DDL（`dbtest.Schema`）与 `InsertSession`/`InsertMessage`（按 type 构造 data JSON：user 平铺 text、assistant content 数组、idle outcome）。db/daemon/manage 测试统一使用，禁手写 schema。
- daemon 测试的事件直灌走 `marshalEvent`（构造 `{"type","data":{...}}` v2 信封）与 `feedEvent`（送 eventCh，走 Run 消费路径）。
- socket 连接测试：非 subscribe 第一条消息必须被拒且不产生状态。
- `internal/db`：查询正确性、NULL COALESCE、content 展开（text/reasoning/tool 过滤、idle 排除）、窗口边界、摘录/骨架截断。
- `internal/daemon`：v2 事件状态机全表、权限字段捕获与清理、form 解析、DB 同步接管/豁免、tombstone、影子库对账（回填/增量/定向/删除抢救/保留期/purge）、daily 分类、daily 骨架附加（名额/关闭态）、wire find（参数校验/project 解析/删除线可检索）、query/action once、收藏幂等、state v3 持久化、非订阅连接拒绝。
- `internal/manage`：CLI 参数形态（v2 无 --dir）、导出 JSON、幂等删除（"Session not found" 小写匹配）、project 删除保护。
- `internal/tui`：视图切换、收藏 toggle、ViewMsg 重建、重连退避曲线、Manage 两视图收敛。
- 根包：query flags/--nums/daily 窗口解析/daily 骨架与 find 的 help 回归/action 模糊匹配/批量、help 回归（主帮助不含 install/plugins/report 字样）。

## 代码风格与约定

- 源码注释中文为主；标识符/类型/JSON 字段英文。
- `internal/types` 纯结构体，禁止业务逻辑。
- `internal/db` 只读；可写操作只在 `internal/manage`（`NewWritable()`）。
- 测试命名 `Test<功能>_<场景>`，表驱动 + `t.Run`。
- 错误包装 `fmt.Errorf("...: %w", err)`；哨兵 `ErrSessionNotFound`；非法事件静默丢弃不 panic。
- 改 README.md 结构性内容必须同步 README.en.md。

## 安全与风险

| 特性 | 说明 |
|------|------|
| 数据库只读 | `?mode=ro` 驱动层拒绝写入 |
| 删除走 CLI | `opencode session delete`（server 级联）；project 删表走独立可写连接 |
| 确认对话框 | 删除/导出需确认 |
| 仅本机回环 | 只访问 127.0.0.1 的 opencode server |
| 不碰原始文件 | project 删除不影响 git 仓库 |

## 常见陷阱

- **SSE types 参数是重复键**（`types=a&types=b`）：逗号拼接 400。非 200 响应不得视为已连接。
- **事件名以 server 枚举为准**：升级 opencode 后 400 错误体会打印合法枚举全集；`retry.scheduled` 已更名 `session.retry.scheduled`。
- **不要把 `id` 字段当 sessionID**：`permission.asked` 的 id 是请求锚点（per_…），`form.created` 是 frm_…；`eventSID` 只认 `sessionID`。
- **v2 无 `--dir` flag**：manage 一律 `setCmdDir`（cmd.Dir），目录不存在回退 /tmp。
- **fork 不挂 parent_id**：树按 `parent_id` 建；fork 线是独立根（`fork_session_id` 语义）。
- **idle 不是消息**：`session_message` 的 `type='idle'` 是执行结束标记，计数/末条/活动窗口/骨架一律排除。
- **state.json 是 v3**：只写收藏；旧版文件多余段忽略，不要往回写 stuck/processes。
- **socket 只接受订阅者**：别往 daemon 发裸事件 JSON——会被断开。
- **`time_*` 单位是毫秒**。
- **WIP 只推 origin**；github 只收 main + tags。
- **不要把 private/ 提交进仓库**。

## 交付闭环（强制）

凡是改动了对用户可见的行为（CLI 子命令、flag、help、wire 协议、daemon 逻辑），交付前必须按顺序完成：

1. `go build ./... && go test ./...` 全绿；`golangci-lint run ./...` 0 issues。
2. `octl --help` 输出与代码行为一致（主 help 与各子命令 help 都要查）。
3. 项目目录不保留 `octl` 构建产物。
4. 新子命令/方法交付时同步检查 help 回归测试是否覆盖，缺了先补测试再交付。

## 关键文档

| 文档 | 内容 |
|------|------|
| `docs/v2-notes.md` | v2.2.0 隔离实测事实（schema/API/事件/CLI/插件），重构依据 |
| `docs/v2-design.md` | v2 重构设计决策总表 |
| `docs/architecture.md` | 模块依赖、数据流、状态机（不得包含 SQL） |
| `docs/data-model.md` | v2 schema 与 SQL 口径 |
| `docs/v1/` | v1 线文档快照（v1 用户入口） |
| `examples/skills/六耳/SKILL.md` | 日报 skill 消费方示例 |
