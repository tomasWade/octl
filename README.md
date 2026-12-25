# octl — opencode Session Manager

[English](README.en.md) | 中文

[![CI](https://github.com/tomasWade/octl/actions/workflows/ci.yml/badge.svg)](https://github.com/tomasWade/octl/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/Go-1.25%2B-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

A terminal TUI + daemon for browsing and managing your local [opencode](https://opencode.ai) **v2** sessions — real-time status, remote permission approval, favorites and daily digests. SQLite is only ever opened read-only.

octl 让你在单个终端里总览本机全部 opencode 会话：谁在跑、谁在等权限确认、谁出错了、今天都做了什么——而且**权限确认可以直接在 octl 里远程批准**，agent 不再干等。

> **使用 opencode v1？** v1 专用版冻结在 [v1.0.0](https://github.com/tomasWade/octl/tree/v1.0.0)（文档快照见 [docs/v1/](docs/v1/)）。本仓库 main 分支自 v2 重构起只支持 opencode v2（v2.2.0 实测）。

## ✨ 特性

- **📡 直连 opencode v2 共享 server** — daemon 自动发现本机的 opencode 后台服务（`service.json`），订阅实时事件流：BUSY / IDLE / RETRY / ERROR / PERMISSION（等待权限或 agent 提问）/ ARCHIVED 秒级刷新，无需任何插件
- **🟡 远程批权限（v2 新能力）** — agent 等待工具权限时，在 TUI 里按 `a` 即可远程批准（`once`）、按 `A` 拒绝——人不在那台终端前也能放行，agent 不用等
- **🖥 终端 TUI 管理台** — project / session 树形视图，多选批量删除 / 导出、收藏（★ 持久化）、新建 / fork / 发消息，全部经 daemon 走 opencode CLI
- **🔍 内容检索与用户骨架** — `octl query find` 在影子库全史（含已删线）中按关键词/标题定位 session；`octl query daily --skeletons` 输出活跃线 + 用户消息骨架（stdout + 重定向即文件），供 skill / agent 做叙事总结（消费方示例：[examples/skills](examples/skills/六耳/SKILL.md)）；被删 session 的全史由影子库保全
- **🔒 安全** — SQLite 以 `?mode=ro` 只读打开；删除走 `opencode session delete`（v2 server 内置级联），不直接写库

## 🚀 快速上手

```bash
go install github.com/tomasWade/octl@latest
octl --daemon &                                     # 启动守护进程（临时后台，关终端即停；常驻见下文）
octl                                                # 打开 TUI
```

要求：Go 1.25+（或从 [Releases](https://github.com/tomasWade/octl/releases) 下载预编译二进制）；本机已有 opencode **v2** 数据（`~/.local/share/opencode/opencode.db`）。`go install` 会把 `octl` 装到 `$(go env GOPATH)/bin`（通常 `~/go/bin`），请确保该目录在 PATH 中。

无需安装任何 opencode 插件——daemon 直接订阅 opencode v2 共享 server 的事件流。server 不在跑时（没人使用 opencode）daemon 自动降级为数据库快照模式，TUI 状态栏显示 server 连接态；opencode 启动后自动恢复实时流。

## 💬 示例输出

<details>
<summary><code>octl query snaps</code> — 全部 session 实时状态</summary>

```text
🔵 BUSY  重构认证模块       myproj    13s  abc123def456...
🟢 IDLE  修复登录超时        myproj    14s  f9964bbacffe...
🟡 ASK   数据迁移脚本        myproj    5m   f8bc4b454ffe...
⚪ IDLE  写周报             other     2h   f8c16b5d2ffe...
```

</details>

<details>
<summary><code>octl query daily --json</code> — 时间窗口活动聚合（供脚本 / skill 消费）</summary>

```json
{
  "daily": {
    "projects": [
      {
        "name": "myproj",
        "newSessions": [{ "title": "补 e2e 测试", "timeCreated": 1757088000000 }],
        "activeSessions": [
          {
            "title": "重构认证模块",
            "msgCount": 42,
            "firstUserExcerpt": "把认证中间件拆成独立模块，先看现有依赖…",
            "lastAssistantExcerpt": "已完成拆分，全部测试通过…"
          }
        ],
        "archivedSessions": [],
        "sessionCostSum": 1.24
      }
    ],
    "zombies": [],
    "stuckStates": [{ "sessionId": "ses_f8bc4b454", "status": "PERMISSION" }]
  }
}
```

</details>

<details>
<summary><code>octl query find</code> — 内容检索（影子库全史，含已删线）</summary>

```text
ses_abc123def  重构认证模块
    2 hits  09-05 09:12 ~ 09-05 16:05
    认证中间件拆成独立模块…（首处命中片段）
```

</details>

## ⚙️ 工作原理

octl 分为 **daemon** 和 **TUI / CLI** 两类进程：所有数据读取、状态推导、管理操作都集中在 daemon（唯一数据中心）；TUI 与 query/action CLI 只做渲染，通过 Unix socket 接收 daemon 推送的完整视图数据。

```
opencode v2 共享 server ──SSE 事件流 + REST──▶ octl daemon ◀──只读── SQLite
                                                  │ ViewMsg（Unix socket）
                                          octl TUI │ octl query / delete / …
```

daemon 的实时层直订 opencode v2 server 的事件流（`session.execution.*`、`permission.*`、`form.*` 等 21 类白名单事件）；内容层（会话树、消息、日报骨架）从 SQLite（v2 schema）只读；两者互补，server 不在跑时内容层照常工作。

## 启动方式

1. **先启动 daemon**（前台运行，便于 supervisor/systemd 管理）：

   ```bash
   octl --daemon
   ```

2. **再启动 TUI**（默认行为）：

   ```bash
   octl
   ```

TUI 启动时连接 `~/.local/share/octl/octl.sock`。daemon 未运行时 TUI 不会退出，右上角显示 `🔴 OFFLINE` 并按指数退避自动重连（250ms 首试，逐级退至 5s 封顶）。

### 命令行参数

| 参数 | 默认值 | 说明 |
|------|--------|------|
| `--daemon` | `false` | 前台启动 daemon 服务 |
| `--tui` | `false` | 显式启动 TUI（默认） |
| `--version` | `false` | 打印版本号后退出 |
| `--socket` | `~/.local/share/octl/octl.sock` | Unix socket 路径 |
| `--refresh-time` | `5` | 已废弃；刷新由 daemon 推送驱动 |
| `--retention-days` | `180` | 影子库保留期（天），`0` = 永不过期 |

另有 `query`（一次性查询）与动作子命令 `delete` / `create` / `fork` / `send` / `purge`（见下文）。

## 命令行查询（octl query）

不打开 TUI，直接向 daemon 发起一次性查询并打印结果（退出码 `0` 成功 / `1` 运行错误 / `2` 用法错误；stdout 只有结果，人读信息走 stderr）。

```bash
octl query snaps                          # 所有 session 实时状态（supervisorctl 风格表格）
octl query sessions                       # project/session 树（含 root 聚合状态）
octl query messages <sessionId>           # 对话内容，sessionId 支持模糊匹配
octl query daily                          # 时间窗口内的活动聚合（默认今天）
octl query find --contains 关键词          # 全史内容检索（含已删线）
```

默认输出人类可读表格，`--json` 输出完整 JSON 供脚本消费：

```bash
octl query snaps --json | jq '.states[] | select(.status=="PERMISSION")'
```

**模糊匹配**：`messages` 的 sessionId 参数不区分大小写做子串匹配（带不带 `ses_` 前缀均可），唯一命中才执行；多个命中会列出候选，零命中报找不到。

**`--nums` 消息选择器**（仅 messages，默认 `0`）：`1`/`2` 从头数、`0` 最后一条（默认）、`-1`/`-2` 从尾数、`3-5`/`4--2` 范围（降序自动交换）、`1,3,-1` 逗号列表、`all` 完整对话；超界钳制（正溢出取最后一条，负溢出取第一条）。

```bash
octl query messages 5v1n --nums all       # 完整对话
octl query messages 5v1n --nums 1,3-5,-1  # 第 1、3~5 条加倒数第 2 条
```

**`daily` 时间窗口聚合**：返回窗口内的事实——按 project 分组的新建/活跃/归档 session（活跃 session 带消息数、首末活动时间和消息摘录）、闲置超 48h 且 30 天内有过活动的僵尸 session、daemon 内存态中卡在 PERMISSION/ERROR 的 session。窗口语义：缺省为今天（本地时区自然日）；`--date 2026-09-04` 单日（与 `--from/--to` 互斥）；`--from` 可单独使用（`--to` 缺省为当前时刻）；时间格式 `2026-09-04` / `2026-09-04T14:00` / `2026-09-04 14:00`。

```bash
octl query daily                          # 今天干了什么
octl query daily --date 2026-09-04        # 某一天
octl query daily --from 2026-09-01        # 9-01 至今（周报窗口）
```

**`daily --skeletons` 用户消息骨架**：为活跃线附带窗口内全部用户消息（每条截 2000 rune），供 skill / agent 做叙事总结——要文件就重定向，octl 不落盘。`--skeleton-limit N` 按窗口消息数降序只取前 N 条线（`0` = 全部，默认；窗口内没有用户消息的线不占名额）；打开时默认超时放宽到 30 秒。

```bash
octl query daily --json --skeletons > day.md          # 骨架要文件就重定向，octl 不落盘
octl query daily --json --skeleton-limit 100          # 只取最忙 100 条线的骨架
```

**`find` 内容检索**：在影子库全史（含已删线，命中带 `[deleted]` 标记）的 text/reasoning 部件上做子串检索（ASCII 大小写不敏感，通配符按字面匹配），聚合到 session 级——命中数、首末命中时间、首处命中片段（~200 rune），按命中数降序。仅 `--title` 检索（不带 `--contains`）没有部件级命中：`matchCount` 恒为 0，结果按末次活动时间降序。`--contains` 与 `--title` 至少一个；`--role user|assistant` 过滤角色；`--project` 限定 project（id 或项目名精确匹配）；`--from/--to` 过滤命中消息时间；`--limit` 默认 20。数据源是影子库镜像（回合结束即镜像，最坏滞后约 5 分钟）；深读原文拿 sessionId 走 `messages`。

```bash
octl query find --contains TosPut                      # 全史内容检索
octl query find --contains 报错 --role assistant --from 2026-12-20
octl query find --title octl --project octl --limit 5
```

其他 flags：`--socket <path>`、`--timeout <sec>`（默认 5 秒）；`octl query` 不带参数显示完整帮助。

## 命令行操作（octl delete / create / fork / send）

一次性向 daemon 发送管理 action 并同步等待结果，与 TUI 内的管理操作走同一条协议（退出码同 query）。

```bash
octl delete <sessionId>...        # 删除 session（可多个，模糊匹配；v2 server 级联删除子线）
octl create <message>             # 新建 session 并发送首条消息
octl fork <sessionId> <message>   # fork 已有 session 并发送新消息
octl send <sessionId> <message>   # 向已有 session 发送消息
```

行为要点：

- **模糊匹配**：与 `query messages` 相同；批量删除时全部输入解析成功才执行（任一歧义整体失败，不会部分删除）。
- **删除确认**：tty 下默认列出目标并 `[y/N]` 确认，`--yes` 跳过；非 tty 直接执行。
- **级联删除**：opencode v2 的 `session delete` 内置级联（"Delete a session and its child sessions"），请求 ID 直接下发即可，不会留下孤儿数据。
- **目录**：`create` 的 `--dir` 默认当前目录；`fork` / `send` 的 `--dir` 缺省时由 daemon 自动使用该 session 的工作目录（v2 的 `opencode run` 无 `--dir` flag，目录经进程工作目录传递）。
- **后台执行**：`create` / `fork` / `send` 后台启动 `opencode run` 后立即返回（result 表示"已启动"），进度用 `octl query snaps` 查看。
- 通用 flags：`--json`、`--socket <path>`、`--timeout <sec>`（默认 60 秒）。

## 用户骨架与内容检索（日报 skill 的素材面）

`octl query daily --skeletons` 输出当日活跃线 + 用户消息骨架（机械事实层，stdout 直返；要文件自行重定向），供日报 skill / agent 做叙事总结（消费方示例见 [examples/skills](examples/skills/六耳/SKILL.md)）。配合 `octl query find` 按内容定位、`octl query messages <id>` 深读原文，构成「骨架当目录、find 当检索、messages 当原文」的三层消费面：

```bash
octl query daily --json --skeletons > day.md          # 一次宽扫（要文件就重定向）
octl query find --contains 关键词 --role assistant     # 定位"AI 是怎么做的"
octl query messages <sessionId> --nums 3-5            # 深读那一轮原文
```

- **删除不失史**：被删 session 的全史由影子库（`~/.local/share/octl/shadow.db`）持续保全——`octl query messages` 对已删线读影子库全史（带 `[deleted]` 标记），`octl query daily` / `find` 口径含被删线；真删除唯一出口是 `octl purge`（默认 180 天保留期）。

## 实时状态守护进程

daemon 监听 Unix socket `~/.local/share/octl/octl.sock`，会：

1. 启动时全量同步 SQLite 数据库（v2 schema），为每个 session 推断初始状态
2. 发现 opencode v2 共享 server（`~/.local/state/opencode/service.json`）后订阅 SSE 事件流（白名单 21 类；高频 delta 流不订），并做 active/permission 全量补偿恢复 BUSY/ASK 态
3. 每 30 秒定时同步数据库，兜底事件丢失（PERMISSION/ERROR 态豁免接管）
4. 把完整 `ViewMsg`（projects / sessions / stats / favorites / serverOnline）推送给已订阅的 TUI 与 CLI 客户端
5. 接收并执行管理 action（delete / export / create / fork / send / favorite / unfavorite / purge / permissionReply）；收藏持久化到 `~/.local/share/octl/state.json`（重启恢复）
6. 影子库持续镜像（水位线增量 + 事件定向对账 + 删除标记）

### 让 daemon 常驻（systemd 用户服务）

```bash
mkdir -p ~/.config/systemd/user
cp scripts/octl.service ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now octl
```

日志：`journalctl --user -u octl -f`。若二进制不在 `~/go/bin`，请修改 unit 文件中的 `ExecStart`。

## 视图导航

| 按键 | 视图 | 功能 |
|------|------|------|
| `1` | 📋 **Manage** | 项目+会话树 —— 按 project 组织 session，内置管理操作 |
| `2` | ⭐ **Favorites** | 收藏列表 —— 已收藏的 session |
| `3` | ❓ **Help** | 操作指南与图标含义 |
| `Tab` / `Shift+Tab` | — | 切换视图 |

### Manage 按键

| 按键 | 作用 |
|------|------|
| `j` / `k` / `↓` / `↑` | 移动光标（滚动条跟随） |
| `h` / `l` / `←` / `→` / `Enter` | 收起 / 展开节点 |
| `Space` | 多选：session 切换选中，project 全选/反选其后代 |
| `d` | 删除：多选时批量删除；否则删除当前子树（project=批量删除） |
| `e` | 导出 JSON 到 `/tmp/octl-exports` |
| `m` | 查看对话历史（h/l 翻消息，j/k 滚动） |
| `n` | 新建 session（project）/ fork（session） |
| `s` | 发送消息到已有 session |
| `f` | 收藏切换（经 daemon 统一维护，多选批量） |
| **`a`** | **远程批准权限**：光标在 🟡 ASK 的 session 上时，向 server 回复 `once` |
| **`A`** | **远程拒绝权限**：同上，回复 `reject` |

状态图标：

| 图标 | 状态 | 含义 |
|------|------|------|
| 🔴 | ERROR | session 进入错误状态 |
| 🟡 | ASK | 等待处理：工具权限确认或 agent 提问（form） |
| 🟠 | RETRY | 错误重试中 |
| 🔵 | BUSY | AI 正在响应 / 思考中 |
| ⚪ | IDLE | 等待用户输入 |
| ◯ | ??? | 状态不确定（数据库推断） |
| — | ARCHIVED | 已归档 |

### Favorites（收藏，按 2）

| 按键 | 作用 |
|------|------|
| `j` / `k` / `↓` / `↑` | 移动光标 |
| `Space` | 多选 |
| `f` | 取消收藏（多选批量） |
| `d` | 删除（同时从收藏移除） |

收藏由 daemon 统一维护（内存态 + `state.json` 持久化）；TUI 乐观更新后发 action，daemon 推送 `ViewMsg` 调和。

## 数据来源

- **实时状态**：opencode v2 共享 server 的 SSE 事件流（自动发现，Basic auth）
- **内容/历史**：`~/.local/share/opencode/opencode.db`（v2 schema：`session_v2` / `session_message` / `project`），只读打开
- **影子库**：`~/.local/share/octl/shadow.db`（octl 自有，删除不失史）

## 安全性

| 特性 | 说明 |
|------|------|
| **数据库只读** | daemon 通过 `?mode=ro` 读取，SQL 写入在驱动层被拒 |
| **删除走 CLI** | 不直接写 DB，session 删除通过 `opencode session delete` 执行（server 内置级联） |
| **确认对话框** | 删除/导出操作需确认后才能执行 |
| **仅本机回环** | 只访问 `127.0.0.1` 的本机 opencode server，不发送任何外部数据 |
| **不碰原始文件** | project 删除只清理 DB 记录，不影响 git 仓库和项目文件 |

## 构建

```bash
go build -o octl .
```

## 测试

```bash
go test ./...    # 全部单元测试（临时 SQLite + 共享 v2 测试夹具，不碰真实数据）
```

## FAQ

**为什么不用 opencode 自带的 session 列表？** octl 聚合的是*全部 project* 的实时状态——哪些 agent 卡在权限确认、哪些出错了、闲置了多久——并提供批量管理、远程批权限、用户骨架输出和全史内容检索；opencode 自带视图只看当前实例，也没有历史回溯。

**daemon 报 "sse subscribe rejected: status 400"？** opencode 升级后事件类型枚举可能变化（如 v2.0 的 `retry.scheduled` 在 v2.2 更名 `session.retry.scheduled`）。错误日志会打印 server 期望的枚举全集，按其更新 `internal/daemon/occlient.go` 的 `sseEventTypes` 白名单即可。

## 已知限制

- TUI 必须连接 daemon 才能浏览数据；daemon 离线时仅显示离线提示。
- `--refresh-time` 参数已保留但不再生效，刷新完全由 daemon 推送驱动。
- fork 线在 v2 中不挂 `parent_id`（走 `fork_session_id`），树视图按官方语义把 fork 渲染为独立根。
