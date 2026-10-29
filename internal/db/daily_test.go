// daily_test.go 覆盖时间窗口聚合查询：GetMessageActivity 的窗口边界、
// GetSessionExcerpts 的角色定位与截断、GetUserSkeleton 的 v2 平铺文本。
package db

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/tomasWade/octl/internal/dbtest"
)

func TestGetMessageActivity_Window(t *testing.T) {
	d, _ := setupTestDB(t)
	defer d.Close()
	// setupTestDB 固定数据：session-1 的 msg-1/msg-2 在 1700000001000/1700000002000，
	// session-2 的 msg-3 在 1700000201000。

	tests := []struct {
		name      string
		from, to  int64
		wantCount map[string]int
	}{
		{"full window covers all", 1700000000000, 1700000300000,
			map[string]int{"session-1": 2, "session-2": 1}},
		{"half-open lower bound includes msg-1", 1700000001000, 1700000002000,
			map[string]int{"session-1": 1}},
		{"upper bound exclusive drops msg-1", 1700000000000, 1700000001000,
			map[string]int{}},
		{"empty window", 1800000000000, 1800001000000,
			map[string]int{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := d.GetMessageActivity(tt.from, tt.to)
			if err != nil {
				t.Fatalf("GetMessageActivity: %v", err)
			}
			if len(got) != len(tt.wantCount) {
				t.Fatalf("got %d sessions, want %d: %+v", len(got), len(tt.wantCount), got)
			}
			for _, a := range got {
				if tt.wantCount[a.SessionID] != a.Count {
					t.Errorf("%s count = %d, want %d", a.SessionID, a.Count, tt.wantCount[a.SessionID])
				}
				if a.FirstAt <= 0 || a.LastAt < a.FirstAt {
					t.Errorf("%s invalid activity range: %d..%d", a.SessionID, a.FirstAt, a.LastAt)
				}
			}
		})
	}
}

// TestGetMessageActivity_IdleMarkerExcluded：idle 标记不计入活动窗口。
func TestGetMessageActivity_IdleMarkerExcluded(t *testing.T) {
	d, dir := setupTestDB(t)
	defer d.Close()

	wdb := openWritable(t, dir)
	defer wdb.Close()
	dbtest.InsertMessage(t, wdb, dbtest.MsgSpec{
		ID: "msg-idle", SessionID: "session-3", Type: "idle", Seq: 1,
		CreatedMs: 1700000310000,
	})

	got, err := d.GetMessageActivity(1700000000000, 1700000400000)
	if err != nil {
		t.Fatalf("GetMessageActivity: %v", err)
	}
	for _, a := range got {
		if a.SessionID == "session-3" {
			t.Fatalf("idle marker counted as activity for session-3: %+v", a)
		}
	}
}

func TestGetSessionExcerpts_Roles(t *testing.T) {
	d, _ := setupTestDB(t)
	defer d.Close()

	// session-1：user "Hello, write some code" → assistant "Here is the code you requested"。
	first, last, err := d.GetSessionExcerpts("session-1", 0, 1700000100000)
	if err != nil {
		t.Fatalf("GetSessionExcerpts: %v", err)
	}
	if first != "Hello, write some code" {
		t.Errorf("firstUser = %q", first)
	}
	if last != "Here is the code you requested" {
		t.Errorf("lastAssistant = %q", last)
	}

	// session-2 只有 user 消息：assistant 摘录为空而非错误。
	first2, last2, err := d.GetSessionExcerpts("session-2", 0, 1700000300000)
	if err != nil {
		t.Fatalf("GetSessionExcerpts: %v", err)
	}
	if first2 != "Review this code please" {
		t.Errorf("firstUser = %q", first2)
	}
	if last2 != "" {
		t.Errorf("lastAssistant = %q, want empty", last2)
	}

	// 不存在的 session：两段为空，不是错误。
	f, l, err := d.GetSessionExcerpts("no-such", 0, 9999999999999)
	if err != nil || f != "" || l != "" {
		t.Errorf("missing session: (%q, %q, %v), want empty/nil", f, l, err)
	}
}

func TestGetSessionExcerpts_WindowBounds(t *testing.T) {
	d, _ := setupTestDB(t)
	defer d.Close()

	// session-1：msg-1 user @1700000001000、msg-2 assistant @1700000002000。
	// 窗口 [1700000001000, 1700000001500)：用户摘录取到 msg-1；
	// 末条 assistant 只要求早于 to —— msg-2 晚于 to，摘录落空。
	first, last, err := d.GetSessionExcerpts("session-1", 1700000001000, 1700000001500)
	if err != nil {
		t.Fatalf("GetSessionExcerpts: %v", err)
	}
	if first != "Hello, write some code" {
		t.Errorf("firstUser = %q", first)
	}
	if last != "" {
		t.Errorf("lastAssistant = %q, want empty (assistant msg is after to)", last)
	}

	// to 放宽到覆盖 msg-2：assistant 摘录取到，且不受窗口起点限制。
	first, last, err = d.GetSessionExcerpts("session-1", 1700000001500, 1700000003000)
	if err != nil {
		t.Fatalf("GetSessionExcerpts: %v", err)
	}
	if first != "" {
		t.Errorf("firstUser = %q, want empty", first)
	}
	if last != "Here is the code you requested" {
		t.Errorf("lastAssistant = %q", last)
	}
}

// TestGetSessionExcerpts_Truncation：超长 assistant text 元素截断到
// excerptPartLimit（rune 计数）；reasoning 元素不进摘录。
func TestGetSessionExcerpts_Truncation(t *testing.T) {
	d, dir := setupTestDB(t)
	defer d.Close()

	wdb := openWritable(t, dir)
	defer wdb.Close()
	long := strings.Repeat("长", 5000)
	dbtest.InsertMessage(t, wdb, dbtest.MsgSpec{
		ID: "msg-long", SessionID: "session-1", Type: "assistant", Seq: 3,
		Texts: []string{long}, Reasonings: []string{"思考片段"},
		CreatedMs: 1700000003000, CompletedMs: 1700000003500,
	})

	_, last, err := d.GetSessionExcerpts("session-1", 0, 1700000010000)
	if err != nil {
		t.Fatalf("GetSessionExcerpts: %v", err)
	}
	if got := len([]rune(last)); got != excerptPartLimit {
		t.Errorf("part excerpt runes = %d, want %d", got, excerptPartLimit)
	}
	if strings.Contains(last, "思考片段") {
		t.Error("reasoning must not leak into assistant excerpt")
	}
}

// openWritable 以读写模式打开 setupTestDB 建立的库（测试补数据用）。
func openWritable(t *testing.T, dir string) *sql.DB {
	t.Helper()
	wdb, err := sql.Open("sqlite", filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("open writable: %v", err)
	}
	return wdb
}

// TestGetUserSkeleton 骨架查询：窗口边界（半开区间）、全史模式（from=0）、
// v2 user 平铺文本的 SQL 预截断、空文本消息跳过。
func TestGetUserSkeleton(t *testing.T) {
	d, dir := setupTestDB(t)
	defer d.Close()

	// 基础固定数据：session-1 的 msg-1 是 user（"Hello, write some code"）、
	// msg-2 是 assistant；session-2 的 msg-3 是 user。补充：空文本用户消息
	//（跳过）、超长文本截断。
	wdb := openWritable(t, dir)
	defer wdb.Close()
	dbtest.InsertMessage(t, wdb, dbtest.MsgSpec{
		ID: "msg-u3", SessionID: "session-1", Type: "user", Seq: 3,
		Texts: []string{""}, CreatedMs: 1700000004000,
	})
	long := strings.Repeat("长", 2500)
	dbtest.InsertMessage(t, wdb, dbtest.MsgSpec{
		ID: "msg-u4", SessionID: "session-1", Type: "user", Seq: 4,
		Texts: []string{long}, CreatedMs: 1700000005000,
	})

	t.Run("role filter and truncation", func(t *testing.T) {
		got, err := d.GetUserSkeleton("session-1", 0, 1700000007000)
		if err != nil {
			t.Fatalf("GetUserSkeleton: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("got %d entries, want 2（msg-1, msg-u4；msg-u3 空文本跳过）: %+v", len(got), got)
		}
		if got[0].Text != "Hello, write some code" {
			t.Errorf("first entry = %q", got[0].Text)
		}
		if r := []rune(got[1].Text); len(r) != skeletonPartLimit {
			t.Errorf("sql truncation: %d runes, want %d", len(r), skeletonPartLimit)
		}
	})

	t.Run("window bounds half-open", func(t *testing.T) {
		got, err := d.GetUserSkeleton("session-1", 1700000001000, 1700000004000)
		if err != nil {
			t.Fatalf("GetUserSkeleton: %v", err)
		}
		// [1700000001000, 1700000004000)：只有 msg-1；msg-u3 恰在 to 上被排。
		if len(got) != 1 {
			t.Fatalf("got %d, want 1: %+v", len(got), got)
		}
	})

	t.Run("empty session", func(t *testing.T) {
		got, err := d.GetUserSkeleton("no-such", 0, 9999999999999)
		if err != nil {
			t.Fatalf("GetUserSkeleton: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("got %d, want 0", len(got))
		}
	})
}
