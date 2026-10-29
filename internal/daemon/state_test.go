// state_test.go 覆盖 v3 状态持久化：仅收藏的落盘/恢复语义。
package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSaveRestoreState_RoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	setStatePathForTest(path)
	t.Cleanup(func() { setStatePathForTest("") })

	sm := &StateManager{
		stateMap:     make(map[string]*SessionState),
		favorites:    []string{"ses_a", "ses_b", "ses_c"},
		favoritesSet: map[string]bool{"ses_a": true, "ses_b": true, "ses_c": true},
	}
	sm.saveState()

	// 落盘文件应为 v3 且只含收藏。
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read state: %v", err)
	}
	var probe map[string]interface{}
	if err := json.Unmarshal(raw, &probe); err != nil {
		t.Fatalf("parse state: %v", err)
	}
	if probe["version"].(float64) != 3 {
		t.Errorf("version = %v, want 3", probe["version"])
	}
	if _, hasStuck := probe["stuck"]; hasStuck {
		t.Error("v3 state must not contain stuck entries")
	}
	if _, hasProc := probe["processes"]; hasProc {
		t.Error("v3 state must not contain process entries")
	}

	// 恢复到新实例：收藏保序完整。
	sm2 := &StateManager{
		stateMap:     make(map[string]*SessionState),
		favorites:    []string{},
		favoritesSet: map[string]bool{},
	}
	sm2.restoreState()
	if len(sm2.favorites) != 3 || sm2.favorites[0] != "ses_a" || sm2.favorites[2] != "ses_c" {
		t.Errorf("restored favorites = %v, want [ses_a ses_b ses_c]", sm2.favorites)
	}
}

func TestRestoreState_DuplicatesIgnored(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	setStatePathForTest(path)
	t.Cleanup(func() { setStatePathForTest("") })

	st := daemonState{Version: 3, SavedAt: 1, Favorites: []string{"ses_a", "ses_a", "", "ses_b"}}
	b, _ := json.Marshal(st)
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}

	sm := &StateManager{
		stateMap:     make(map[string]*SessionState),
		favorites:    []string{},
		favoritesSet: map[string]bool{},
	}
	sm.restoreState()
	if len(sm.favorites) != 2 {
		t.Errorf("favorites = %v, want deduplicated [ses_a ses_b]", sm.favorites)
	}
}

func TestRestoreState_BadInput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	setStatePathForTest(path)
	t.Cleanup(func() { setStatePathForTest("") })

	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	sm := &StateManager{favorites: []string{}, favoritesSet: map[string]bool{}}
	sm.restoreState() // 不 panic、收藏为空即通过
	if len(sm.favorites) != 0 {
		t.Errorf("favorites = %v, want empty after bad input", sm.favorites)
	}
}

func TestSaveState_NoTmpResidue(t *testing.T) {
	dir := t.TempDir()
	setStatePathForTest(filepath.Join(dir, "state.json"))
	t.Cleanup(func() { setStatePathForTest("") })

	sm := &StateManager{favorites: []string{}, favoritesSet: map[string]bool{}}
	sm.saveState()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "state.json" {
		t.Errorf("dir contains residue: %v", entries)
	}
}

func TestSaveState_Concurrent(t *testing.T) {
	dir := t.TempDir()
	setStatePathForTest(filepath.Join(dir, "state.json"))
	t.Cleanup(func() { setStatePathForTest("") })

	sm := &StateManager{
		stateMap:     make(map[string]*SessionState),
		favorites:    []string{},
		favoritesSet: map[string]bool{},
	}
	done := make(chan struct{})
	for i := 0; i < 8; i++ {
		go func() {
			sm.saveState()
			done <- struct{}{}
		}()
	}
	for i := 0; i < 8; i++ {
		<-done
	}

	// 并发写后文件必须仍是合法 JSON。
	raw, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var probe map[string]interface{}
	if err := json.Unmarshal(raw, &probe); err != nil {
		t.Fatalf("concurrent save produced corrupt file: %v", err)
	}
}

func TestRestoreDeferredUntilSync(t *testing.T) {
	// Run() 里 restoreState 在初次 syncFromDB 成功之后才调用（收藏剪枝
	// 依赖 DB 数据）。这里只验证 restoreState 本身不依赖 stateMap 预填充
	// ——v3 收藏恢复不查 stateMap。
	path := filepath.Join(t.TempDir(), "state.json")
	setStatePathForTest(path)
	t.Cleanup(func() { setStatePathForTest("") })

	st := daemonState{Version: 3, SavedAt: time.Now().UnixMilli(), Favorites: []string{"ses_gone"}}
	b, _ := json.Marshal(st)
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}

	sm := &StateManager{
		stateMap:     make(map[string]*SessionState), // 空：DB 尚未同步
		favorites:    []string{},
		favoritesSet: map[string]bool{},
	}
	sm.restoreState()
	if len(sm.favorites) != 1 || sm.favorites[0] != "ses_gone" {
		t.Errorf("favorites = %v, want [ses_gone]（孤儿交给既有剪枝机制）", sm.favorites)
	}
}

// TestRestoreState_LegacyVersionsAccepted：v1/v2 旧文件（含 stuck/processes
// 段）正常加载——收藏恢复，多余段静默忽略。
func TestRestoreState_LegacyVersionsAccepted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	setStatePathForTest(path)
	t.Cleanup(func() { setStatePathForTest("") })

	legacy := map[string]interface{}{
		"version":   2,
		"savedAt":   123,
		"favorites": []string{"ses_old"},
		"stuck":     []map[string]interface{}{{"sessionId": "ses_x", "status": "PERMISSION"}},
		"processes": []map[string]interface{}{{"sessionId": "ses_x", "pid": 1, "lastSeenAt": 1}},
	}
	b, _ := json.Marshal(legacy)
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}

	sm := &StateManager{favorites: []string{}, favoritesSet: map[string]bool{}}
	sm.restoreState()
	if len(sm.favorites) != 1 || sm.favorites[0] != "ses_old" {
		t.Errorf("favorites = %v, want [ses_old]", sm.favorites)
	}
}

// TestRestoreState_FutureVersionRejected：更高版本静默跳过（全新开始）。
func TestRestoreState_FutureVersionRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	setStatePathForTest(path)
	t.Cleanup(func() { setStatePathForTest("") })

	st := daemonState{Version: 99, Favorites: []string{"ses_x"}}
	b, _ := json.Marshal(st)
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}

	sm := &StateManager{favorites: []string{}, favoritesSet: map[string]bool{}}
	sm.restoreState()
	if len(sm.favorites) != 0 {
		t.Errorf("favorites = %v, want empty for future version", sm.favorites)
	}
}
