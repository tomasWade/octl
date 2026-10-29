// Package dbtest 提供 opencode v2 库的测试夹具：v2 schema DDL 与
// session_message 行构建 helper。供 internal/db、internal/daemon、
// internal/manage 的测试统一使用，避免各包手写 schema 漂移。
package dbtest

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"
)

// Schema 是 opencode v2 库（v2.2.0 实测）中 octl 读取所需表的子集：
// project / session_v2 / session_message。
const Schema = `
	CREATE TABLE IF NOT EXISTS project (
		id TEXT PRIMARY KEY,
		worktree TEXT,
		vcs TEXT,
		name TEXT,
		time_created INTEGER DEFAULT 0,
		time_updated INTEGER DEFAULT 0
	);
	CREATE TABLE IF NOT EXISTS session_v2 (
		id TEXT PRIMARY KEY,
		project_id TEXT,
		parent_id TEXT,
		fork_session_id TEXT,
		fork_boundary TEXT,
		slug TEXT DEFAULT '',
		directory TEXT DEFAULT '',
		path TEXT,
		title TEXT,
		version TEXT DEFAULT '',
		share_url TEXT,
		summary_additions INTEGER,
		summary_deletions INTEGER,
		summary_files INTEGER,
		summary_diffs TEXT,
		metadata TEXT,
		cost REAL DEFAULT 0,
		tokens_input INTEGER DEFAULT 0,
		tokens_output INTEGER DEFAULT 0,
		tokens_reasoning INTEGER DEFAULT 0,
		tokens_cache_read INTEGER DEFAULT 0,
		tokens_cache_write INTEGER DEFAULT 0,
		revert TEXT,
		permission TEXT,
		agent TEXT DEFAULT '',
		model TEXT DEFAULT '',
		workspace_id TEXT,
		time_created INTEGER DEFAULT 0,
		time_updated INTEGER DEFAULT 0,
		time_idle INTEGER,
		time_viewed INTEGER,
		idle_outcome TEXT,
		time_compacting INTEGER DEFAULT 0,
		time_archived INTEGER,
		time_suspended INTEGER,
		resume_attempts INTEGER DEFAULT 0
	);
	CREATE TABLE IF NOT EXISTS session_message (
		id TEXT PRIMARY KEY,
		session_id TEXT,
		type TEXT,
		seq INTEGER DEFAULT 0,
		time_created INTEGER DEFAULT 0,
		time_updated INTEGER DEFAULT 0,
		data TEXT
	);
	CREATE INDEX IF NOT EXISTS session_message_session_seq_idx
		ON session_message (session_id, seq);
`

// MustExec 执行 SQL，失败即 t.Fatal。
func MustExec(t *testing.T, wdb *sql.DB, query string, args ...interface{}) {
	t.Helper()
	if _, err := wdb.Exec(query, args...); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

// SessionSpec 是 InsertSession 的输入；零值字段取安全默认。
type SessionSpec struct {
	ID           string
	ProjectID    string
	ParentID     string
	Title        string
	Directory    string
	Slug         string
	Version      string
	Agent        string
	Model        string
	Cost         float64
	TokensIn     int64
	TokensOut    int64
	TimeCreated  int64
	TimeUpdated  int64
	TimeIdle     int64
	IdleOutcome  string
	TimeArchived int64
}

// InsertSession 插入一条 session_v2 行（title/version/directory 等空值
// 转安全默认，NOT NULL 列不缺省）。
func InsertSession(t *testing.T, wdb *sql.DB, s SessionSpec) {
	t.Helper()
	directory := s.Directory
	if directory == "" {
		directory = "/test/dir"
	}
	slug := s.Slug
	if slug == "" {
		slug = s.ID
	}
	title := s.Title
	if title == "" {
		title = s.ID
	}
	version := s.Version
	if version == "" {
		version = "2.2.0"
	}
	MustExec(t, wdb, `INSERT INTO session_v2
		(id, project_id, parent_id, slug, directory, title, version, agent, model,
		 cost, tokens_input, tokens_output,
		 time_created, time_updated, time_idle, idle_outcome, time_archived)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		s.ID, s.ProjectID, s.ParentID, slug, directory, title, version, s.Agent, s.Model,
		s.Cost, s.TokensIn, s.TokensOut,
		s.TimeCreated, s.TimeUpdated, nullInt(s.TimeIdle), s.IdleOutcome, nullInt(s.TimeArchived))
}

func nullInt(v int64) interface{} {
	if v == 0 {
		return nil
	}
	return v
}

// MsgSpec 是 InsertMessage 的输入：按 Type 构造 v2 的 data JSON。
type MsgSpec struct {
	ID        string
	SessionID string
	Type      string // user | assistant | synthetic | idle | ...
	Seq       int
	CreatedMs int64
	UpdatedMs int64
	// Texts：user/synthetic 消息取 Texts[0] 作 $.text 平铺字段；
	// assistant 消息逐条映射为 content 数组的 {type:"text"} 元素。
	Texts []string
	// Reasonings 追加为 assistant content 的 {type:"reasoning"} 元素
	// （排在 Texts 之后，模拟真实生成顺序可由调用方交错控制——
	// 简化场景直接全部置后）。
	Reasonings []string
	// CompletedMs：assistant 消息的 time.completed；0 表示未完成
	// （流式生成中，derive 应判 BUSY）。
	CompletedMs int64
	// Agent / ModelID / ProviderID 只对 assistant 有意义。
	Agent      string
	ModelID    string
	ProviderID string
	// IdleOutcome：type=idle 时的 outcome 字段。
	IdleOutcome string
}

// BuildDataJSON 按 Type 构造 session_message.data 的 JSON 文本。
func (m MsgSpec) BuildDataJSON() string {
	switch m.Type {
	case "user", "synthetic":
		text := ""
		if len(m.Texts) > 0 {
			text = m.Texts[0]
		}
		b, _ := json.Marshal(map[string]interface{}{
			"time": map[string]interface{}{"created": m.CreatedMs},
			"text": text,
		})
		return string(b)
	case "assistant":
		content := make([]map[string]string, 0, len(m.Texts)+len(m.Reasonings))
		for _, txt := range m.Texts {
			content = append(content, map[string]string{"type": "text", "text": txt})
		}
		for _, txt := range m.Reasonings {
			content = append(content, map[string]string{"type": "reasoning", "text": txt})
		}
		timeObj := map[string]interface{}{"created": m.CreatedMs}
		if m.CompletedMs != 0 {
			timeObj["streamed"] = m.CompletedMs
			timeObj["completed"] = m.CompletedMs
		}
		model := map[string]interface{}{}
		if m.ModelID != "" || m.ProviderID != "" {
			model = map[string]interface{}{"id": m.ModelID, "providerID": m.ProviderID}
		}
		b, _ := json.Marshal(map[string]interface{}{
			"time":    timeObj,
			"agent":   m.Agent,
			"model":   model,
			"content": content,
		})
		return string(b)
	case "idle":
		outcome := m.IdleOutcome
		if outcome == "" {
			outcome = "succeeded"
		}
		b, _ := json.Marshal(map[string]interface{}{
			"time":    map[string]interface{}{"created": m.CreatedMs},
			"outcome": outcome,
		})
		return string(b)
	default:
		b, _ := json.Marshal(map[string]interface{}{"time": map[string]interface{}{"created": m.CreatedMs}})
		return string(b)
	}
}

// InsertMessage 插入一条 session_message 行（UpdatedMs 为 0 时回退
// CreatedMs——真实库流式期间 time_updated 持续前进）。
func InsertMessage(t *testing.T, wdb *sql.DB, m MsgSpec) {
	t.Helper()
	updated := m.UpdatedMs
	if updated == 0 {
		updated = m.CreatedMs
	}
	MustExec(t, wdb, `INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data)
		VALUES (?,?,?,?,?,?,?)`,
		m.ID, m.SessionID, m.Type, m.Seq, m.CreatedMs, updated, m.BuildDataJSON())
}

// InsertMessageNoT 是 InsertMessage 的非 testing 版本（daemon 包的
// seed helper 不持有 *testing.T）。
func InsertMessageNoT(wdb *sql.DB, m MsgSpec) error {
	updated := m.UpdatedMs
	if updated == 0 {
		updated = m.CreatedMs
	}
	_, err := wdb.Exec(`INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data)
		VALUES (?,?,?,?,?,?,?)`,
		m.ID, m.SessionID, m.Type, m.Seq, m.CreatedMs, updated, m.BuildDataJSON())
	if err != nil {
		return fmt.Errorf("insert message %s: %w", m.ID, err)
	}
	return nil
}
