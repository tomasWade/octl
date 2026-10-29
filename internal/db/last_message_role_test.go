package db

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/tomasWade/octl/internal/dbtest"
)

func TestGetLastMessageRoleCompleted_LastMessage(t *testing.T) {
	d, _ := setupTestDB(t)
	defer d.Close()

	// session-1 has 2 messages:
	//   msg-1 (role "user",      time_created 1700000001000)
	//   msg-2 (role "assistant", time_created 1700000002000)
	// The most recent message by time_created should be "assistant"
	role, _, err := d.GetLastMessageRoleCompleted("session-1")
	if err != nil {
		t.Fatalf("GetLastMessageRoleCompleted() error = %v", err)
	}
	if role != "assistant" {
		t.Errorf("Expected role 'assistant', got %q", role)
	}
}

func TestGetLastMessageRoleCompleted_User(t *testing.T) {
	d, _ := setupTestDB(t)
	defer d.Close()

	// session-2 has 1 message: msg-3 (role "user", time_created 1700000201000)
	role, _, err := d.GetLastMessageRoleCompleted("session-2")
	if err != nil {
		t.Fatalf("GetLastMessageRoleCompleted() error = %v", err)
	}
	if role != "user" {
		t.Errorf("Expected role 'user', got %q", role)
	}
}

func TestGetLastMessageRoleCompleted_NoMessages(t *testing.T) {
	d, _ := setupTestDB(t)
	defer d.Close()

	// session-3 has no messages — should return "" with nil error
	role, completed, err := d.GetLastMessageRoleCompleted("session-3")
	if err != nil {
		t.Fatalf("GetLastMessageRoleCompleted() error = %v", err)
	}
	if role != "" {
		t.Errorf("Expected empty role for session with no messages, got %q", role)
	}
	if completed != 0 {
		t.Errorf("Expected 0 completed for session with no messages, got %d", completed)
	}
}

func TestGetLastMessageRoleCompleted_NonExistentSession(t *testing.T) {
	d, _ := setupTestDB(t)
	defer d.Close()

	// A session ID that doesn't exist at all — should return "" with nil error
	role, completed, err := d.GetLastMessageRoleCompleted("does-not-exist")
	if err != nil {
		t.Fatalf("GetLastMessageRoleCompleted() error = %v", err)
	}
	if role != "" {
		t.Errorf("Expected empty role for non-existent session, got %q", role)
	}
	if completed != 0 {
		t.Errorf("Expected 0 completed for non-existent session, got %d", completed)
	}
}

func TestGetLastMessageRoleCompleted_Ordering(t *testing.T) {
	d, _ := setupTestDB(t)
	defer d.Close()

	// Verify that with multiple messages, the one with the highest time_created wins.
	// session-1 has msg-1 (user, 1700000001000) and msg-2 (assistant, 1700000002000).
	// msg-2 is newer, so the result should be "assistant" — this confirms ordering matters.
	role, _, err := d.GetLastMessageRoleCompleted("session-1")
	if err != nil {
		t.Fatalf("GetLastMessageRoleCompleted() error = %v", err)
	}
	if role != "assistant" {
		t.Errorf("Expected 'assistant' (most recent by time_created), got %q", role)
	}
}

func TestGetLastMessageRoleCompleted_MissingCompleted(t *testing.T) {
	d, dir := setupTestDB(t)
	defer d.Close()

	// v2 里流式生成中的 assistant 消息没有 time.completed——
	// 补一个未完成末条消息的 session 验证 completedMs 为 0。
	wdb, err := sql.Open("sqlite", filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("open writable DB: %v", err)
	}
	dbtest.InsertSession(t, wdb, dbtest.SessionSpec{
		ID: "session-wip", ProjectID: "proj-1", Directory: "/test/wip", Title: "WIP Session",
		TimeCreated: 1700000500000, TimeUpdated: 1700000600000,
	})
	dbtest.InsertMessage(t, wdb, dbtest.MsgSpec{
		ID: "msg-wip", SessionID: "session-wip", Type: "assistant", Seq: 1,
		Texts: []string{"still streaming"}, CreatedMs: 1700000501000,
		// CompletedMs 为 0 → 未完成
	})
	wdb.Close()

	_, completed, err := d.GetLastMessageRoleCompleted("session-wip")
	if err != nil {
		t.Fatalf("GetLastMessageRoleCompleted() error = %v", err)
	}
	if completed != 0 {
		t.Errorf("Expected 0 completed for in-progress message, got %d", completed)
	}
}

func TestGetLastMessageRoleCompleted_WithCompleted(t *testing.T) {
	d, dir := setupTestDB(t)
	defer d.Close()

	// Add a session whose last assistant message has time.completed,
	// via a separate writable connection (setupTestDB's own is closed).
	wdb, err := sql.Open("sqlite", filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("open writable DB: %v", err)
	}
	dbtest.InsertSession(t, wdb, dbtest.SessionSpec{
		ID: "session-done", ProjectID: "proj-1", Directory: "/test/done", Title: "Done Session",
		TimeCreated: 1700000500000, TimeUpdated: 1700000600000,
	})
	dbtest.InsertMessage(t, wdb, dbtest.MsgSpec{
		ID: "msg-done", SessionID: "session-done", Type: "assistant", Seq: 1,
		Texts: []string{"all done"}, CreatedMs: 1700000501000,
		CompletedMs: 1700000509000,
	})
	wdb.Close()

	role, completed, err := d.GetLastMessageRoleCompleted("session-done")
	if err != nil {
		t.Fatalf("GetLastMessageRoleCompleted() error = %v", err)
	}
	if role != "assistant" {
		t.Errorf("Expected role 'assistant', got %q", role)
	}
	if completed != 1700000509000 {
		t.Errorf("Expected completed 1700000509000, got %d", completed)
	}
}
