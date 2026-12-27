// Package daemon provides the octl notification daemon that tracks session states.
package daemon

import (
	"time"

	"github.com/tomasWade/octl/internal/types"
)

// SessionStatus represents the runtime status of an opencode session.
type SessionStatus string

const (
	// StatusIdle indicates the session is waiting for user input.
	StatusIdle SessionStatus = "IDLE"
	// StatusBusy indicates the AI is processing / thinking.
	StatusBusy SessionStatus = "BUSY"
	// StatusPermission indicates the session is waiting for tool approval.
	StatusPermission SessionStatus = "PERMISSION"
	// StatusRetry indicates an error retry is in progress.
	StatusRetry SessionStatus = "RETRY"
	// StatusError indicates the session is in an error state.
	StatusError SessionStatus = "ERROR"
	// StatusUnknown indicates the state is uncertain (DB-derived).
	StatusUnknown SessionStatus = "UNKNOWN"
	// StatusArchived indicates the session has been archived.
	StatusArchived SessionStatus = "ARCHIVED"
)

// StateSource indicates how the session state was last updated.
type StateSource string

const (
	// SourceEvent indicates the state was updated via a real-time event.
	SourceEvent StateSource = "EVENT"
	// SourceDB indicates the state was updated via a database sync.
	SourceDB StateSource = "DB"
)

// SessionState represents the runtime state of a single session tracked by the daemon.
type SessionState struct {
	SessionID   string        `json:"sessionId"`
	Status      SessionStatus `json:"status"`
	Source      StateSource   `json:"source"`
	LastEventAt time.Time     `json:"lastEventAt"`
	LastSyncAt  time.Time     `json:"lastSyncAt"`
	Title       string        `json:"title"`
	ProjectID   string        `json:"projectId"`
	ErrorMsg    string        `json:"errorMsg,omitempty"`
	PermType    string        `json:"permType,omitempty"`  // v2 permission.asked 的 action（shell/edit/...）
	PermTitle   string        `json:"permTitle,omitempty"` // 资源摘要，如 "ls -la"
	// PermRequestID 是 v2 权限请求锚点（per_…），远程批权限（permission
	// reply action）按它定位请求。
	PermRequestID string `json:"permRequestId,omitempty"`
	// form.created（v2 的 question 工具）捕获的提问内容。
	// 附加字段：旧订阅者按未知 JSON 字段忽略，无需处理；permission 路径恒为空。
	QuestionID      string   `json:"questionId,omitempty"`      // frm_… 请求锚点
	QuestionText    string   `json:"questionText,omitempty"`    // 问题文本（form.title + 字段标题）
	QuestionOptions []string `json:"questionOptions,omitempty"` // 选项 label（select 字段）
	Tombstone       bool     `json:"-"`                         // Internal: marked for deletion
}

// SidebarSession represents a single session shown in the OpenCode sidebar.
type SidebarSession struct {
	SessionID   string                `json:"sessionId"`
	Title       string                `json:"title"`
	TimeUpdated int64                 `json:"timeUpdated"`
	Statuses    map[SessionStatus]int `json:"statuses"`
	RowStatus   SessionStatus         `json:"rowStatus"`
}

// SidebarProject represents a project group shown in the OpenCode sidebar.
type SidebarProject struct {
	ProjectID   string           `json:"projectId"`
	Name        string           `json:"name"`
	Worktree    string           `json:"worktree"`
	TimeUpdated int64            `json:"timeUpdated"`
	Sessions    []SidebarSession `json:"sessions"`
}

// ---------------------------------------------------------------------------
// Wire protocol messages for the Unix socket API.
// ---------------------------------------------------------------------------

// BaseMsg is used to peek at the message type before full decoding.
type BaseMsg struct {
	Type string `json:"type"`
}

// SubscribeMsg is sent by a TUI client to receive snapshot updates.
type SubscribeMsg struct {
	Type     string   `json:"type"`
	Channels []string `json:"channels"`
}

// SubscribedMsg confirms a subscription.
type SubscribedMsg struct {
	Type     string   `json:"type"`
	Channels []string `json:"channels"`
}

// SnapshotMsg broadcasts the current stateMap to subscribers.
type SnapshotMsg struct {
	Type   string         `json:"type"`
	States []SessionState `json:"states"`
}

// PingMsg / PongMsg are optional keep-alive messages.
type PingMsg struct {
	Type string `json:"type"`
}

// PongMsg is the response to a PingMsg.
type PongMsg struct {
	Type string `json:"type"`
}

// RequestMsg is sent by a client to request data from the daemon.
type RequestMsg struct {
	Type      string `json:"type"`
	Method    string `json:"method"`
	ID        string `json:"id"`
	SessionID string `json:"sessionId,omitempty"`
	// From / To 仅对 "daily" / "find" 方法有效：时间窗口 [From, To)，unix
	// 毫秒；0 = 不限（find 侧）。
	From int64 `json:"from,omitempty"`
	To   int64 `json:"to,omitempty"`
	// Skeletons / SkeletonLimit 仅对 "daily" 方法有效：为活跃 session 附带
	// 用户消息骨架；Limit<=0 表示全部（不做名额截断）。
	Skeletons     bool `json:"skeletons,omitempty"`
	SkeletonLimit int  `json:"skeletonLimit,omitempty"`
	// Contains / Role / Title / Project / Limit 仅对 "find" 方法有效：
	// 部件文本子串、角色过滤（user|assistant）、标题子串、精确 project id
	// 与返回 session 数上限（<=0 = daemon 默认）。
	Contains string `json:"contains,omitempty"`
	Role     string `json:"role,omitempty"`
	Title    string `json:"title,omitempty"`
	Project  string `json:"project,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

// ResponseMsg is sent by the daemon in response to a RequestMsg.
type ResponseMsg struct {
	Type     string           `json:"type"`
	ID       string           `json:"id"`
	Ok       bool             `json:"ok"`
	Error    string           `json:"error,omitempty"`
	States   []SessionState   `json:"states,omitempty"`
	Projects []SidebarProject `json:"projects,omitempty"`
	Messages []MessagePart    `json:"messages,omitempty"`
	Daily    *DailyDigest     `json:"daily,omitempty"`
	// Find 无 omitempty：按 wire 契约列表字段永远发 []（不发 null/缺键），
	// 零命中时消费方拿到的也是空数组而非缺失键。
	Find    []FindSessionResult `json:"find"`
	Archive []ArchiveSessionRef `json:"archive,omitempty"` // "archiveSessions"：影子库全量引用（含已删线）
}

// ---------------------------------------------------------------------------
// Daily digest: 时间窗口内的聚合事实，供 CLI / 日报 skill 消费。
// octl 只输出事实（计数、时间、截断摘录），叙事总结由消费方完成。
// ---------------------------------------------------------------------------

// DailyDigest 是 "daily" 请求的应答体：一个时间窗口内全部活动事实。
type DailyDigest struct {
	From int64 `json:"from"` // 窗口起点，unix 毫秒（含）
	To   int64 `json:"to"`   // 窗口终点，unix 毫秒（不含）
	// TotalActive 是窗口内有消息的 session 总数；Excerpted 是其中带文本
	// 摘录的数量。Excerpted < TotalActive 表示有截断，消费方如需个别
	// session 的完整内容可再调 "messages" 请求补料。
	TotalActive int               `json:"totalActive"`
	Excerpted   int               `json:"excerpted"`
	Projects    []DailyProject    `json:"projects"`
	StuckStates []SessionState    `json:"stuckStates,omitempty"` // daemon 内存态中 PERMISSION / ERROR 的 session
	Zombies     []DailySessionRef `json:"zombies,omitempty"`     // 闲置超过阈值且近期有过活动的未归档 session
}

// DailyProject 是单个 project 在窗口内的聚合。
type DailyProject struct {
	ProjectID string `json:"projectId"`
	Name      string `json:"name"`
	Worktree  string `json:"worktree"`
	// NewSessions：窗口内新建的 session（含 subsession），仅引用信息。
	NewSessions []DailySessionRef `json:"newSessions"`
	// ActiveSessions：窗口内有消息的 session，按窗口内消息数降序。
	ActiveSessions []DailySession `json:"activeSessions"`
	// ArchivedSessions：窗口内归档的 session（闭环信号），仅引用信息。
	ArchivedSessions []DailySessionRef `json:"archivedSessions"`
	// DeletedSessions：窗口内被删除的 session（影子库口径，仅引用信息；
	// LastActivity 承载删除时刻）。删除即"用户判定的完结"，日报据此
	// 补记被删线的当日贡献。
	DeletedSessions []DailySessionRef `json:"deletedSessions"`
	// SessionCostSum 是活跃 session 的累计 cost 之和（session 级累计，
	// 非窗口口径——message 表无费用列，窗口内费用不可得）。
	SessionCostSum float64 `json:"sessionCostSum"`
}

// DailySession 是窗口内单个活跃 session 的完整事实。
type DailySession struct {
	SessionID     string `json:"sessionId"`
	Title         string `json:"title"`
	MsgCount      int    `json:"msgCount"`      // 窗口内消息数
	FirstActivity int64  `json:"firstActivity"` // 窗口内首条消息时间
	LastActivity  int64  `json:"lastActivity"`  // 窗口内末条消息时间
	// HasExcerpt 为 false 时摘录字段为空：该 session 未进入摘录名额
	// （全局按窗口内消息数取前 N），消费方只有计数信息。
	HasExcerpt           bool   `json:"hasExcerpt"`
	FirstUserExcerpt     string `json:"firstUserExcerpt,omitempty"`     // 窗口内首条用户消息开头（已截断）
	LastAssistantExcerpt string `json:"lastAssistantExcerpt,omitempty"` // 截至窗口结束最新 assistant 消息开头（已截断）
	// Deleted：影子库口径下该 session 已被删除（含窗口内删除与更早删除
	// 但窗口内仍有消息两种情形）。DeletedAtMs 是删除时刻（unix ms）。
	Deleted     bool  `json:"deleted,omitempty"`
	DeletedAtMs int64 `json:"deletedAtMs,omitempty"`
	// Skeleton 是该 session 在窗口内的用户消息骨架（仅 daily 请求带
	// skeletons 时填充；skeletonLimit>0 时按窗口消息数降序取前 N 条线）。
	// 每条消息的 text 部件按时间序拼接，单部件截 1000 字符、单条消息截
	// 2000 rune（截断在存储层查询内完成）。
	Skeleton []types.SkeletonEntry `json:"skeleton,omitempty"`
}

// DailySessionRef 是摘要中不需要文本素材的 session 引用（新增/归档/僵尸）。
type DailySessionRef struct {
	SessionID    string `json:"sessionId"`
	Title        string `json:"title"`
	ProjectID    string `json:"projectId"`
	TimeCreated  int64  `json:"timeCreated"`  // 新增分类时使用
	LastActivity int64  `json:"lastActivity"` // 僵尸分类时使用（session.time_updated）
}

// FindSessionResult 是 "find" 请求应答的单条 session 命中：内容检索的
// session 级汇总。消费方拿 SessionID 走 "messages" 请求深入原文。
type FindSessionResult struct {
	SessionID string `json:"sessionId"`
	Title     string `json:"title"`
	ProjectID string `json:"projectId"`
	// Deleted / DeletedAtMs：影子库口径的删除标记（find 覆盖全史含已删线）。
	Deleted     bool  `json:"deleted,omitempty"`
	DeletedAtMs int64 `json:"deletedAtMs,omitempty"`
	// MatchCount 是该 session 内命中内容条件的部件数；仅标题检索
	// （Contains 为空）没有部件级命中，恒为 0。First/LastMatchMs 是
	// 命中部件的首末时间（仅标题检索时为该线镜像部件的首末时间，
	// 即活动时段）。
	MatchCount   int   `json:"matchCount"`
	FirstMatchMs int64 `json:"firstMatchMs"`
	LastMatchMs  int64 `json:"lastMatchMs"`
	// Snippet 是首处命中的上下文片段（~200 rune，超长加省略号），便于
	// 消费方在不二次请求的情况下判断相关性。
	Snippet string `json:"snippet,omitempty"`
}

// MessagePart represents a single text part of a session message, used in
// response to a "messages" request.
type MessagePart struct {
	MessageID   string `json:"messageId"`
	Role        string `json:"role"`
	Text        string `json:"text"`
	TimeCreated int64  `json:"timeCreated"`
}

// ArchiveSessionRef 是 "archiveSessions" 应答的单条影子库 session 引用
// （含已删线），供 CLI 模糊匹配候选池使用。
type ArchiveSessionRef struct {
	SessionID   string `json:"sessionId"`
	Title       string `json:"title"`
	Deleted     bool   `json:"deleted"`
	DeletedAtMs int64  `json:"deletedAtMs,omitempty"`
}

// ---------------------------------------------------------------------------
// Action protocol: TUI -> daemon management operations.
// ---------------------------------------------------------------------------

// ActionMsg is sent by a TUI client to request a management operation.
type ActionMsg struct {
	Type       string   `json:"type"`   // "action"
	Action     string   `json:"action"` // "delete" | "export" | "create" | "fork" | "send" | "favorite" | "unfavorite" | "purge" | "permissionReply"
	SessionID  string   `json:"sessionId,omitempty"`
	SessionIDs []string `json:"sessionIds,omitempty"`
	ProjectID  string   `json:"projectId,omitempty"`
	Directory  string   `json:"directory,omitempty"`
	Message    string   `json:"message,omitempty"`
	// permissionReply 专用：请求锚点（per_…）与决定（once | always | reject）。
	// RequestID 为空时按 sessionID 拉当前第一条 pending 请求。
	PermissionRequestID string `json:"permissionRequestId,omitempty"`
	PermissionDecision  string `json:"permissionDecision,omitempty"`
}

// ProgressMsg notifies subscribers that a long-running action has started.
type ProgressMsg struct {
	Type   string `json:"type"` // "progress"
	Action string `json:"action"`
	Done   bool   `json:"done"`
}

// ResultMsg reports the completion of an action.
type ResultMsg struct {
	Type    string  `json:"type"` // "result"
	Action  string  `json:"action"`
	Summary Summary `json:"summary"`
	Error   string  `json:"error,omitempty"`
}

// Summary aggregates the outcome of a batch management operation.
type Summary struct {
	Total     int      `json:"total"`
	Succeeded int      `json:"succeeded"`
	Failed    int      `json:"failed"`
	Results   []Result `json:"results"`
}

// Result represents a single management operation outcome.
type Result struct {
	SessionID string `json:"sessionId"`
	Action    string `json:"action"`
	Success   bool   `json:"success"`
	Error     string `json:"error,omitempty"`
}

// Icon returns a short icon + label string for the session status, suitable for TUI display.
func (s SessionStatus) Icon() string {
	switch s {
	case StatusPermission:
		// 权限确认与 agent 提问统一显示 ASK：二者语义相同——都在等用户处理。
		return "🟡 ASK"
	case StatusBusy:
		return "🔵 BUSY"
	case StatusRetry:
		return "🟠 RETRY"
	case StatusError:
		return "🔴 ERROR"
	case StatusIdle:
		return "⚪ IDLE"
	case StatusUnknown:
		return "◯ ???"
	case StatusArchived:
		return "  —"
	default:
		return "◯ ???"
	}
}

// Glyph returns only the status icon without any text label, used for the
// compact first column in the TUI (status + favorite marker). The meanings of
// each glyph are documented in the TUI Help view.
//
// 注意：所有 glyph 必须是 Emoji_Presentation 的彩色 emoji（🔵🟡🟠🔴🟢📦❔），
// 保证在任何终端都渲染为固定 2 列宽，且与 go-runewidth 的计数一致——第一列
// 用 leftAlign 按宽度填充对齐，若混入文本字形（如 ⚪/★/—/◯ 这类宽度不确定字符），
// 终端实际渲染宽度与计数不一致会导致后续列错位。
func (s SessionStatus) Glyph() string {
	switch s {
	case StatusPermission:
		return "🟡"
	case StatusBusy:
		return "🔵"
	case StatusRetry:
		return "🟠"
	case StatusError:
		return "🔴"
	case StatusIdle:
		return "🟢"
	case StatusArchived:
		return "📦"
	default:
		return "❔"
	}
}

// ---------------------------------------------------------------------------
// ViewMsg: daemon-pushed rendering data for TUI and sidebar.
// ---------------------------------------------------------------------------

// ViewMsg is broadcast by the daemon to subscribers. It contains all data
// needed to render the TUI dashboard and the OpenCode sidebar, with business
// logic (state derivation, aggregation, tree building) already applied.
type ViewMsg struct {
	Type      string        `json:"type"` // "view"
	Projects  []ViewProject `json:"projects"`
	Stats     ViewStats     `json:"stats"`
	Favorites []ViewSession `json:"favorites,omitempty"` // 预组装的收藏列表，按插入顺序
}

// ViewProject represents a project group ready for rendering.
type ViewProject struct {
	ProjectID   string        `json:"projectId"`
	Name        string        `json:"name"`
	Worktree    string        `json:"worktree"`
	TimeUpdated int64         `json:"timeUpdated"`
	RowStatus   SessionStatus `json:"rowStatus"`
	Sessions    []ViewSession `json:"sessions"`
}

// ViewSession represents a session ready for rendering.
type ViewSession struct {
	SessionID    string        `json:"sessionId"`
	Title        string        `json:"title"`
	Directory    string        `json:"directory"`
	Agent        string        `json:"agent"`
	Cost         float64       `json:"cost"`
	TimeUpdated  int64         `json:"timeUpdated"`
	TimeArchived int64         `json:"timeArchived"`
	Status       SessionStatus `json:"status"`
	RowStatus    SessionStatus `json:"rowStatus"`
	ParentID     string        `json:"parentId,omitempty"`
	HasChildren  bool          `json:"hasChildren"`
	Depth        int           `json:"depth"`
	IsFavorite   bool          `json:"isFavorite"` // 是否已收藏
	// PermSummary 是 PERMISSION 态的等待摘要（action + 资源/问题文本），
	// 供 TUI 批权限时展示。
	PermSummary string `json:"permSummary,omitempty"`
}

// ViewStats contains global aggregates for rendering.
type ViewStats struct {
	TotalSessions  int     `json:"totalSessions"`
	ActiveSessions int     `json:"activeSessions"`
	TotalCost      float64 `json:"totalCost"`
	TotalTokens    int64   `json:"totalTokens"`
	// ServerOnline 表示 daemon 是否连着 opencode v2 共享 server 的 SSE
	// 事件流（false = server 不在跑，状态来自 DB 快照）。与 TUI↔daemon
	// 的 socket 连接态是两回事。
	ServerOnline bool `json:"serverOnline"`
}
