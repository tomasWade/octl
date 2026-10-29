// Package daemon provides integration tests for the v2 event pipeline:
// SSE 负载（processEvent 直灌）→ 状态机 → snapshotCh / view 输出。
// v2 起 socket 连接只接受订阅者，事件来自 opencode 共享 server 的 SSE 流
// （occlient.SubscribeEvents → eventCh → processEvent）。
package daemon

import (
	"database/sql"
	"encoding/json"
	"net"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/tomasWade/octl/internal/dbtest"
)

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// waitForSocket polls the Unix socket until it accepts connections or the
// deadline expires.
func waitForSocket(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.After(timeout)
	for {
		conn, err := net.DialTimeout("unix", path, 50*time.Millisecond)
		if err == nil {
			conn.Close()
			return
		}
		select {
		case <-deadline:
			t.Fatalf("socket %s not ready within %v", path, timeout)
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// feedEvent 构造 v2 SSE 事件信封（{"type","data":{...}}）并送入 eventCh——
// 与 occlient.SubscribeEvents 的投递路径完全一致（Run 循环消费后推送
// snapshot/view）。
func feedEvent(t *testing.T, sm *StateManager, typ string, data map[string]interface{}) {
	t.Helper()
	evt := map[string]interface{}{"type": typ, "data": data}
	raw, err := json.Marshal(evt)
	if err != nil {
		t.Fatalf("marshal event: %v", err)
	}
	select {
	case sm.eventCh <- raw:
	case <-time.After(2 * time.Second):
		t.Fatalf("eventCh full or not consumed (daemon not running?)")
	}
}

// waitState 循环读取 snapshot 直到目标 session 出现且满足 match 条件。
func waitState(t *testing.T, ch <-chan []SessionState, id string, timeout time.Duration, match func(*SessionState) bool) *SessionState {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case snap := <-ch:
			if st := findState(snap, id); st != nil && match(st) {
				return st
			}
		case <-deadline:
			t.Fatalf("timed out waiting for session %s to satisfy condition (%v)", id, timeout)
			return nil
		}
	}
}

// waitStateGone 循环读取 snapshot 直到目标 session 从帧中消失。
func waitStateGone(t *testing.T, ch <-chan []SessionState, id string, timeout time.Duration) {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case snap := <-ch:
			if findState(snap, id) == nil {
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for session %s to disappear (%v)", id, timeout)
			return
		}
	}
}

// drainSnapshots drains all currently-buffered snapshots without blocking.
func drainSnapshots(ch <-chan []SessionState) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

// findState looks up a session by ID in a snapshot slice. Returns nil when
// the session is absent (e.g. deleted or not yet created).
func findState(snapshot []SessionState, id string) *SessionState {
	for i := range snapshot {
		if snapshot[i].SessionID == id {
			return &snapshot[i]
		}
	}
	return nil
}

// newIntegrationSM creates a StateManager for integration tests, backed by
// an empty temporary database and a Unix socket in a temp directory.
func newIntegrationSM(t *testing.T) (*StateManager, string, func()) {
	t.Helper()
	tmpDir := t.TempDir()
	sockPath := filepath.Join(tmpDir, "octl-int.sock")
	database := setupDBWithData(t, nil)

	sm := NewStateManagerWithSocket(database, sockPath)
	cleanup := func() {
		sm.Close()
		database.Close()
	}
	return sm, sockPath, cleanup
}

// ---------------------------------------------------------------------------
// Integration tests（v2 事件 → 状态机 → snapshot）
// ---------------------------------------------------------------------------

// TestIntegration_ExecutionStartedBusy：session.execution.started → BUSY。
func TestIntegration_ExecutionStartedBusy(t *testing.T) {
	sm, _, cleanup := newIntegrationSM(t)
	defer cleanup()

	go sm.Run()
	time.Sleep(50 * time.Millisecond)
	drainSnapshots(sm.SnapshotCh())

	feedEvent(t, sm, "session.execution.started", map[string]interface{}{
		"sessionID": "test1",
	})

	state := waitState(t, sm.SnapshotCh(), "test1", time.Second, func(*SessionState) bool { return true })
	if state.Status != StatusBusy {
		t.Errorf("Status = %q, want %q", state.Status, StatusBusy)
	}
	if state.Source != SourceEvent {
		t.Errorf("Source = %q, want %q", state.Source, SourceEvent)
	}
}

// TestIntegration_ExecutionSucceededIdle：succeeded → IDLE。
func TestIntegration_ExecutionSucceededIdle(t *testing.T) {
	sm, _, cleanup := newIntegrationSM(t)
	defer cleanup()

	go sm.Run()
	time.Sleep(50 * time.Millisecond)
	drainSnapshots(sm.SnapshotCh())

	feedEvent(t, sm, "session.execution.succeeded", map[string]interface{}{
		"sessionID": "idle-session",
	})

	state := waitState(t, sm.SnapshotCh(), "idle-session", time.Second, func(*SessionState) bool { return true })
	if state.Status != StatusIdle {
		t.Errorf("Status = %q, want %q", state.Status, StatusIdle)
	}
	if state.Source != SourceEvent {
		t.Errorf("Source = %q, want %q", state.Source, SourceEvent)
	}
}

// TestIntegration_PermissionAsked：permission.asked → PERMISSION，
// PermRequestID/PermType/PermTitle 来自 v2 载荷。
func TestIntegration_PermissionAsked(t *testing.T) {
	sm, _, cleanup := newIntegrationSM(t)
	defer cleanup()

	go sm.Run()
	time.Sleep(50 * time.Millisecond)
	drainSnapshots(sm.SnapshotCh())

	feedEvent(t, sm, "permission.asked", map[string]interface{}{
		"id":        "per_123",
		"sessionID": "perm-session",
		"action":    "shell",
		"resources": []string{"git push"},
	})

	state := waitState(t, sm.SnapshotCh(), "perm-session", time.Second, func(*SessionState) bool { return true })
	if state.Status != StatusPermission {
		t.Errorf("Status = %q, want %q", state.Status, StatusPermission)
	}
	if state.PermType != "shell" {
		t.Errorf("PermType = %q, want %q", state.PermType, "shell")
	}
	if state.PermTitle != "git push" {
		t.Errorf("PermTitle = %q, want %q", state.PermTitle, "git push")
	}
	if state.PermRequestID != "per_123" {
		t.Errorf("PermRequestID = %q, want per_123", state.PermRequestID)
	}
}

// TestIntegration_PermissionRepliedBackToBusy：replied → BUSY 且权限字段清空。
func TestIntegration_PermissionRepliedBackToBusy(t *testing.T) {
	sm, _, cleanup := newIntegrationSM(t)
	defer cleanup()

	go sm.Run()
	time.Sleep(50 * time.Millisecond)
	drainSnapshots(sm.SnapshotCh())

	feedEvent(t, sm, "permission.asked", map[string]interface{}{
		"id":        "per_456",
		"sessionID": "perm-r",
		"action":    "edit",
		"resources": []string{"src/main.go"},
	})
	waitState(t, sm.SnapshotCh(), "perm-r", time.Second, func(s *SessionState) bool {
		return s.Status == StatusPermission
	})

	feedEvent(t, sm, "permission.replied", map[string]interface{}{
		"sessionID": "perm-r",
		"requestID": "per_456",
		"reply":     "once",
	})

	state := waitState(t, sm.SnapshotCh(), "perm-r", time.Second, func(s *SessionState) bool {
		return s.Status == StatusBusy
	})
	if state.PermType != "" || state.PermTitle != "" || state.PermRequestID != "" {
		t.Errorf("permission fields not cleared: %+v", state)
	}
}

// TestIntegration_ExecutionFailedError：failed → ERROR 且带错误信息。
func TestIntegration_ExecutionFailedError(t *testing.T) {
	sm, _, cleanup := newIntegrationSM(t)
	defer cleanup()

	go sm.Run()
	time.Sleep(50 * time.Millisecond)
	drainSnapshots(sm.SnapshotCh())

	feedEvent(t, sm, "session.execution.failed", map[string]interface{}{
		"sessionID": "err-session",
		"error":     "connection timeout",
	})

	state := waitState(t, sm.SnapshotCh(), "err-session", time.Second, func(*SessionState) bool { return true })
	if state.Status != StatusError {
		t.Errorf("Status = %q, want %q", state.Status, StatusError)
	}
	if state.ErrorMsg != "connection timeout" {
		t.Errorf("ErrorMsg = %q, want %q", state.ErrorMsg, "connection timeout")
	}
}

// TestIntegration_FormCreatedPermission：form.created（question 等价物）→
// PERMISSION，问题文本与选项捕获进 Question* 字段。
func TestIntegration_FormCreatedPermission(t *testing.T) {
	sm, _, cleanup := newIntegrationSM(t)
	defer cleanup()

	go sm.Run()
	time.Sleep(50 * time.Millisecond)
	drainSnapshots(sm.SnapshotCh())

	feedEvent(t, sm, "form.created", map[string]interface{}{
		"id":        "frm_1",
		"sessionID": "form-session",
		"title":     "选个方案",
		"fields": []map[string]interface{}{
			{
				"key":   "plan",
				"type":  "select",
				"title": "用哪个分支",
				"options": []map[string]string{
					{"value": "a", "label": "方案A"},
					{"value": "b", "label": "方案B"},
				},
			},
		},
	})

	state := waitState(t, sm.SnapshotCh(), "form-session", time.Second, func(*SessionState) bool { return true })
	if state.Status != StatusPermission {
		t.Errorf("Status = %q, want %q", state.Status, StatusPermission)
	}
	if state.QuestionID != "frm_1" {
		t.Errorf("QuestionID = %q, want frm_1", state.QuestionID)
	}
	if state.QuestionText != "选个方案：用哪个分支" {
		t.Errorf("QuestionText = %q", state.QuestionText)
	}
	if len(state.QuestionOptions) != 2 || state.QuestionOptions[0] != "方案A" {
		t.Errorf("QuestionOptions = %v", state.QuestionOptions)
	}
}

// TestIntegration_SessionDeleted：created 建条目、deleted 删条目。
func TestIntegration_SessionDeleted(t *testing.T) {
	sm, _, cleanup := newIntegrationSM(t)
	defer cleanup()

	go sm.Run()
	time.Sleep(50 * time.Millisecond)
	drainSnapshots(sm.SnapshotCh())

	feedEvent(t, sm, "session.created", map[string]interface{}{
		"sessionID": "del-session",
		"projectID": "proj-d",
	})

	state := waitState(t, sm.SnapshotCh(), "del-session", time.Second, func(*SessionState) bool { return true })
	if state.Status != StatusIdle {
		t.Errorf("created Status = %q, want IDLE", state.Status)
	}

	feedEvent(t, sm, "session.deleted", map[string]interface{}{
		"sessionID": "del-session",
	})

	waitStateGone(t, sm.SnapshotCh(), "del-session", time.Second)
}

// TestIntegration_MultipleEventsSameSession：succeeded → started，最终 BUSY。
func TestIntegration_MultipleEventsSameSession(t *testing.T) {
	sm, _, cleanup := newIntegrationSM(t)
	defer cleanup()

	go sm.Run()
	time.Sleep(50 * time.Millisecond)
	drainSnapshots(sm.SnapshotCh())

	feedEvent(t, sm, "session.execution.succeeded", map[string]interface{}{
		"sessionID": "multi",
	})
	waitState(t, sm.SnapshotCh(), "multi", time.Second, func(s *SessionState) bool {
		return s.Status == StatusIdle
	})

	feedEvent(t, sm, "session.execution.started", map[string]interface{}{
		"sessionID": "multi",
	})
	waitState(t, sm.SnapshotCh(), "multi", time.Second, func(s *SessionState) bool {
		return s.Status == StatusBusy
	})
}

// TestIntegration_MultipleSessions：不同 session 的事件在 snapshot 中并存。
func TestIntegration_MultipleSessions(t *testing.T) {
	sm, _, cleanup := newIntegrationSM(t)
	defer cleanup()

	go sm.Run()
	time.Sleep(50 * time.Millisecond)
	drainSnapshots(sm.SnapshotCh())

	feedEvent(t, sm, "session.execution.started", map[string]interface{}{
		"sessionID": "session-a",
	})
	feedEvent(t, sm, "session.execution.succeeded", map[string]interface{}{
		"sessionID": "session-b",
	})

	deadline := time.After(2 * time.Second)
	for {
		var stateA, stateB *SessionState
		select {
		case snap := <-sm.SnapshotCh():
			stateA = findState(snap, "session-a")
			stateB = findState(snap, "session-b")
		case <-deadline:
			t.Fatalf("timed out waiting for session-a(BUSY) and session-b(IDLE)")
		}
		if stateA != nil && stateA.Status == StatusBusy && stateB != nil && stateB.Status == StatusIdle {
			return
		}
	}
}

// TestDaemon_ListSessionsOverSocket verifies that a client can request the
// sidebar session list over the Unix socket and receive a populated response.
func TestDaemon_ListSessionsOverSocket(t *testing.T) {
	database := setupDBWithData(t, func(wdb *sql.DB) {
		dbtest.MustExec(t, wdb, `INSERT INTO project (id, worktree, vcs, name, time_created, time_updated)
			VALUES ('global', '/home/user', '', 'global', 1, 1000)`)
		dbtest.InsertSession(t, wdb, dbtest.SessionSpec{
			ID: "ses_root", ProjectID: "global", Directory: "/home/user", Title: "Root Session",
			TimeCreated: 1, TimeUpdated: 2000,
		})
	})
	defer database.Close()

	sockPath := filepath.Join(t.TempDir(), "octl.sock")
	sm := NewStateManagerWithSocket(database, sockPath)

	errCh := make(chan error, 1)
	go func() {
		errCh <- sm.Run()
	}()

	// Wait for listener to start.
	time.Sleep(100 * time.Millisecond)

	client := NewSocketClientWithSocket(sockPath)
	if err := client.Connect(); err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer client.Close()

	if err := client.Subscribe(); err != nil {
		t.Fatalf("subscribe: %v", err)
	}

	if err := client.RequestListSessions("req-1"); err != nil {
		t.Fatalf("request listSessions: %v", err)
	}

	var gotResponse bool
	for msg := range client.Msgs() {
		resp, ok := msg.(ResponseMsg)
		if !ok {
			continue
		}
		if resp.ID == "req-1" {
			gotResponse = true
			if !resp.Ok {
				t.Fatalf("listSessions failed: %s", resp.Error)
			}
			if resp.Projects == nil {
				t.Fatal("expected Projects in response")
			}
			if len(resp.Projects) != 1 {
				t.Fatalf("expected 1 project, got %d", len(resp.Projects))
			}
			if len(resp.Projects[0].Sessions) != 1 {
				t.Fatalf("expected 1 session, got %d", len(resp.Projects[0].Sessions))
			}
			break
		}
	}
	if !gotResponse {
		t.Fatal("did not receive listSessions response")
	}

	sm.Close()
	<-errCh
}

// TestIntegration_DBSyncOverwritesStaleEvents verifies that once an
// event-derived state exceeds the stale threshold, the periodic DB sync
// takes over and the status reverts to what the database indicates.
func TestIntegration_DBSyncOverwritesStaleEvents(t *testing.T) {
	tmpDir := t.TempDir()
	sockPath := filepath.Join(tmpDir, "octl-stale.sock")

	// DB 里的线带已完成 assistant 消息（派生为 IDLE）。
	database := setupDBWithData(t, func(wdb *sql.DB) {
		dbtest.InsertSession(t, wdb, dbtest.SessionSpec{
			ID: "db-test", ProjectID: "global", Directory: "/tmp", Title: "DB Session",
			TimeCreated: 1000, TimeUpdated: 1000,
		})
		dbtest.InsertMessage(t, wdb, dbtest.MsgSpec{
			ID: "m1", SessionID: "db-test", Type: "assistant", Seq: 1,
			Texts: []string{"done"}, CreatedMs: 2000, CompletedMs: 2500,
		})
	})

	sm := NewStateManagerWithSocket(database, sockPath)
	// Override intervals so the test completes quickly.
	sm.eventStaleAfter = 100 * time.Millisecond
	sm.dbSyncInterval = 50 * time.Millisecond

	cleanup := func() {
		sm.Close()
		database.Close()
	}
	defer cleanup()

	go sm.Run()
	waitForSocket(t, sockPath, time.Second)
	time.Sleep(50 * time.Millisecond)
	drainSnapshots(sm.SnapshotCh())

	feedEvent(t, sm, "session.execution.started", map[string]interface{}{
		"sessionID": "db-test",
	})

	state := waitState(t, sm.SnapshotCh(), "db-test", time.Second, func(s *SessionState) bool {
		return s.Status == StatusBusy
	})
	if state.Source != SourceEvent {
		t.Errorf("expected Source=EVENT after event, got %q", state.Source)
	}

	// Wait long enough for the event to become stale and at least one DB
	// sync cycle to take over.
	time.Sleep(400 * time.Millisecond)
	drainSnapshots(sm.SnapshotCh())
	time.Sleep(100 * time.Millisecond)

	state = waitState(t, sm.SnapshotCh(), "db-test", 2*time.Second, func(s *SessionState) bool {
		return s.Status == StatusIdle
	})
	if state.Source != SourceDB {
		t.Errorf("expected Source=DB after stale takeover, got %q", state.Source)
	}
}

// TestIntegration_NonSubscriberRejected：v2 起 socket 只接受订阅者，
// 裸事件连接被直接断开。
func TestIntegration_NonSubscriberRejected(t *testing.T) {
	sm, sockPath, cleanup := newIntegrationSM(t)
	defer cleanup()

	go sm.Run()
	waitForSocket(t, sockPath, time.Second)

	conn, err := net.DialTimeout("unix", sockPath, time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	// 写一条裸事件（v1 时代的 event-source 协议）——daemon 应拒绝并断开。
	raw, _ := json.Marshal(map[string]interface{}{"type": "session.execution.started", "data": map[string]string{"sessionID": "x"}})
	if _, err := conn.Write(append(raw, '\n')); err != nil {
		t.Fatalf("write: %v", err)
	}

	// 连接应被服务端关闭（读到 EOF）。
	buf := make([]byte, 16)
	conn.SetReadDeadline(time.Now().Add(time.Second))
	for {
		if _, err := conn.Read(buf); err != nil {
			break // EOF / 重置：符合预期
		}
	}

	time.Sleep(100 * time.Millisecond)
	sm.mu.RLock()
	_, exists := sm.stateMap["x"]
	sm.mu.RUnlock()
	if exists {
		t.Error("bare event connection must not create state")
	}
}
