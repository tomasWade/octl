package daemon

import (
	"database/sql"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tomasWade/octl/internal/manage"
)

// startActionDaemon 起一个带 Manager 的真实 StateManager + 临时 socket，
// 供 ActionOnce 测试使用（favorite/unknown action 不触发外部 exec）。
func startActionDaemon(t *testing.T, sockPath string, seed func(wdb *sql.DB)) *StateManager {
	t.Helper()
	database := setupDBWithData(t, seed)
	t.Cleanup(func() { database.Close() })

	sm := NewStateManagerWithSocket(database, sockPath)
	sm.SetManager(manage.New(database))
	t.Cleanup(func() { sm.Close() })

	go func() {
		if err := sm.Run(); err != nil {
			t.Logf("Run returned: %v", err)
		}
	}()
	waitForSocket(t, sockPath, time.Second)
	return sm
}

// TestActionOnce_Favorite 验证 favorite action（无外部 exec）经 ActionOnce
// 全链路返回带成功 Summary 的 result。
func TestActionOnce_Favorite(t *testing.T) {
	sockPath := filepath.Join(t.TempDir(), "act-fav.sock")
	startActionDaemon(t, sockPath, seedQuerySessions)

	res, err := ActionOnce(sockPath, ActionMsg{Action: "favorite", SessionIDs: []string{"s1", "s2"}}, 2*time.Second)
	if err != nil {
		t.Fatalf("ActionOnce: %v", err)
	}
	if res.Error != "" {
		t.Fatalf("result.Error = %q", res.Error)
	}
	if res.Action != "favorite" {
		t.Errorf("result.Action = %q, want favorite", res.Action)
	}
	if res.Summary.Total != 2 || res.Summary.Succeeded != 2 || res.Summary.Failed != 0 {
		t.Errorf("summary = %+v, want 2 succeeded", res.Summary)
	}
}

// TestActionOnce_UnknownAction 验证未知 action 返回带错误的 result（而非
// 协议错误）。
func TestActionOnce_UnknownAction(t *testing.T) {
	sockPath := filepath.Join(t.TempDir(), "act-unknown.sock")
	startActionDaemon(t, sockPath, seedQuerySessions)

	res, err := ActionOnce(sockPath, ActionMsg{Action: "nope"}, 2*time.Second)
	if err != nil {
		t.Fatalf("ActionOnce: %v", err)
	}
	if res.Error != "unknown action: nope" {
		t.Errorf("result.Error = %q, want unknown action error", res.Error)
	}
}

// TestActionOnce_DaemonNotRunning socket 不存在时应返回 ErrDaemonConnect。
func TestActionOnce_DaemonNotRunning(t *testing.T) {
	sockPath := filepath.Join(t.TempDir(), "act-missing.sock")
	_, err := ActionOnce(sockPath, ActionMsg{Action: "delete"}, time.Second)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "daemon unreachable") {
		t.Errorf("err = %v, want ErrDaemonConnect", err)
	}
}

// TestActionOnce_Timeout daemon 接受连接但不应答时应返回 ErrQueryTimeout。
func TestActionOnce_Timeout(t *testing.T) {
	sockPath := filepath.Join(t.TempDir(), "act-silent.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				buf := make([]byte, 4096)
				for {
					if _, err := conn.Read(buf); err != nil {
						return
					}
				}
			}()
		}
	}()
	waitForSocket(t, sockPath, time.Second)

	_, err = ActionOnce(sockPath, ActionMsg{Action: "favorite"}, 300*time.Millisecond)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "daemon response timeout") {
		t.Errorf("err = %v, want ErrQueryTimeout", err)
	}
}

// TestResolveActionDirectory 表驱动验证 fork/send 的工作目录补全：显式
// 指定时透传不查库；为空时从 DB 补全；session 不存在或无 directory 时报错。
func TestResolveActionDirectory(t *testing.T) {
	seed := func(wdb *sql.DB) {
		wdb.Exec(`INSERT INTO project (id, worktree, name, time_created, time_updated) VALUES ('p1', '/tmp/p1', 'p1', 1, 1)`)
		wdb.Exec(`INSERT INTO session_v2 (id, project_id, slug, directory, title, version, time_created, time_updated)
			VALUES ('dir-1', 'p1', 'a', '/tmp/proj-one', 'Has Dir', '1.0', 1, 1)`)
		wdb.Exec(`INSERT INTO session_v2 (id, project_id, slug, directory, title, version, time_created, time_updated)
			VALUES ('dir-2', 'p1', 'b', '', 'No Dir', '1.0', 1, 1)`)
	}

	tests := []struct {
		name      string
		sessionID string
		directory string
		wantDir   string
		wantErr   string
	}{
		{name: "explicit directory passes through without DB lookup", sessionID: "no-such", directory: "/tmp/x", wantDir: "/tmp/x"},
		{name: "empty directory resolved from DB", sessionID: "dir-1", directory: "", wantDir: "/tmp/proj-one"},
		{name: "unknown session fails", sessionID: "no-such", directory: "", wantErr: "resolve directory"},
		{name: "session without directory fails", sessionID: "dir-2", directory: "", wantErr: "no directory on record"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			database := setupDBWithData(t, seed)
			defer database.Close()
			sm := NewStateManager(database)

			got, err := sm.resolveActionDirectory(tt.sessionID, tt.directory)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.wantDir {
				t.Errorf("dir = %q, want %q", got, tt.wantDir)
			}
		})
	}
}

// TestHandleAction_DeleteIDsPassedAsIs 验证 v2 语义：请求 ID 原样下发
// BatchDelete、不做客户端子树展开——级联由 opencode server 内置
// （"Delete a session and its child sessions"，实测 3 层树一次删净）。
func TestHandleAction_DeleteNoCascadeByDefault(t *testing.T) {
	seed := func(wdb *sql.DB) {
		wdb.Exec(`INSERT INTO project (id, worktree, name, time_created, time_updated) VALUES ('p1', '/tmp/p1', 'p1', 1, 1)`)
		insert := func(id, parent string) {
			wdb.Exec(`INSERT INTO session_v2 (id, project_id, parent_id, slug, directory, title, version, time_created, time_updated)
				VALUES (?, 'p1', ?, ?, '/tmp/p1', ?, '1.0', 1, 1)`, id, parent, id, id)
		}
		insert("zz-flat-1", "")
		insert("zz-flat-1a", "zz-flat-1")
	}
	database := setupDBWithData(t, seed)
	defer database.Close()

	sm := NewStateManager(database)
	sm.SetManager(manage.New(database))

	sum := sm.handleDeleteAction(ActionMsg{Action: "delete", SessionIDs: []string{"zz-flat-1"}})

	got := map[string]bool{}
	for _, r := range sum.Results {
		got[r.SessionID] = true
	}
	if len(got) != 1 || !got["zz-flat-1"] {
		t.Errorf("deleted id set = %v (summary %+v), want only [zz-flat-1] without expansion", got, sum)
	}
}

// TestHandleAction_ForkAutoDirectoryMissing 验证 fork 在未传 Directory 且
// session 不存在时，在 exec 之前就以 resolve 错误失败（不会向 opencode
// 传递空 --dir）。
func TestHandleAction_ForkAutoDirectoryMissing(t *testing.T) {
	sm := startActionDaemon(t, filepath.Join(t.TempDir(), "act-forkdir.sock"), seedQuerySessions)

	sum := sm.handleForkAction(ActionMsg{Action: "fork", SessionID: "no-such", Message: "hi"})
	if sum.Failed != 1 || len(sum.Results) != 1 {
		t.Fatalf("summary = %+v, want 1 failed", sum)
	}
	if !strings.Contains(sum.Results[0].Error, "resolve directory") {
		t.Errorf("error = %q, want resolve directory failure", sum.Results[0].Error)
	}
}
