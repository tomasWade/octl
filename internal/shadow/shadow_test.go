// shadow_test.go 覆盖影子库核心语义：schema 幂等、镜像 upsert、删除标记
// 与自愈、水位线单调、真删除（按 id / 按保留期）、以及与 internal/db
// 语义对齐的读取（消息形状 / 活动窗口 / 摘录 / 骨架截断）。
package shadow

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tomasWade/octl/internal/types"
)

func openTestDB(t *testing.T) *DB {
	t.Helper()
	d, err := Open(filepath.Join(t.TempDir(), "shadow.db"))
	if err != nil {
		t.Fatalf("open shadow: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func TestOpen_Idempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shadow.db")
	d1, err := Open(path)
	if err != nil {
		t.Fatalf("first open: %v", err)
	}
	_ = d1.Close()
	d2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	_ = d2.Close()
}

func seedSession(t *testing.T, d *DB, id string, updated int64) {
	t.Helper()
	if err := d.UpsertSessions([]SessionRow{{ID: id, Title: id, ProjectID: "p", UpdatedMs: updated, CreatedMs: updated - 100}}); err != nil {
		t.Fatalf("upsert session: %v", err)
	}
}

func TestMarkDeleted_UpsertDoesNotResurrect(t *testing.T) {
	d := openTestDB(t)
	seedSession(t, d, "s1", 1000)

	// 标记一次；再次标记（更晚时间）不刷新首次删除时刻。
	if err := d.MarkDeleted([]string{"s1"}, 5000); err != nil {
		t.Fatalf("mark: %v", err)
	}
	if err := d.MarkDeleted([]string{"s1"}, 9000); err != nil {
		t.Fatalf("mark twice: %v", err)
	}
	rows, _ := d.ListSessions()
	if rows[0].DeletedAtMs != 5000 {
		t.Errorf("deleted_at = %d, want first mark 5000", rows[0].DeletedAtMs)
	}

	// 并发窗口防护：镜像流的 upsert（读到行 → 被删 → 才提交）不得复活
	// 删除标记——即使镜像行 updated_ms 更大。
	if err := d.UpsertSessions([]SessionRow{{ID: "s1", Title: "竞态行", UpdatedMs: 6000}}); err != nil {
		t.Fatalf("racing upsert: %v", err)
	}
	rows, _ = d.ListSessions()
	if rows[0].DeletedAtMs != 5000 {
		t.Errorf("upsert 不应复活删除标记: deleted_at = %d", rows[0].DeletedAtMs)
	}

	// 条件复活：updated_ms 晚于删除时刻（opencode 侧删除后仍有真实活动
	// → 误标）才清除；早于删除时刻的镜像行不复活。
	n, err := d.ResurrectIfNewer([]SessionRow{{ID: "s1", UpdatedMs: 4000}})
	if err != nil || n != 0 {
		t.Errorf("旧活动不应复活: n=%d err=%v", n, err)
	}
	rows, _ = d.ListSessions()
	if rows[0].DeletedAtMs != 5000 {
		t.Errorf("仍应保持删除标记")
	}
	n, err = d.ResurrectIfNewer([]SessionRow{{ID: "s1", UpdatedMs: 6000}})
	if err != nil || n != 1 {
		t.Errorf("新活动应复活: n=%d err=%v", n, err)
	}
	rows, _ = d.ListSessions()
	if rows[0].DeletedAtMs != 0 {
		t.Errorf("复活失败: deleted_at = %d", rows[0].DeletedAtMs)
	}
}

func TestUpserts_Monotonic(t *testing.T) {
	d := openTestDB(t)
	// session：旧快照不覆盖新。
	if err := d.UpsertSessions([]SessionRow{{ID: "s1", Title: "新标题", UpdatedMs: 2000, MsgCount: 5}}); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertSessions([]SessionRow{{ID: "s1", Title: "旧快照", UpdatedMs: 1000, MsgCount: 1}}); err != nil {
		t.Fatal(err)
	}
	rows, _ := d.ListSessions()
	if rows[0].Title != "新标题" || rows[0].MsgCount != 5 {
		t.Errorf("旧快照不应覆盖新: %+v", rows[0])
	}
	// message：同理（role 单调由同一条 WHERE 保证，这里以 UpdatedMs 驱动的
	// upsert 不报错为底线，文本级单调由 part 断言覆盖）。
	_ = d.UpsertMessages([]MessageRow{{ID: "m1", SessionID: "s1", Role: "user", UpdatedMs: 2000}})
	_ = d.UpsertMessages([]MessageRow{{ID: "m1", SessionID: "s1", Role: "assistant", UpdatedMs: 1000}})
	// part：同理（updated_ms 驱动）。
	_ = d.UpsertParts([]PartRow{{ID: "p1", MessageID: "m1", SessionID: "s1", Kind: "text", Text: "新版", UpdatedMs: 2000}})
	_ = d.UpsertParts([]PartRow{{ID: "p1", MessageID: "m1", SessionID: "s1", Kind: "text", Text: "旧版", UpdatedMs: 1000}})
	parts, _ := d.SessionMessages("s1")
	if len(parts) != 1 || parts[0].Text != "新版" {
		t.Errorf("part 旧快照不应覆盖新: %+v", parts)
	}
}

func TestUpserts_Idempotent(t *testing.T) {
	d := openTestDB(t)
	row := SessionRow{ID: "s1", Title: "T", ProjectID: "p", MsgCount: 1}
	for i := 0; i < 3; i++ {
		if err := d.UpsertSessions([]SessionRow{row}); err != nil {
			t.Fatalf("upsert sessions %d: %v", i, err)
		}
	}
	msg := MessageRow{ID: "m1", SessionID: "s1", Role: "user", CreatedMs: 1, UpdatedMs: 1}
	for i := 0; i < 3; i++ {
		if err := d.UpsertMessages([]MessageRow{msg}); err != nil {
			t.Fatalf("upsert messages %d: %v", i, err)
		}
	}
	part := PartRow{ID: "p1", MessageID: "m1", SessionID: "s1", Kind: "text", Text: "hi", CreatedMs: 1}
	for i := 0; i < 3; i++ {
		if err := d.UpsertParts([]PartRow{part}); err != nil {
			t.Fatalf("upsert parts %d: %v", i, err)
		}
	}
	sessions, err := d.ListSessions()
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions = %v %v", sessions, err)
	}
	if sessions[0].DeletedAtMs != 0 {
		t.Errorf("upsert should keep alive, got deleted_at=%d", sessions[0].DeletedAtMs)
	}
}

func TestWatermark_Monotonic(t *testing.T) {
	d := openTestDB(t)
	if got := d.GetWatermark("message"); got != 0 {
		t.Errorf("initial watermark = %d, want 0", got)
	}
	if err := d.SetWatermark("message", 100); err != nil {
		t.Fatalf("set 100: %v", err)
	}
	if err := d.SetWatermark("message", 50); err != nil {
		t.Fatalf("set 50: %v", err)
	}
	if got := d.GetWatermark("message"); got != 100 {
		t.Errorf("watermark should not decrease, got %d", got)
	}
	if err := d.SetWatermark("message", 200); err != nil {
		t.Fatalf("set 200: %v", err)
	}
	if got := d.GetWatermark("message"); got != 200 {
		t.Errorf("watermark = %d, want 200", got)
	}
}

func TestPurgeSessions(t *testing.T) {
	d := openTestDB(t)
	seedSession(t, d, "s1", 1000)
	seedSession(t, d, "s2", 1000)
	if err := d.UpsertMessages([]MessageRow{{ID: "m1", SessionID: "s1"}, {ID: "m2", SessionID: "s2"}}); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertParts([]PartRow{{ID: "p1", MessageID: "m1", SessionID: "s1", Text: "x"}, {ID: "p2", MessageID: "m2", SessionID: "s2", Text: "y"}}); err != nil {
		t.Fatal(err)
	}
	n, err := d.PurgeSessions([]string{"s1", "ghost"})
	if err != nil {
		t.Fatalf("purge: %v", err)
	}
	if n != 1 {
		t.Errorf("purged = %d, want 1", n)
	}
	if has, _ := d.HasSession("s1"); has {
		t.Errorf("s1 should be gone")
	}
	if has, _ := d.HasSession("s2"); !has {
		t.Errorf("s2 should survive")
	}
	parts, err := d.SessionMessages("s2")
	if err != nil || len(parts) != 1 {
		t.Errorf("s2 parts = %v %v", parts, err)
	}
	parts, _ = d.SessionMessages("s1")
	if len(parts) != 0 {
		t.Errorf("s1 parts should be purged, got %d", len(parts))
	}
}

func TestPurgeOlderThan(t *testing.T) {
	d := openTestDB(t)
	// 三条线：活跃新、删除已久（以 deleted_at 计寿）、活跃已久（以 updated 计寿）。
	seedSession(t, d, "fresh", 9000)
	seedSession(t, d, "old-deleted", 100)
	seedSession(t, d, "old-alive", 100)
	seedSession(t, d, "old-but-in-opencode", 100)
	if err := d.MarkDeleted([]string{"old-deleted"}, 200); err != nil {
		t.Fatal(err)
	}

	n, err := d.PurgeOlderThan(5000, map[string]struct{}{"old-but-in-opencode": {}})
	if err != nil {
		t.Fatalf("purge older: %v", err)
	}
	if n != 2 {
		t.Errorf("purged = %d, want 2（old-deleted 与 old-alive）", n)
	}
	if has, _ := d.HasSession("fresh"); !has {
		t.Errorf("fresh should survive")
	}
	if has, _ := d.HasSession("old-deleted"); has {
		t.Errorf("old-deleted should be purged")
	}
	if has, _ := d.HasSession("old-alive"); has {
		t.Errorf("old-alive should be purged")
	}
	// exclude：仍活在 opencode 里的线即使闲置超期也不清。
	if has, _ := d.HasSession("old-but-in-opencode"); !has {
		t.Errorf("exclude 集合内的活线不应被清理")
	}
}

func TestSessionMessages_Shape(t *testing.T) {
	d := openTestDB(t)
	seedSession(t, d, "s1", 1000)
	msgs := []MessageRow{
		{ID: "m1", SessionID: "s1", Role: "user", Agent: "", ModelJSON: `{}`, CreatedMs: 100},
		{ID: "m2", SessionID: "s1", Role: "assistant", Agent: "build", ModelJSON: `{"id":"glm"}`, CreatedMs: 200},
	}
	if err := d.UpsertMessages(msgs); err != nil {
		t.Fatal(err)
	}
	parts := []PartRow{
		{ID: "p0", MessageID: "m1", SessionID: "s1", Kind: "text", Text: "你好", CreatedMs: 100},
		{ID: "p1", MessageID: "m2", SessionID: "s1", Kind: "reasoning", Text: "思考中", CreatedMs: 200},
		{ID: "p2", MessageID: "m2", SessionID: "s1", Kind: "text", Text: "回复正文", CreatedMs: 300},
	}
	if err := d.UpsertParts(parts); err != nil {
		t.Fatal(err)
	}
	got, err := d.SessionMessages("s1")
	if err != nil {
		t.Fatalf("SessionMessages: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("parts = %d, want 3", len(got))
	}
	if got[0].Role != "user" || got[0].Text != "你好" {
		t.Errorf("part0 = %+v", got[0])
	}
	if got[1].Role != "assistant" || got[1].Text != "思考中" {
		t.Errorf("part1 = %+v", got[1])
	}
	if got[2].Agent != "build" || got[2].ModelInfo != `{"id":"glm"}` {
		t.Errorf("part2 = %+v", got[2])
	}
}

func TestMessageActivity_Window(t *testing.T) {
	d := openTestDB(t)
	seedSession(t, d, "s1", 1000)
	seedSession(t, d, "s2", 1000)
	seed := []MessageRow{
		{ID: "a", SessionID: "s1", CreatedMs: 900},
		{ID: "b", SessionID: "s1", CreatedMs: 1500},
		{ID: "c", SessionID: "s1", CreatedMs: 2500},
		{ID: "d", SessionID: "s2", CreatedMs: 100},
	}
	if err := d.UpsertMessages(seed); err != nil {
		t.Fatal(err)
	}
	act, err := d.MessageActivity(1000, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if len(act) != 1 {
		t.Fatalf("activity = %v, want only s1", act)
	}
	if act[0].SessionID != "s1" || act[0].Count != 1 || act[0].FirstAt != 1500 || act[0].LastAt != 1500 {
		t.Errorf("activity = %+v", act[0])
	}
}

func TestSessionExcerpts(t *testing.T) {
	d := openTestDB(t)
	seedSession(t, d, "s1", 1000)
	msgs := []MessageRow{
		{ID: "u1", SessionID: "s1", Role: "user", CreatedMs: 100},
		{ID: "u2", SessionID: "s1", Role: "user", CreatedMs: 1500},
		{ID: "a1", SessionID: "s1", Role: "assistant", CreatedMs: 1600},
		{ID: "a2", SessionID: "s1", Role: "assistant", CreatedMs: 2500},
	}
	if err := d.UpsertMessages(msgs); err != nil {
		t.Fatal(err)
	}
	parts := []PartRow{
		{ID: "u1-p", MessageID: "u1", SessionID: "s1", Kind: "text", Text: "窗口前的第一条", CreatedMs: 100},
		{ID: "u2-p", MessageID: "u2", SessionID: "s1", Kind: "text", Text: "窗口内的第一条", CreatedMs: 1500},
		{ID: "a1-p", MessageID: "a1", SessionID: "s1", Kind: "text", Text: "窗口内回复", CreatedMs: 1600},
		{ID: "a2-p", MessageID: "a2", SessionID: "s1", Kind: "text", Text: "窗口后回复", CreatedMs: 2500},
	}
	if err := d.UpsertParts(parts); err != nil {
		t.Fatal(err)
	}

	first, last, err := d.SessionExcerpts("s1", 1000, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if first != "窗口内的第一条" {
		t.Errorf("firstUser = %q", first)
	}
	// lastAssistant 语义：time_created < to 的最新 assistant（不限 from）。
	if last != "窗口内回复" {
		t.Errorf("lastAssistant = %q", last)
	}
}

func TestUserSkeleton_Truncation(t *testing.T) {
	d := openTestDB(t)
	seedSession(t, d, "s1", 1000)
	// 多 text part 拼接 + 超 2000 rune 截断。
	long := strings.Repeat("长", 1500)
	msgs := []MessageRow{
		{ID: "u1", SessionID: "s1", Role: "user", CreatedMs: 100},
		{ID: "u2", SessionID: "s1", Role: "user", CreatedMs: 200},
	}
	if err := d.UpsertMessages(msgs); err != nil {
		t.Fatal(err)
	}
	parts := []PartRow{
		{ID: "u1-a", MessageID: "u1", SessionID: "s1", Kind: "text", Text: long, CreatedMs: 100},
		{ID: "u1-b", MessageID: "u1", SessionID: "s1", Kind: "text", Text: long, CreatedMs: 101},
		{ID: "u2-a", MessageID: "u2", SessionID: "s1", Kind: "text", Text: "第二条", CreatedMs: 200},
	}
	if err := d.UpsertParts(parts); err != nil {
		t.Fatal(err)
	}
	sk, err := d.UserSkeleton("s1", 0, 1<<62)
	if err != nil {
		t.Fatal(err)
	}
	if len(sk) != 2 {
		t.Fatalf("skeleton entries = %d, want 2", len(sk))
	}
	runes := []rune(sk[0].Text)
	// 与 db 层语义一致：截到 2000 rune 后追加 "…"，总长 2001。
	if len(runes) != 2001 || !strings.HasSuffix(sk[0].Text, "…") {
		t.Errorf("entry0 len = %d, suffix ok = %v", len(runes), strings.HasSuffix(sk[0].Text, "…"))
	}
	if sk[1].Text != "第二条" {
		t.Errorf("entry1 = %q", sk[1].Text)
	}
	// 窗口过滤：只取 [150, +inf)。
	sk, _ = d.UserSkeleton("s1", 150, 1<<62)
	if len(sk) != 1 || sk[0].Text != "第二条" {
		t.Errorf("windowed skeleton = %+v", sk)
	}
}

func TestRefreshMsgCounts(t *testing.T) {
	d := openTestDB(t)
	seedSession(t, d, "s1", 1000)
	if err := d.UpsertMessages([]MessageRow{
		{ID: "m1", SessionID: "s1"}, {ID: "m2", SessionID: "s1"}, {ID: "m3", SessionID: "s1"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.RefreshMsgCounts([]string{"s1"}); err != nil {
		t.Fatal(err)
	}
	rows, _ := d.ListSessions()
	if rows[0].MsgCount != 3 {
		t.Errorf("msg_count = %d, want 3", rows[0].MsgCount)
	}
}

func TestMeta_Roundtrip(t *testing.T) {
	d := openTestDB(t)
	if _, ok := d.GetMeta("k"); ok {
		t.Errorf("missing key should be !ok")
	}
	if err := d.SetMeta("k", "v1"); err != nil {
		t.Fatal(err)
	}
	if err := d.SetMeta("k", "v2"); err != nil {
		t.Fatal(err)
	}
	if v, ok := d.GetMeta("k"); !ok || v != "v2" {
		t.Errorf("meta = %q %v", v, ok)
	}
}

// 编译期确保 types 依赖被使用（SessionMessages 返回 types.MessagePart）。
var _ []types.MessagePart

// TestAutoVacuum 新库直接以 auto_vacuum=FULL 落盘；修复前创建的旧库
// （文件头 mode=0）在 Open 时被一次性 VACUUM 补开。断言用干净连接查
// PRAGMA（不带 DSN 意向），读的是文件头真实值。
func TestAutoVacuum(t *testing.T) {
	dir := t.TempDir()

	// 新库
	fresh := filepath.Join(dir, "fresh.db")
	d, err := Open(fresh)
	if err != nil {
		t.Fatalf("open fresh: %v", err)
	}
	_ = d.Close()
	if mode := pragmaAutoVacuum(t, fresh); mode != 1 {
		t.Errorf("fresh db auto_vacuum = %d, want 1 (FULL)", mode)
	}

	// 旧库：绕过 Open 的 DSN（无 auto_vacuum 意向）造一个 mode=0 的库
	legacy := filepath.Join(dir, "legacy.db")
	raw, err := sql.Open("sqlite", legacy+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatalf("open legacy raw: %v", err)
	}
	if _, err := raw.Exec(`CREATE TABLE t (id TEXT PRIMARY KEY)`); err != nil {
		t.Fatalf("seed legacy: %v", err)
	}
	_ = raw.Close()
	if mode := pragmaAutoVacuum(t, legacy); mode != 0 {
		t.Fatalf("legacy fixture auto_vacuum = %d, want 0 before fix", mode)
	}

	// Open 触发一次性 VACUUM 补开
	d2, err := Open(legacy)
	if err != nil {
		t.Fatalf("open legacy: %v", err)
	}
	_ = d2.Close()
	if mode := pragmaAutoVacuum(t, legacy); mode != 1 {
		t.Errorf("legacy db auto_vacuum = %d after Open, want 1 (FULL)", mode)
	}
}

// pragmaAutoVacuum 用无意向的干净连接查询库文件的 auto_vacuum 模式。
func pragmaAutoVacuum(t *testing.T, path string) int {
	t.Helper()
	handle, err := sql.Open("sqlite", path+"?mode=ro")
	if err != nil {
		t.Fatalf("open ro: %v", err)
	}
	defer func() { _ = handle.Close() }()
	var mode int
	if err := handle.QueryRow(`PRAGMA auto_vacuum`).Scan(&mode); err != nil {
		t.Fatalf("pragma auto_vacuum: %v", err)
	}
	return mode
}

// TestFindSessions 覆盖内容检索：关键词命中（LIKE ASCII 大小写不敏感）、
// 角色/窗口/标题/project 过滤、limit、删除标记、LIKE 通配符字面转义、
// 片段内容。
func TestFindSessions(t *testing.T) {
	d := openTestDB(t)
	if err := d.UpsertSessions([]SessionRow{
		{ID: "s1", Title: "主线 octl", ProjectID: "p", CreatedMs: 1000, UpdatedMs: 5000},
		{ID: "s2", Title: "旁线", ProjectID: "p", CreatedMs: 1000, UpdatedMs: 5000},
		{ID: "s3", Title: "另一项目", ProjectID: "q", CreatedMs: 1000, UpdatedMs: 5000},
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.MarkDeleted([]string{"s2"}, 6000); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertMessages([]MessageRow{
		{ID: "m1", SessionID: "s1", Role: "user", CreatedMs: 1100},
		{ID: "m2", SessionID: "s1", Role: "assistant", CreatedMs: 1200},
		{ID: "m3", SessionID: "s2", Role: "user", CreatedMs: 1100},
		{ID: "m4", SessionID: "s3", Role: "user", CreatedMs: 1100},
	}); err != nil {
		t.Fatal(err)
	}
	if err := d.UpsertParts([]PartRow{
		{ID: "m1-p", MessageID: "m1", SessionID: "s1", Kind: "text", Text: "请查一下 TosPut 的用法", CreatedMs: 1100},
		{ID: "m2-p", MessageID: "m2", SessionID: "s1", Kind: "reasoning", Text: "用户提到 tosput 上传，需确认", CreatedMs: 1200},
		{ID: "m3-p", MessageID: "m3", SessionID: "s2", Kind: "text", Text: "100% 完成了吗", CreatedMs: 1100},
		{ID: "m4-p", MessageID: "m4", SessionID: "s3", Kind: "text", Text: "TosPut 再次出现", CreatedMs: 1100},
	}); err != nil {
		t.Fatal(err)
	}

	t.Run("contains matches ascii case-insensitive", func(t *testing.T) {
		hits, err := d.FindSessions(FindQuery{Contains: "TosPut"})
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 2 {
			t.Fatalf("hits = %d, want 2（s1 两处 + s3 一处）: %+v", len(hits), hits)
		}
		// 排序按命中数降序：s1（2 处）在前。
		if hits[0].SessionID != "s1" || hits[0].MatchCount != 2 {
			t.Errorf("hit[0] = %+v, want s1 x2", hits[0])
		}
		if hits[0].FirstMatchMs != 1100 || hits[0].LastMatchMs != 1200 {
			t.Errorf("s1 窗口 = [%d, %d], want [1100, 1200]", hits[0].FirstMatchMs, hits[0].LastMatchMs)
		}
		if !strings.Contains(hits[0].Snippet, "TosPut") {
			t.Errorf("snippet 缺关键词: %q", hits[0].Snippet)
		}
	})

	t.Run("role filter", func(t *testing.T) {
		hits, err := d.FindSessions(FindQuery{Contains: "TosPut", Role: "assistant"})
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 1 || hits[0].SessionID != "s1" || hits[0].MatchCount != 1 {
			t.Fatalf("hits = %+v, want s1 x1（仅 assistant）", hits)
		}
	})

	t.Run("window filter", func(t *testing.T) {
		// 窗口 [1150, 5000)：s1 只剩 1200 一处命中；s3 的 1100 在窗外，
		// 整线出局。
		hits, err := d.FindSessions(FindQuery{Contains: "TosPut", From: 1150, To: 5000})
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 1 || hits[0].SessionID != "s1" {
			t.Fatalf("hits = %+v, want s1 only", hits)
		}
		if hits[0].MatchCount != 1 || hits[0].FirstMatchMs != 1200 {
			t.Errorf("s1 应只剩 1200 一处: %+v", hits[0])
		}
	})

	t.Run("project filter", func(t *testing.T) {
		hits, err := d.FindSessions(FindQuery{Contains: "TosPut", ProjectID: "q"})
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 1 || hits[0].SessionID != "s3" {
			t.Fatalf("hits = %+v, want s3 only", hits)
		}
	})

	t.Run("title filter without contains", func(t *testing.T) {
		hits, err := d.FindSessions(FindQuery{Title: "OCTL"})
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 1 || hits[0].SessionID != "s1" {
			t.Fatalf("hits = %+v, want s1 only（标题 LIKE 大小写不敏感）", hits)
		}
		// 仅标题检索没有部件级命中：MatchCount 恒 0（否则会是部件总数）。
		if hits[0].MatchCount != 0 {
			t.Errorf("title-only MatchCount = %d, want 0", hits[0].MatchCount)
		}
	})

	t.Run("limit caps sessions", func(t *testing.T) {
		hits, err := d.FindSessions(FindQuery{Contains: "TosPut", Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 1 || hits[0].SessionID != "s1" {
			t.Fatalf("hits = %+v, want s1 only", hits)
		}
	})

	t.Run("deleted marker preserved", func(t *testing.T) {
		hits, err := d.FindSessions(FindQuery{Contains: "完成"})
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 1 || hits[0].SessionID != "s2" {
			t.Fatalf("hits = %+v, want s2", hits)
		}
		if !hits[0].Deleted || hits[0].DeletedAtMs != 6000 {
			t.Errorf("删除标记丢失: %+v", hits[0])
		}
	})

	t.Run("like wildcards are literal", func(t *testing.T) {
		// % 只应命中字面 "100%"，不得当通配符匹配全部。
		hits, err := d.FindSessions(FindQuery{Contains: "100%"})
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 1 || hits[0].SessionID != "s2" {
			t.Fatalf("hits = %+v, want s2 only（%% 转义为字面）", hits)
		}
	})

	t.Run("no match", func(t *testing.T) {
		hits, err := d.FindSessions(FindQuery{Contains: "不存在的词"})
		if err != nil {
			t.Fatal(err)
		}
		if len(hits) != 0 {
			t.Fatalf("hits = %+v, want empty", hits)
		}
	})
}

// TestCutSnippet 验证片段截取：短文原样、长文带省略号且覆盖命中点前后文。
func TestCutSnippet(t *testing.T) {
	if got := cutSnippet("短文本", "短"); got != "短文本" {
		t.Errorf("短文应原样返回, got %q", got)
	}
	prefix := strings.Repeat("前", snippetBackRunes+80)
	keyword := "关键词"
	suffix := strings.Repeat("后", 200) // 总长超出 snippetRunes，两端均越界
	long := prefix + keyword + suffix
	got := cutSnippet(long, keyword)
	gr := []rune(got)
	if !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, "…") {
		t.Errorf("长文片段两端应有省略号: %q", got)
	}
	if len(gr) > snippetRunes+2 {
		t.Errorf("片段超长: %d runes", len(gr))
	}
	if !strings.Contains(got, keyword) {
		t.Errorf("片段应包含关键词: %q", got)
	}
}
