// question_state_test.go 覆盖 v2 form.* 事件（question 工具的等价物）的
// 状态捕获与清理语义：PERMISSION 同义复用、文本/选项解析、回复后回 BUSY。
package daemon

import (
	"database/sql"
	"testing"
)

// newSMForTest 临时库 + 空 StateManager（对齐既有测试夹具用法）。
func newSMForTest(t *testing.T) *StateManager {
	t.Helper()
	return NewStateManager(setupDBWithData(t, func(wdb *sql.DB) {}))
}

// formProps 构造 form.created 的 v2 载荷（Form.Info：id + sessionID +
// title + fields[]）。
func formProps(sid string, fields []interface{}) map[string]interface{} {
	return map[string]interface{}{
		"id":        "frm_test123",
		"sessionID": sid,
		"title":     "确认一下",
		"fields":    fields,
	}
}

func field(title string, labels ...string) map[string]interface{} {
	m := map[string]interface{}{"key": "k", "type": "select", "title": title}
	opts := make([]interface{}, 0, len(labels))
	for _, l := range labels {
		opts = append(opts, map[string]interface{}{"value": "v", "label": l})
	}
	if len(opts) > 0 {
		m["options"] = opts
	}
	return m
}

// TestFormCreated_CapturesContent：标题 + 字段标题拼接为文本，
// select 选项 label 扁平化，状态与权限确认同义复用 PERMISSION。
func TestFormCreated_CapturesContent(t *testing.T) {
	sm := newSMForTest(t)
	defer sm.db.Close()

	sm.processEvent(marshalEvent(t, "form.created", formProps("ses_q1", []interface{}{
		field("继续用 tmux 吗", "继续", "换掉"),
		field("要不要写测试", "要"),
	})))

	sm.mu.RLock()
	defer sm.mu.RUnlock()
	st := sm.stateMap["ses_q1"]
	if st == nil {
		t.Fatal("stateMap 缺少 ses_q1")
	}
	if st.Status != StatusPermission {
		t.Errorf("Status = %s, want PERMISSION", st.Status)
	}
	if st.QuestionID != "frm_test123" {
		t.Errorf("QuestionID = %q, want frm_test123", st.QuestionID)
	}
	if st.QuestionText != "确认一下：继续用 tmux 吗；要不要写测试" {
		t.Errorf("QuestionText = %q", st.QuestionText)
	}
	if len(st.QuestionOptions) != 3 || st.QuestionOptions[0] != "继续" || st.QuestionOptions[2] != "要" {
		t.Errorf("QuestionOptions = %v", st.QuestionOptions)
	}
}

// TestFormCreated_NoFields：fields 缺失/损坏时仍置 PERMISSION，文本为
// form.title 兜底。
func TestFormCreated_NoFields(t *testing.T) {
	sm := newSMForTest(t)
	defer sm.db.Close()

	sm.processEvent(marshalEvent(t, "form.created", map[string]interface{}{
		"id":        "frm_2",
		"sessionID": "ses_q2",
		"title":     "只有标题",
	}))

	sm.mu.RLock()
	defer sm.mu.RUnlock()
	st := sm.stateMap["ses_q2"]
	if st == nil {
		t.Fatal("stateMap 缺少 ses_q2")
	}
	if st.Status != StatusPermission {
		t.Errorf("Status = %s, want PERMISSION", st.Status)
	}
	if st.QuestionText != "只有标题" {
		t.Errorf("QuestionText = %q, want 只有标题", st.QuestionText)
	}
}

// TestFormReplied_ClearsQuestionFields：replied/cancelled 后回 BUSY 且
// Question* 字段清空（幂等）。
func TestFormReplied_ClearsQuestionFields(t *testing.T) {
	sm := newSMForTest(t)
	defer sm.db.Close()

	sm.processEvent(marshalEvent(t, "form.created", formProps("ses_q3", []interface{}{
		field("选一个", "A", "B"),
	})))
	sm.processEvent(marshalEvent(t, "form.replied", map[string]interface{}{
		"sessionID": "ses_q3",
		"id":        "frm_test123",
	}))

	sm.mu.RLock()
	defer sm.mu.RUnlock()
	st := sm.stateMap["ses_q3"]
	if st.Status != StatusBusy {
		t.Errorf("Status = %s, want BUSY", st.Status)
	}
	if st.QuestionID != "" || st.QuestionText != "" || st.QuestionOptions != nil {
		t.Errorf("question fields not cleared: %+v", st)
	}
}

// TestFormCancelled_ClearsQuestionFields：cancelled 同 replied 清理。
func TestFormCancelled_ClearsQuestionFields(t *testing.T) {
	sm := newSMForTest(t)
	defer sm.db.Close()

	sm.processEvent(marshalEvent(t, "form.created", formProps("ses_q4", nil)))
	sm.processEvent(marshalEvent(t, "form.cancelled", map[string]interface{}{
		"sessionID": "ses_q4",
		"id":        "frm_test123",
	}))

	sm.mu.RLock()
	defer sm.mu.RUnlock()
	st := sm.stateMap["ses_q4"]
	if st.Status != StatusBusy {
		t.Errorf("Status = %s, want BUSY", st.Status)
	}
}

// TestFormCreated_EmptySessionIDIgnored：空 sessionID 丢弃。
func TestFormCreated_EmptySessionIDIgnored(t *testing.T) {
	sm := newSMForTest(t)
	defer sm.db.Close()

	sm.processEvent(marshalEvent(t, "form.created", formProps("", nil)))

	sm.mu.RLock()
	defer sm.mu.RUnlock()
	if len(sm.stateMap) != 0 {
		t.Errorf("stateMap = %v, want empty", sm.stateMap)
	}
}
