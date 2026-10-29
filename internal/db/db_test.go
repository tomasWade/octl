package db

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/tomasWade/octl/internal/dbtest"
	"github.com/tomasWade/octl/internal/types"
)

// setupTestDB 创建 v2 schema（project/session_v2/session_message）的临时
// 数据库并灌入固定测试数据，再以只读模式打开。
func setupTestDB(t *testing.T) (*DB, string) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")

	writeDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("Failed to open DB for writing: %v", err)
	}
	if _, err := writeDB.Exec(dbtest.Schema); err != nil {
		writeDB.Close()
		t.Fatalf("Failed to create schema: %v", err)
	}

	// 固定测试数据：三个 session 分布两个 project；session-1 一问一答
	//（assistant 带 model 信息），session-2 只有 user 消息，session-3 空。
	dbtest.InsertSession(t, writeDB, dbtest.SessionSpec{
		ID: "session-1", ProjectID: "proj-1", Directory: "/test/dir1", Title: "Test Session 1",
		Cost: 1.50, TokensIn: 1000, TokensOut: 500,
		TimeCreated: 1700000000000, TimeUpdated: 1700000100000,
	})
	dbtest.InsertSession(t, writeDB, dbtest.SessionSpec{
		ID: "session-2", ProjectID: "proj-1", Directory: "/test/dir2", Title: "Test Session 2",
		Cost: 2.00, TokensIn: 1500, TokensOut: 750,
		TimeCreated: 1700000200000, TimeUpdated: 1700000300000,
	})
	dbtest.InsertSession(t, writeDB, dbtest.SessionSpec{
		ID: "session-3", ProjectID: "proj-2", Directory: "/test/dir3", Title: "Test Session 3",
		Cost: 0.50, TokensIn: 500, TokensOut: 250,
		TimeCreated: 1700000300000, TimeUpdated: 1700000400000,
	})

	dbtest.InsertMessage(t, writeDB, dbtest.MsgSpec{
		ID: "msg-1", SessionID: "session-1", Type: "user", Seq: 1,
		Texts: []string{"Hello, write some code"}, CreatedMs: 1700000001000,
	})
	dbtest.InsertMessage(t, writeDB, dbtest.MsgSpec{
		ID: "msg-2", SessionID: "session-1", Type: "assistant", Seq: 2,
		Texts: []string{"Here is the code you requested"}, CreatedMs: 1700000002000,
		CompletedMs: 1700000002500, Agent: "coder", ModelID: "gpt-4", ProviderID: "openai",
	})
	dbtest.InsertMessage(t, writeDB, dbtest.MsgSpec{
		ID: "msg-3", SessionID: "session-2", Type: "user", Seq: 1,
		Texts: []string{"Review this code please"}, CreatedMs: 1700000201000,
	})

	writeDB.Close()

	d, err := New(dbPath)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	return d, dir
}

func TestNewAndClose(t *testing.T) {
	// Create a temp DB file
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")

	// First create the DB with write access
	writeDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("Failed to open DB for writing: %v", err)
	}
	writeDB.Close()

	d, err := New(dbPath)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if d == nil {
		t.Fatal("New() returned nil DB")
	}
	if err := d.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

func TestNew_ReadOnly(t *testing.T) {
	// Test with non-existent file - modernc.org/sqlite may fail on non-existent files
	// in read-only mode, or may return empty results. Both behaviors are acceptable.
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "nonexistent.db")

	d, err := New(dbPath)
	if err != nil {
		// Expected behavior - some SQLite implementations fail on non-existent files in ro mode
		return
	}
	defer d.Close()

	// If no error, verify it returns empty results (file exists but is empty)
	sessions, err := d.ListSessions()
	if err != nil {
		// Also acceptable - query fails on empty/invalid DB
		return
	}
	if len(sessions) != 0 {
		t.Errorf("Expected 0 sessions on non-existent DB, got %d", len(sessions))
	}
}

func TestListSessions(t *testing.T) {
	d, _ := setupTestDB(t)
	defer d.Close()

	sessions, err := d.ListSessions()
	if err != nil {
		t.Fatalf("ListSessions() error = %v", err)
	}

	if len(sessions) != 3 {
		t.Errorf("Expected 3 sessions, got %d", len(sessions))
	}

	// Check first session (most recent by time_created DESC: session-3 at 1700000300000)
	if sessions[0].ID != "session-3" {
		t.Errorf("Expected first session ID to be session-3, got %s", sessions[0].ID)
	}

	// Verify message count is computed
	// session-1 has 2 messages, session-2 has 1 message, session-3 has 0 messages
	if sessions[0].MessageCount != 0 {
		t.Errorf("Expected session-3 to have 0 messages, got %d", sessions[0].MessageCount)
	}
	if sessions[1].MessageCount != 1 {
		t.Errorf("Expected session-2 to have 1 message, got %d", sessions[1].MessageCount)
	}
	if sessions[2].MessageCount != 2 {
		t.Errorf("Expected session-1 to have 2 messages, got %d", sessions[2].MessageCount)
	}
}

func TestGetSession(t *testing.T) {
	d, _ := setupTestDB(t)
	defer d.Close()

	session, err := d.GetSession("session-1")
	if err != nil {
		t.Fatalf("GetSession() error = %v", err)
	}

	if session.ID != "session-1" {
		t.Errorf("Expected ID 'session-1', got '%s'", session.ID)
	}
	if session.Title != "Test Session 1" {
		t.Errorf("Expected Title 'Test Session 1', got '%s'", session.Title)
	}
	if session.Cost != 1.50 {
		t.Errorf("Expected Cost 1.50, got %f", session.Cost)
	}
}

func TestGetSession_NotFound(t *testing.T) {
	d, _ := setupTestDB(t)
	defer d.Close()

	_, err := d.GetSession("nonexistent")
	if err == nil {
		t.Error("Expected error for non-existent session")
	}
	if err != ErrSessionNotFound {
		t.Errorf("Expected ErrSessionNotFound, got %v", err)
	}
}

func TestGetSessionStats(t *testing.T) {
	d, _ := setupTestDB(t)
	defer d.Close()

	stats, err := d.GetSessionStats()
	if err != nil {
		t.Fatalf("GetSessionStats() error = %v", err)
	}

	if stats.TotalSessions != 3 {
		t.Errorf("Expected TotalSessions 3, got %d", stats.TotalSessions)
	}
	if stats.ActiveSessions != 3 {
		t.Errorf("Expected ActiveSessions 3, got %d", stats.ActiveSessions)
	}
	if stats.TotalCost != 4.00 {
		t.Errorf("Expected TotalCost 4.00, got %f", stats.TotalCost)
	}
	if stats.TotalTokensInput != 3000 {
		t.Errorf("Expected TotalTokensInput 3000, got %d", stats.TotalTokensInput)
	}
}

// TestGetModelUsage：v2 的模型归属来自每条线最后一条 assistant 消息的
// model 字段（session_v2.model 实际为空）。session-1 的末条 assistant
// 是 gpt-4/openai；session-2/session-3 没有 assistant 消息 → unknown。
func TestGetModelUsage(t *testing.T) {
	d, _ := setupTestDB(t)
	defer d.Close()

	usages, err := d.GetModelUsage()
	if err != nil {
		t.Fatalf("GetModelUsage() error = %v", err)
	}

	if len(usages) != 2 {
		t.Fatalf("Expected 2 model usages (gpt-4 + unknown), got %d", len(usages))
	}

	var gpt4Usage *types.ModelUsage
	var unknownUsage *types.ModelUsage
	for i := range usages {
		switch usages[i].ModelID {
		case "gpt-4":
			gpt4Usage = &usages[i]
		case "unknown":
			unknownUsage = &usages[i]
		}
	}
	if gpt4Usage == nil {
		t.Fatal("Expected to find gpt-4 usage")
	}
	// gpt-4 只有 session-1（1000 + 500）
	if gpt4Usage.TokenCount != 1500 {
		t.Errorf("Expected gpt-4 TokenCount 1500, got %d", gpt4Usage.TokenCount)
	}
	if unknownUsage == nil {
		t.Fatal("Expected to find unknown usage (sessions without assistant messages)")
	}
	// unknown = session-2 (1500+750) + session-3 (500+250)
	if unknownUsage.TokenCount != 3000 {
		t.Errorf("Expected unknown TokenCount 3000, got %d", unknownUsage.TokenCount)
	}
}

func TestClose_EmptyDB(t *testing.T) {
	// Test closing a nil DB doesn't panic
	d := &DB{}
	if err := d.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
}

func TestListSessions_Empty(t *testing.T) {
	// Create empty database with full schema
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "empty.db")

	writeDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("Failed to open DB: %v", err)
	}
	if _, err := writeDB.Exec(dbtest.Schema); err != nil {
		writeDB.Close()
		t.Fatalf("Failed to create schema: %v", err)
	}
	writeDB.Close()

	d, err := New(dbPath)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer d.Close()

	sessions, err := d.ListSessions()
	if err != nil {
		t.Fatalf("ListSessions() error = %v", err)
	}

	if len(sessions) != 0 {
		t.Errorf("Expected 0 sessions, got %d", len(sessions))
	}
}

func TestGetSessionStats_Empty(t *testing.T) {
	// Create empty database with full schema
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "empty.db")

	writeDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("Failed to open DB: %v", err)
	}
	if _, err := writeDB.Exec(dbtest.Schema); err != nil {
		writeDB.Close()
		t.Fatalf("Failed to create schema: %v", err)
	}
	writeDB.Close()

	d, err := New(dbPath)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer d.Close()

	stats, err := d.GetSessionStats()
	if err != nil {
		t.Fatalf("GetSessionStats() error = %v", err)
	}

	if stats.TotalSessions != 0 {
		t.Errorf("Expected TotalSessions 0, got %d", stats.TotalSessions)
	}
	if stats.TotalCost != 0 {
		t.Errorf("Expected TotalCost 0, got %f", stats.TotalCost)
	}
}

// TestGetSessionMessages：user/assistant 各展开为一条部件；v2 PartID 为
// 合成 ID（消息ID#content下标）。
func TestGetSessionMessages(t *testing.T) {
	d, _ := setupTestDB(t)
	defer d.Close()

	parts, err := d.GetSessionMessages("session-1")
	if err != nil {
		t.Fatalf("GetSessionMessages() error = %v", err)
	}

	if len(parts) != 2 {
		t.Fatalf("Expected 2 message parts, got %d", len(parts))
	}

	// Verify ordering by time_created ASC (oldest first)
	if parts[0].PartID != "msg-1#0" {
		t.Errorf("Expected first part to be msg-1#0 (time_created 1700000001000), got %s", parts[0].PartID)
	}
	if parts[1].PartID != "msg-2#0" {
		t.Errorf("Expected second part to be msg-2#0 (time_created 1700000002000), got %s", parts[1].PartID)
	}

	// Verify role from message type
	if parts[0].Role != "user" {
		t.Errorf("Expected msg-1#0 role 'user', got %q", parts[0].Role)
	}
	if parts[1].Role != "assistant" {
		t.Errorf("Expected msg-2#0 role 'assistant', got %q", parts[1].Role)
	}

	// Verify text extraction
	if parts[0].Text != "Hello, write some code" {
		t.Errorf("Expected msg-1 text %q, got %q", "Hello, write some code", parts[0].Text)
	}
	if parts[1].Text != "Here is the code you requested" {
		t.Errorf("Expected msg-2 text %q, got %q", "Here is the code you requested", parts[1].Text)
	}

	// Verify session ID is populated on every part
	for i, p := range parts {
		if p.SessionID != "session-1" {
			t.Errorf("parts[%d] SessionID = %q, want 'session-1'", i, p.SessionID)
		}
	}
}

func TestGetSessionMessages_NotFound(t *testing.T) {
	d, _ := setupTestDB(t)
	defer d.Close()

	parts, err := d.GetSessionMessages("nonexistent-session")
	if err != nil {
		t.Fatalf("GetSessionMessages() error = %v", err)
	}
	if len(parts) != 0 {
		t.Errorf("Expected 0 message parts for nonexistent session, got %d", len(parts))
	}
}

func TestGetSessionMessages_Empty(t *testing.T) {
	d, _ := setupTestDB(t)
	defer d.Close()

	// session-3 has no messages
	parts, err := d.GetSessionMessages("session-3")
	if err != nil {
		t.Fatalf("GetSessionMessages() error = %v", err)
	}
	if len(parts) != 0 {
		t.Errorf("Expected 0 message parts for session-3, got %d", len(parts))
	}
}

func TestGetSessionMessages_Ordering(t *testing.T) {
	d, _ := setupTestDB(t)
	defer d.Close()

	parts, err := d.GetSessionMessages("session-1")
	if err != nil {
		t.Fatalf("GetSessionMessages() error = %v", err)
	}

	// Verify strict ascending order by time_created
	if len(parts) >= 2 {
		if parts[0].TimeCreated >= parts[1].TimeCreated {
			t.Errorf("Expected ascending order by time_created: parts[0].TimeCreated (%d) < parts[1].TimeCreated (%d)",
				parts[0].TimeCreated, parts[1].TimeCreated)
		}
	}
}

// TestGetSessionMessages_IdleMarkerExcluded：idle 标记不是对话内容，
// 不应出现在消息序列里。
func TestGetSessionMessages_IdleMarkerExcluded(t *testing.T) {
	d, dir := setupTestDB(t)
	defer d.Close()

	writeDB, err := sql.Open("sqlite", filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer writeDB.Close()
	dbtest.InsertMessage(t, writeDB, dbtest.MsgSpec{
		ID: "msg-idle", SessionID: "session-1", Type: "idle", Seq: 3,
		CreatedMs: 1700000003000, IdleOutcome: "succeeded",
	})

	parts, err := d.GetSessionMessages("session-1")
	if err != nil {
		t.Fatalf("GetSessionMessages() error = %v", err)
	}
	if len(parts) != 2 {
		t.Fatalf("idle marker must be excluded; got %d parts", len(parts))
	}
}

// TestGetSessionMessages_AssistantMultiContent：assistant 的 content 数组
// 逐元素展开（reasoning + text 各成一条部件，顺序保持）。
func TestGetSessionMessages_AssistantMultiContent(t *testing.T) {
	d, dir := setupTestDB(t)
	defer d.Close()

	writeDB, err := sql.Open("sqlite", filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer writeDB.Close()
	dbtest.InsertMessage(t, writeDB, dbtest.MsgSpec{
		ID: "msg-multi", SessionID: "session-2", Type: "assistant", Seq: 2,
		Texts: []string{"final answer"}, Reasonings: []string{"thinking..."},
		CreatedMs: 1700000202000, CompletedMs: 1700000202500,
	})

	parts, err := d.GetSessionMessages("session-2")
	if err != nil {
		t.Fatalf("GetSessionMessages() error = %v", err)
	}
	if len(parts) != 3 {
		t.Fatalf("Expected 3 parts (user + reasoning + text), got %d", len(parts))
	}
	if parts[1].Text != "final answer" || parts[2].Text != "thinking..." {
		t.Errorf("content order not preserved: %q then %q", parts[1].Text, parts[2].Text)
	}
}
