// state.go：daemon 内存态持久化——收藏写 ~/.local/share/octl/state.json，
// daemon 重启后恢复。
//
// v2 线（schema v3）：只持久化收藏。卡住态不再落盘——opencode v2 共享
// server 是权威，daemon 重启后经 active+permission 全量补偿恢复执行/等待
// 态；pid/tmux 进程映射随 sidebar 一起退役。旧版文件（v1/v2，含 stuck/
// processes 段）正常加载，多余段静默忽略。
//
// 写入时点（全部收敛到 saveState）：
//   - 收藏变更即写（handleFavoriteAction / removeFavorite 调用点）
//   - 30s ticker 顺带全量快照（幂等）
//   - SIGTERM/SIGINT 退出前 flush
package daemon

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/tomasWade/octl/internal/paths"
)

// daemonState 是 state.json 的落盘结构。
type daemonState struct {
	Version   int      `json:"version"`
	SavedAt   int64    `json:"savedAt"` // unix 毫秒
	Favorites []string `json:"favorites"`
}

// stateVersion 是当前 schema 版本。v3 = 仅收藏；restore 同时接受 v1/v2
// （多余段忽略）；其他版本静默跳过。
const stateVersion = 3

// statePathOverride 供测试注入 state.json 路径；空时用真实默认路径。
var statePathOverride string

// setStatePathForTest 注入/恢复 state 路径（空串恢复默认）。
func setStatePathForTest(path string) { statePathOverride = path }

// stateFilePath 返回 state.json 的路径。
func stateFilePath() string {
	if statePathOverride != "" {
		return statePathOverride
	}
	p, err := paths.StatePath()
	if err != nil {
		return ""
	}
	return p
}

// saveState 把当前内存态快照写入 state.json（临时文件 + rename
// 原子替换）。调用方负责持锁快照数据（本函数内部不再加锁，避免写文件
// 慢操作持锁）。失败只记日志。
func (sm *StateManager) saveState() {
	path := stateFilePath()
	if path == "" {
		return
	}

	sm.mu.Lock()
	st := daemonState{
		Version:   stateVersion,
		SavedAt:   time.Now().UnixMilli(),
		Favorites: append([]string(nil), sm.favorites...),
	}
	if st.Favorites == nil {
		st.Favorites = []string{}
	}
	sm.mu.Unlock()

	b, err := json.MarshalIndent(&st, "", "  ")
	if err != nil {
		log.Printf("[daemon] state: marshal: %v", err)
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		log.Printf("[daemon] state: mkdir: %v", err)
		return
	}
	// 唯一临时文件名：saveState 会被多个异步 goroutine 并发调用（收藏
	// 变更即写、周期快照、退出 flush），固定 tmp 名在 O_TRUNC 下会产生
	// 写交错的混合内容并被 rename 固化——CreateTemp 保证每次写入独立。
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		log.Printf("[daemon] state: createtemp: %v", err)
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		log.Printf("[daemon] state: write: %v", err)
		return
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		log.Printf("[daemon] state: close: %v", err)
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		log.Printf("[daemon] state: rename: %v", err)
	}
}

// restoreState 从 state.json 恢复收藏。必须在 syncFromDB 初次同步之后
// 调用（孤儿收藏交给既有剪枝机制清理）。文件缺失、解析失败或 version
// 不符时静默跳过（全新开始）。
func (sm *StateManager) restoreState() {
	path := stateFilePath()
	if path == "" {
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return // 文件不存在：首次运行，正常
	}
	var st daemonState
	if err := json.Unmarshal(b, &st); err != nil {
		log.Printf("[daemon] state: parse failed, starting fresh: %v", err)
		return
	}
	if st.Version < 1 || st.Version > stateVersion {
		log.Printf("[daemon] state: version %d unsupported, starting fresh", st.Version)
		return
	}

	sm.mu.Lock()
	defer sm.mu.Unlock()

	// 收藏：整表灌入，保序；孤儿不在此剪（既有 tombstone 扫描与删除
	// 联动剪枝会清理）。
	favRestored := 0
	for _, sid := range st.Favorites {
		if sid == "" || sm.favoritesSet[sid] {
			continue
		}
		sm.favorites = append(sm.favorites, sid)
		sm.favoritesSet[sid] = true
		favRestored++
	}
	if favRestored > 0 {
		log.Printf("[daemon] state: restored %d favorites", favRestored)
	}
}
