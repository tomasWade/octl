// find.go：wire "find" 方法——影子库内容检索的 session 级汇总。
//
// 定位：给消费方（skill / agent / 脚本）一个"按内容找线"的入口。骨架
// （daily --skeletons）回答"用户都提了什么"，find 回答"这句话在哪条线
// 里出现过（包括 AI 侧输出）"。命中只到 session 级，原文深读走
// "messages" 请求。
package daemon

import (
	"fmt"
	"strings"

	"github.com/tomasWade/octl/internal/shadow"
)

// handleFind 处理 "find" 请求：参数校验 → project 名/id 解析 → 影子库检索。
func (sm *StateManager) handleFind(cl *clientConn, req RequestMsg) {
	fail := func(format string, args ...interface{}) {
		cl.write(ResponseMsg{Type: "response", ID: req.ID, Ok: false,
			Error: fmt.Sprintf(format, args...)})
	}
	if sm.shadowDB == nil {
		fail("find requires the shadow archive (shadow db not attached)")
		return
	}
	if strings.TrimSpace(req.Contains) == "" && strings.TrimSpace(req.Title) == "" {
		fail("find requires contains or title (at least one search criterion)")
		return
	}
	switch req.Role {
	case "", "user", "assistant":
	default:
		fail("find role must be user or assistant, got %q", req.Role)
		return
	}
	if req.From < 0 || req.To < 0 || (req.From > 0 && req.To <= req.From) {
		fail("find window must satisfy 0 < from < to (unix ms), got from=%d to=%d", req.From, req.To)
		return
	}
	projectID := req.Project
	if projectID != "" {
		id, err := sm.resolveProjectArg(projectID)
		if err != nil {
			fail("%v", err)
			return
		}
		projectID = id
	}
	hits, err := sm.shadowDB.FindSessions(shadow.FindQuery{
		Contains:  req.Contains,
		Role:      req.Role,
		Title:     req.Title,
		ProjectID: projectID,
		From:      req.From,
		To:        req.To,
		Limit:     req.Limit,
	})
	if err != nil {
		fail("find: %v", err)
		return
	}
	results := make([]FindSessionResult, 0, len(hits))
	for _, h := range hits {
		results = append(results, FindSessionResult{
			SessionID:    h.SessionID,
			Title:        h.Title,
			ProjectID:    h.ProjectID,
			Deleted:      h.Deleted,
			DeletedAtMs:  h.DeletedAtMs,
			MatchCount:   h.MatchCount,
			FirstMatchMs: h.FirstMatchMs,
			LastMatchMs:  h.LastMatchMs,
			Snippet:      h.Snippet,
		})
	}
	cl.write(ResponseMsg{Type: "response", ID: req.ID, Ok: true, Find: results})
}

// resolveProjectArg 把 find 的 project 参数解析为 project id：先按 id 精确
// 命中，否则按项目名（不区分大小写）唯一命中。影子库只存 project_id，
// 名字解析走 opencode DB 的 project 表。
func (sm *StateManager) resolveProjectArg(arg string) (string, error) {
	projects, err := sm.db.GetAllProjects()
	if err != nil {
		return "", fmt.Errorf("find: list projects: %w", err)
	}
	for _, p := range projects {
		if p.ID == arg {
			return p.ID, nil
		}
	}
	var hits []string
	for _, p := range projects {
		if strings.EqualFold(p.Name, arg) {
			hits = append(hits, p.ID)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return "", fmt.Errorf("find: unknown project %q (use project id or exact name)", arg)
	default:
		return "", fmt.Errorf("find: project name %q matches multiple ids: %v", arg, hits)
	}
}
