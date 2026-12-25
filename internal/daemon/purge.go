// purge.go：影子库真删除出口的 daemon 侧实现（wire "purge" action）。
//
// 原 report.go 的底片导出已退役：底片文件机制被 "daily --skeletons"
// （stdout + 消费方自行重定向）取代，本文件只保留 shadowPurgeAction。
package daemon

import (
	"fmt"

	"github.com/tomasWade/octl/internal/manage"
)

// shadowPurgeAction 处理 "purge"：影子库的真删除出口。只允许清理已从
// opencode 消失的 session（活库里的先正常 delete），防止"看起来删了、
// 实际 opencode 里还活着"的错觉。
func (sm *StateManager) shadowPurgeAction(action ActionMsg) manage.Summary {
	summary := manage.Summary{Results: []manage.OpResult{}}
	if sm.shadowDB == nil {
		summary.Total = len(action.SessionIDs)
		summary.Failed = len(action.SessionIDs)
		for _, id := range action.SessionIDs {
			summary.Results = append(summary.Results, manage.OpResult{
				SessionID: id, Action: "purge", Success: false,
				Error: "shadow db not attached",
			})
		}
		return summary
	}
	alive, err := sm.db.ListSessions()
	if err != nil {
		summary.Total = len(action.SessionIDs)
		summary.Failed = len(action.SessionIDs)
		for _, id := range action.SessionIDs {
			summary.Results = append(summary.Results, manage.OpResult{
				SessionID: id, Action: "purge", Success: false,
				Error: fmt.Sprintf("list sessions: %v", err),
			})
		}
		return summary
	}
	aliveSet := make(map[string]struct{}, len(alive))
	for _, s := range alive {
		aliveSet[s.ID] = struct{}{}
	}
	summary.Total = len(action.SessionIDs)
	for _, id := range action.SessionIDs {
		if _, ok := aliveSet[id]; ok {
			summary.Failed++
			summary.Results = append(summary.Results, manage.OpResult{
				SessionID: id, Action: "purge", Success: false,
				Error: "session still alive in opencode; delete it first",
			})
			continue
		}
		n, err := sm.shadowDB.PurgeSessions([]string{id})
		switch {
		case err != nil:
			summary.Failed++
			summary.Results = append(summary.Results, manage.OpResult{
				SessionID: id, Action: "purge", Success: false,
				Error: fmt.Sprintf("shadow db: %v", err),
			})
		case n == 0:
			summary.Failed++
			summary.Results = append(summary.Results, manage.OpResult{
				SessionID: id, Action: "purge", Success: false,
				Error: "not found in shadow archive",
			})
		default:
			summary.Succeeded++
			summary.Results = append(summary.Results, manage.OpResult{
				SessionID: id, Action: "purge", Success: true,
			})
		}
	}
	return summary
}
