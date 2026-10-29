// Package db provides database access for the opencode session manager.
// 面向 opencode v2 schema（v2.2.0 实测）：session_v2 / session_message /
// project。v1 的 message+part 双表在 v2 统一为 session_message，部件内嵌
// 在 data JSON 的 content 数组里，由本包在 Go 层展开。
package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	_ "modernc.org/sqlite"

	"github.com/tomasWade/octl/internal/types"
)

// ErrSessionNotFound 在数据库中未找到会话时返回。
var ErrSessionNotFound = errors.New("session not found")

// contentMsgTypes 是"对话内容消息"的类型集合：user / assistant / synthetic。
// v2 的 session_message 还包含 idle（执行结束标记）、compaction 等结构性
// 行，计数、末条消息推导、活动窗口、影子库喂料一律排除它们，保持与
// v1「message 表只有 user/assistant」语义对齐。
const contentMsgTypes = "('user','assistant','synthetic')"

// DB 表示用于会话数据的数据库连接。
type DB struct {
	db     *sql.DB
	dbPath string
}

// New 创建一个新的数据库连接。
// dbPath 应为 SQLite 数据库文件的路径。
// 以只读模式打开数据库以确保安全查询。
func New(dbPath string) (*DB, error) {
	// 以只读模式打开以确保安全的并发访问。
	// 注意：不要显式指定 _journal_mode=wal。opencode 可能以不同模式/锁
	// 持有数据库，WAL 读者会与之冲突并产生 disk I/O error (522)。
	// 使用最简单的 mode=ro 让 SQLite 自行决定如何读取。
	dsn := dbPath + "?mode=ro"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}

	return &DB{db: db, dbPath: dbPath}, nil
}

// Close 关闭数据库连接。
func (d *DB) Close() error {
	if d.db != nil {
		return d.db.Close()
	}
	return nil
}

// sessionColumns 是 session_v2 的投影列（ListSessions/GetSession 共用）。
const sessionColumns = `
COALESCE(s.id, '') as id,
COALESCE(s.project_id, '') as project_id,
COALESCE(s.parent_id, '') as parent_id,
COALESCE(s.slug, '') as slug,
COALESCE(s.directory, '') as directory,
COALESCE(s.title, '') as title,
COALESCE(s.version, '') as version,
COALESCE(s.agent, '') as agent,
COALESCE(s.model, '') as model,
COALESCE(s.cost, 0) as cost,
COALESCE(s.tokens_input, 0) as tokens_input,
COALESCE(s.tokens_output, 0) as tokens_output,
COALESCE(s.tokens_reasoning, 0) as tokens_reasoning,
COALESCE(s.tokens_cache_read, 0) as tokens_cache_read,
COALESCE(s.tokens_cache_write, 0) as tokens_cache_write,
COALESCE(s.time_created, 0) as time_created,
COALESCE(s.time_updated, 0) as time_updated,
COALESCE(s.time_compacting, 0) as time_compacting,
COALESCE(s.time_archived, 0) as time_archived,
COALESCE(s.path, '') as path,
COALESCE(s.workspace_id, '') as workspace_id,
COALESCE(s.summary_additions, 0) as summary_additions,
COALESCE(s.summary_deletions, 0) as summary_deletions,
COALESCE(s.summary_files, 0) as summary_files,
COALESCE(s.summary_diffs, '') as summary_diffs,
(SELECT COUNT(*) FROM session_message m
  WHERE m.session_id = s.id AND m.type IN ` + contentMsgTypes + `) as msg_count
FROM session_v2 s`

func scanSession(scanner interface{ Scan(...interface{}) error }) (types.Session, error) {
	var s types.Session
	err := scanner.Scan(
		&s.ID, &s.ProjectID, &s.ParentID, &s.Slug, &s.Directory, &s.Title, &s.Version,
		&s.Agent, &s.Model,
		&s.Cost, &s.TokensInput, &s.TokensOutput, &s.TokensReasoning,
		&s.TokensCacheRead, &s.TokensCacheWrite,
		&s.TimeCreated, &s.TimeUpdated, &s.TimeCompacting, &s.TimeArchived,
		&s.Path, &s.WorkspaceID,
		&s.SummaryAdditions, &s.SummaryDeletions, &s.SummaryFiles, &s.SummaryDiffs,
		&s.MessageCount,
	)
	return s, err
}

// ListSessions 从数据库返回所有会话，按创建时间降序排列。
func (d *DB) ListSessions() ([]types.Session, error) {
	rows, err := d.db.Query(`SELECT ` + sessionColumns + ` ORDER BY s.time_created DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var sessions []types.Session
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		sessions = append(sessions, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return sessions, nil
}

// GetSession 根据 ID 返回单个会话。
func (d *DB) GetSession(id string) (*types.Session, error) {
	s, err := scanSession(d.db.QueryRow(`SELECT `+sessionColumns+` WHERE s.id = ?`, id))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrSessionNotFound
		}
		return nil, err
	}
	return &s, nil
}

// GetSessionStats 返回关于会话的聚合统计信息。
func (d *DB) GetSessionStats() (*types.SessionStats, error) {
	query := `
SELECT
  COUNT(*) as total_sessions,
  COALESCE(SUM(CASE WHEN COALESCE(time_archived, 0) = 0 THEN 1 ELSE 0 END), 0) as active_sessions,
  COALESCE(SUM(cost), 0) as total_cost,
  COALESCE(SUM(tokens_input), 0) as total_tokens_input,
  COALESCE(SUM(tokens_output), 0) as total_tokens_output,
  COALESCE(SUM(tokens_reasoning), 0) as total_tokens_reasoning,
  COALESCE(SUM(tokens_cache_read), 0) as total_tokens_cache_read
FROM session_v2`

	var stats types.SessionStats
	err := d.db.QueryRow(query).Scan(
		&stats.TotalSessions,
		&stats.ActiveSessions,
		&stats.TotalCost,
		&stats.TotalTokensInput,
		&stats.TotalTokensOutput,
		&stats.TotalTokensReasoning,
		&stats.TotalTokensCacheRead,
	)
	if err != nil {
		return nil, err
	}
	return &stats, nil
}

// GetModelUsage 返回按模型分组的用量统计信息。v2 的 session_v2.model 列
// 实际为空（模型信息随 assistant 消息落库），因此取每条线最后一条
// assistant 消息的 model 字段做归属。
func (d *DB) GetModelUsage() ([]types.ModelUsage, error) {
	query := `
SELECT
  COALESCE(json_extract((SELECT sm.data FROM session_message sm
      WHERE sm.session_id = s.id AND sm.type = 'assistant'
      ORDER BY sm.seq DESC LIMIT 1), '$.model.id'), 'unknown') as model_id,
  COALESCE(json_extract((SELECT sm.data FROM session_message sm
      WHERE sm.session_id = s.id AND sm.type = 'assistant'
      ORDER BY sm.seq DESC LIMIT 1), '$.model.providerID'), 'unknown') as provider_id,
  COALESCE(SUM(tokens_input + tokens_output), 0) as token_count,
  COALESCE(SUM(cost), 0) as cost
FROM session_v2 s
GROUP BY 1, 2
ORDER BY cost DESC`

	rows, err := d.db.Query(query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var usages []types.ModelUsage
	for rows.Next() {
		var u types.ModelUsage
		if err := rows.Scan(&u.ModelID, &u.ProviderID, &u.TokenCount, &u.Cost); err != nil {
			return nil, err
		}
		usages = append(usages, u)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return usages, nil
}

// GetAllProjects 从数据库返回所有项目。
func (d *DB) GetAllProjects() ([]types.Project, error) {
	query := `SELECT id, worktree, COALESCE(vcs, '') as vcs, COALESCE(name, '') as name,
		COALESCE(time_created, 0), COALESCE(time_updated, 0) FROM project
		ORDER BY CASE WHEN id = 'global' THEN 0 ELSE 1 END, time_created DESC`

	rows, err := d.db.Query(query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var projects []types.Project
	for rows.Next() {
		var p types.Project
		if err := rows.Scan(&p.ID, &p.Worktree, &p.Vcs, &p.Name, &p.TimeCreated, &p.TimeUpdated); err != nil {
			return nil, err
		}
		projects = append(projects, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return projects, nil
}

// NewWritable 打开一个用于管理操作的读写连接。
func (d *DB) NewWritable() (*sql.DB, error) {
	return sql.Open("sqlite", d.dbPath)
}

// ---------------------------------------------------------------------------
// session_message 的 content 数组展开（v2 部件内嵌；无独立 part 表）
// ---------------------------------------------------------------------------

// contentElement 是 assistant 消息 data.content 数组元素的最小投影。
type contentElement struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// messageData 是 session_message.data 的可解析投影（user/assistant/synthetic
// 三类内容消息的字段并集）。
type messageData struct {
	Time struct {
		Created   *int64 `json:"created"`
		Streamed  *int64 `json:"streamed"`
		Completed *int64 `json:"completed"`
	} `json:"time"`
	Text    string           `json:"text"`
	Agent   string           `json:"agent"`
	Model   json.RawMessage  `json:"model"`
	Content []contentElement `json:"content"`
}

// parseMessageData 解析 data JSON；空串返回零值结构（不报错）。
func parseMessageData(data string) messageData {
	var md messageData
	if data == "" {
		return md
	}
	_ = json.Unmarshal([]byte(data), &md)
	return md
}

// GetSessionMessages 返回给定会话的全部对话消息（user/assistant/synthetic），
// 按消息时间升序展开为 MessagePart 序列：
//   - user/synthetic：$.text 平铺字段 → 单条部件
//   - assistant：content 数组中带 text 的元素逐条展开
//
// PartID 为合成 ID（消息ID#元素序号），仅供展示与分组稳定引用。
func (d *DB) GetSessionMessages(sessionID string) ([]types.MessagePart, error) {
	rows, err := d.db.Query(`
SELECT m.id, m.session_id, m.type, COALESCE(m.agent_hint, ''), COALESCE(m.model_hint, '{}'),
       COALESCE(m.data, ''), COALESCE(m.time_created, 0)
FROM (SELECT id, session_id, type, data, time_created,
        COALESCE(json_extract(data, '$.agent'), '') AS agent_hint,
        COALESCE(json_extract(data, '$.model'), '{}') AS model_hint
      FROM session_message) m
WHERE m.session_id = ? AND m.type IN `+contentMsgTypes+`
ORDER BY m.time_created ASC, m.id ASC`, sessionID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var parts []types.MessagePart
	for rows.Next() {
		var id, sid, mtype, agent, modelJSON, data string
		var t int64
		if err := rows.Scan(&id, &sid, &mtype, &agent, &modelJSON, &data, &t); err != nil {
			return nil, err
		}
		md := parseMessageData(data)
		switch mtype {
		case "user", "synthetic":
			if md.Text == "" {
				continue
			}
			parts = append(parts, types.MessagePart{
				PartID: id + "#0", MessageID: id, SessionID: sid,
				Role: mtype, Agent: agent, ModelInfo: modelJSON,
				Text: md.Text, TimeCreated: t,
			})
		case "assistant":
			for i, el := range md.Content {
				if el.Text == "" {
					continue
				}
				parts = append(parts, types.MessagePart{
					PartID: id + "#" + itoa(i), MessageID: id, SessionID: sid,
					Role: mtype, Agent: agent, ModelInfo: modelJSON,
					Text: el.Text, TimeCreated: t,
				})
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return parts, nil
}

// itoa 避免为下标转换引入 strconv 依赖分散（集中一处便于替换）。
func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b [20]byte
	pos := len(b)
	for i > 0 {
		pos--
		b[pos] = byte('0' + i%10)
		i /= 10
	}
	return string(b[pos:])
}

// GetLastMessageRoleCompleted 返回给定会话中最新内容消息的类型（role），
// 以及该消息 data.time.completed（unix 毫秒；0 表示尚未完成，例如
// assistant 消息仍在生成中）。会话没有内容消息时返回空、0、nil。
func (d *DB) GetLastMessageRoleCompleted(sessionID string) (role string, completedMs int64, err error) {
	query := `
SELECT m.type, COALESCE(json_extract(m.data, '$.time.completed'), 0)
FROM session_message m
WHERE m.session_id = ? AND m.type IN ` + contentMsgTypes + `
ORDER BY m.seq DESC LIMIT 1`

	err = d.db.QueryRow(query, sessionID).Scan(&role, &completedMs)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", 0, nil
		}
		return "", 0, err
	}
	return role, completedMs, nil
}

// LastMessage 是单个 session 末条内容消息的派生输入（role + completed）。
type LastMessage struct {
	Role      string
	Completed int64
}

// GetAllLastMessages 一条 SQL 批量返回全部 session 的末条内容消息
// role/completed（sessionID -> LastMessage）。供 daemon 的 DB 同步消 N+1。
// 无内容消息的 session 不出现在结果中。seq 有 (session_id, seq) 唯一
// 索引，MAX(seq) 无并列歧义。
func (d *DB) GetAllLastMessages() (map[string]LastMessage, error) {
	query := `
SELECT m.session_id, m.type, COALESCE(json_extract(m.data, '$.time.completed'), 0)
FROM session_message m
JOIN (
	SELECT session_id, MAX(seq) AS max_seq
	FROM session_message
	WHERE type IN ` + contentMsgTypes + `
	GROUP BY session_id
) latest ON m.session_id = latest.session_id AND m.seq = latest.max_seq`

	rows, err := d.db.Query(query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	result := make(map[string]LastMessage)
	for rows.Next() {
		var sid string
		var lm LastMessage
		if err := rows.Scan(&sid, &lm.Role, &lm.Completed); err != nil {
			return nil, err
		}
		result[sid] = lm
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// GetMessageActivity 返回时间窗口 [from, to) 内按 session 聚合的消息活动：
// 每个有内容消息的 session 的消息数与首末消息时间（unix 毫秒）。
func (d *DB) GetMessageActivity(from, to int64) ([]types.MessageActivity, error) {
	query := `
SELECT m.session_id, COUNT(*), COALESCE(MIN(m.time_created), 0), COALESCE(MAX(m.time_created), 0)
FROM session_message m
WHERE m.type IN ` + contentMsgTypes + ` AND m.time_created >= ? AND m.time_created < ?
GROUP BY m.session_id`

	rows, err := d.db.Query(query, from, to)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []types.MessageActivity
	for rows.Next() {
		var a types.MessageActivity
		if err := rows.Scan(&a.SessionID, &a.Count, &a.FirstAt, &a.LastAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// GetSessionExcerpts 返回日报摘要素材：
//   - firstUser：窗口 [from, to) 内首条用户消息的文本开头（user 消息的
//     $.text 平铺字段）
//   - lastAssistant：time_created < to 的最新一条 assistant 消息中 content
//     数组的 text 元素开头（按生成顺序拼接，SQL 层无关——Go 侧 rune 截断）
//
// 找不到对应消息时对应返回值为空字符串，不是错误。最终长度截断由调用方
// （daemon 层）按 rune 上限完成。
func (d *DB) GetSessionExcerpts(sessionID string, from, to int64) (firstUser, lastAssistant string, err error) {
	firstUser, err = d.excerptFirstUser(sessionID, from, to)
	if err != nil {
		return "", "", err
	}
	lastAssistant, err = d.excerptLastAssistant(sessionID, to)
	if err != nil {
		return "", "", err
	}
	return firstUser, lastAssistant, nil
}

// excerptPartLimit 是单个 text 元素在截断时保留的 rune 数上限，
// 略高于 daemon 层的最终上限，留出拼接余量。
const excerptPartLimit = 620

// excerptPartCount 是摘录拼接的最大 text 元素数（对应 v1 每消息最多
// 取 8 个 text part 的口径）。
const excerptPartCount = 8

// excerptFirstUser 取窗口内首条 user 消息的平铺文本（SQL substr 按
// codepoint 截断即可——单字段无拼接）。
func (d *DB) excerptFirstUser(sessionID string, from, to int64) (string, error) {
	var text string
	err := d.db.QueryRow(`
SELECT COALESCE(substr(COALESCE(json_extract(data, '$.text'), ''), 1, ?), '')
FROM session_message
WHERE session_id = ? AND type = 'user' AND time_created >= ? AND time_created < ?
ORDER BY seq ASC LIMIT 1`, excerptPartLimit, sessionID, from, to).Scan(&text)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	return text, nil
}

// excerptLastAssistant 取 to 之前最后一条 assistant 消息，content 数组的
// text 元素（不含 reasoning）按序拼接，单元素 rune 截断。
func (d *DB) excerptLastAssistant(sessionID string, to int64) (string, error) {
	var data string
	err := d.db.QueryRow(`
SELECT COALESCE(data, '') FROM session_message
WHERE session_id = ? AND type = 'assistant' AND time_created < ?
ORDER BY seq DESC LIMIT 1`, sessionID, to).Scan(&data)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	md := parseMessageData(data)
	var texts []string
	for _, el := range md.Content {
		if el.Type != "text" || el.Text == "" {
			continue
		}
		if runes := []rune(el.Text); len(runes) > excerptPartLimit {
			texts = append(texts, string(runes[:excerptPartLimit]))
		} else {
			texts = append(texts, el.Text)
		}
		if len(texts) >= excerptPartCount {
			break
		}
	}
	return strings.Join(texts, "\n"), nil
}

// skeletonPartLimit 是骨架查询中单条用户消息文本在 SQL 层预截断的字符数
// （sqlite substr 按 codepoint 计数）。骨架是底片/讣告的存储层，上限比
// 摘录宽松：用户消息罕见超过千字符，超长粘贴截断即可。
const skeletonPartLimit = 1000

// skeletonEntryLimit 单条消息拼接后的 rune 上限（防御）。
const skeletonEntryLimit = 2000

// GetUserSkeleton 取 session 在 [from, to) 窗口内全部用户消息的骨架
// （v2 user 消息为 $.text 平铺字段，无需 part 拼接）。from=0 表示全史。
// 排序按消息时间升序。
func (d *DB) GetUserSkeleton(sessionID string, from, to int64) ([]types.SkeletonEntry, error) {
	rows, err := d.db.Query(`
SELECT COALESCE(substr(COALESCE(json_extract(data, '$.text'), ''), 1, ?), ''), COALESCE(time_created, 0)
FROM session_message
WHERE session_id = ? AND type = 'user' AND time_created >= ? AND time_created < ?
  AND COALESCE(json_extract(data, '$.text'), '') != ''
ORDER BY seq ASC`, skeletonPartLimit, sessionID, from, to)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []types.SkeletonEntry
	for rows.Next() {
		var text string
		var t int64
		if err := rows.Scan(&text, &t); err != nil {
			return nil, err
		}
		if runes := []rune(text); len(runes) > skeletonEntryLimit {
			text = string(runes[:skeletonEntryLimit]) + "…"
		}
		out = append(out, types.SkeletonEntry{TimeMs: t, Text: text})
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// 影子库增量对账查询（watermark 增量拉取；配合 internal/shadow 使用）
// ---------------------------------------------------------------------------

// ShadowSessionRow 是对账用的 session 投影：影子库需要的字段子集。
type ShadowSessionRow struct {
	ID         string
	Title      string
	ProjectID  string
	Directory  string
	CreatedMs  int64
	UpdatedMs  int64
	ArchivedMs int64
	MsgCount   int64
	Cost       float64
}

// ShadowMessageRow 是对账用的 message 投影：消息元数据（正文部件在
// PartsUpdatedSince / TextPartsOfMessages 展开）。
type ShadowMessageRow struct {
	ID        string
	SessionID string
	Role      string
	Agent     string
	ModelJSON string
	CreatedMs int64
	UpdatedMs int64
}

// ShadowPartRow 是对账用的 part 投影：只含 text / reasoning 元素。
// v2 无独立 part 表，ID 为合成 ID（消息ID#content下标），幂等 upsert
// 依赖其确定性。
type ShadowPartRow struct {
	ID        string
	MessageID string
	SessionID string
	Kind      string
	Text      string
	CreatedMs int64
	UpdatedMs int64
}

// shadowSessionSelect 是 session 投影的共用 SELECT 串。
const shadowSessionSelect = `
SELECT s.id, COALESCE(s.title, ''), COALESCE(s.project_id, ''), COALESCE(s.directory, ''),
       COALESCE(s.time_created, 0), COALESCE(s.time_updated, 0), COALESCE(s.time_archived, 0),
       COALESCE(s.cost, 0),
       (SELECT COUNT(*) FROM session_message m WHERE m.session_id = s.id AND m.type IN ` + contentMsgTypes + `)
FROM session_v2 s`

func scanShadowSession(scanner interface{ Scan(...interface{}) error }) (ShadowSessionRow, error) {
	var r ShadowSessionRow
	err := scanner.Scan(&r.ID, &r.Title, &r.ProjectID, &r.Directory, &r.CreatedMs, &r.UpdatedMs, &r.ArchivedMs, &r.Cost, &r.MsgCount)
	return r, err
}

// SessionsUpdatedSince 按 time_updated 水位增量读取 session 投影。
// watermark=0 时全量（首次即回填）。time_updated 可能同毫秒多行，
// 用 >= 配合幂等 upsert，重叠重放无害。
func (d *DB) SessionsUpdatedSince(watermark int64) ([]ShadowSessionRow, error) {
	rows, err := d.db.Query(shadowSessionSelect+`
WHERE COALESCE(s.time_updated, 0) >= ? ORDER BY s.time_updated ASC`, watermark)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ShadowSessionRow
	for rows.Next() {
		r, err := scanShadowSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SessionsByIDs 读取指定 session 投影（定向对账用；顺序不定）。
// ids 分块查询；不存在的 id 静默跳过。
func (d *DB) SessionsByIDs(ids []string) ([]ShadowSessionRow, error) {
	var out []ShadowSessionRow
	err := d.forEachChunk(ids, func(placeholders string, args []interface{}) error {
		rows, err := d.db.Query(shadowSessionSelect+` WHERE s.id IN (`+placeholders+`)`, args...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			r, err := scanShadowSession(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// chunkSize 控制 IN (...) 列表长度，避开 SQLite 变量数上限。
const chunkSize = 500

// forEachChunk 把 ids 切成 ≤chunkSize 的块并对每块调用 fn（传入占位符
// 串与参数切片）。
func (d *DB) forEachChunk(ids []string, fn func(string, []interface{}) error) error {
	for len(ids) > 0 {
		chunk := ids
		if len(chunk) > chunkSize {
			chunk = chunk[:chunkSize]
		}
		ids = ids[len(chunk):]

		placeholders := strings.Repeat("?,", len(chunk))
		placeholders = placeholders[:len(placeholders)-1]
		args := make([]interface{}, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		if err := fn(placeholders, args); err != nil {
			return err
		}
	}
	return nil
}

// shadowMessageSelect 是消息元数据投影的共用 SELECT 串。
const shadowMessageSelect = `
SELECT m.id, m.session_id, m.type,
       COALESCE(json_extract(m.data, '$.agent'), ''),
       COALESCE(json_extract(m.data, '$.model'), '{}'),
       COALESCE(m.time_created, 0), COALESCE(m.time_updated, 0)
FROM session_message m`

func scanShadowMessage(scanner interface{ Scan(...interface{}) error }) (ShadowMessageRow, error) {
	var r ShadowMessageRow
	err := scanner.Scan(&r.ID, &r.SessionID, &r.Role, &r.Agent, &r.ModelJSON, &r.CreatedMs, &r.UpdatedMs)
	return r, err
}

// MessagesUpdatedSince 按 message.time_updated 水位增量读取内容消息
// 元数据（含 synthetic）。流式生成中消息行会持续更新 time_updated，
// 完成态在下一轮对账自然覆盖。
func (d *DB) MessagesUpdatedSince(watermark int64) ([]ShadowMessageRow, error) {
	rows, err := d.db.Query(shadowMessageSelect+`
WHERE m.type IN `+contentMsgTypes+` AND COALESCE(m.time_updated, 0) >= ?
ORDER BY m.time_updated ASC`, watermark)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ShadowMessageRow
	for rows.Next() {
		r, err := scanShadowMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// MessagesOfSessions 读取指定 session 的全部内容消息元数据（定向对账用，
// 用于删除前最后一搏：session 行可能已消失，但若还在则连消息一起抢救）。
func (d *DB) MessagesOfSessions(sessionIDs []string) ([]ShadowMessageRow, error) {
	var out []ShadowMessageRow
	err := d.forEachChunk(sessionIDs, func(placeholders string, args []interface{}) error {
		rows, err := d.db.Query(shadowMessageSelect+`
WHERE m.session_id IN (`+placeholders+`) AND m.type IN `+contentMsgTypes+`
ORDER BY m.time_created ASC`, args...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			r, err := scanShadowMessage(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// ShadowPartWithMessage 是部件水位扫描的结果：部件行 + 其父消息元数据。
type ShadowPartWithMessage struct {
	Part    ShadowPartRow
	Message ShadowMessageRow
}

// expandContentParts 把一条内容消息的 data JSON 展开为 text / reasoning
// 部件行（合成 PartID = 消息ID#content下标）。
func expandContentParts(msg ShadowMessageRow, data string) []ShadowPartRow {
	md := parseMessageData(data)
	switch msg.Role {
	case "user", "synthetic":
		if md.Text == "" {
			return nil
		}
		return []ShadowPartRow{{
			ID: msg.ID + "#0", MessageID: msg.ID, SessionID: msg.SessionID,
			Kind: "text", Text: md.Text,
			CreatedMs: msg.CreatedMs, UpdatedMs: msg.UpdatedMs,
		}}
	case "assistant":
		var out []ShadowPartRow
		for i, el := range md.Content {
			if (el.Type != "text" && el.Type != "reasoning") || el.Text == "" {
				continue
			}
			out = append(out, ShadowPartRow{
				ID: msg.ID + "#" + itoa(i), MessageID: msg.ID, SessionID: msg.SessionID,
				Kind: el.Type, Text: el.Text,
				CreatedMs: msg.CreatedMs, UpdatedMs: msg.UpdatedMs,
			})
		}
		return out
	}
	return nil
}

// PartsUpdatedSince 按消息 time_updated 水位增量读取 text / reasoning
// 部件及其父消息元数据。v2 部件内嵌在消息 content 数组中，部件水位即
// 消息水位（同一行驱动），迟到部件与消息更新天然同步。
func (d *DB) PartsUpdatedSince(watermark int64) ([]ShadowPartWithMessage, error) {
	rows, err := d.db.Query(`
SELECT m.id, m.session_id, m.type,
       COALESCE(json_extract(m.data, '$.agent'), ''),
       COALESCE(json_extract(m.data, '$.model'), '{}'),
       COALESCE(m.time_created, 0), COALESCE(m.time_updated, 0),
       COALESCE(m.data, '')
FROM session_message m
WHERE m.type IN `+contentMsgTypes+` AND COALESCE(m.time_updated, 0) >= ?
ORDER BY m.time_updated ASC`, watermark)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []ShadowPartWithMessage
	for rows.Next() {
		var msg ShadowMessageRow
		var data string
		if err := rows.Scan(&msg.ID, &msg.SessionID, &msg.Role, &msg.Agent, &msg.ModelJSON, &msg.CreatedMs, &msg.UpdatedMs, &data); err != nil {
			return nil, err
		}
		for _, part := range expandContentParts(msg, data) {
			out = append(out, ShadowPartWithMessage{Part: part, Message: msg})
		}
	}
	return out, rows.Err()
}

// TextPartsOfMessages 读取给定消息的 text / reasoning 部件（按 content
// 数组顺序）。tool / step-start 等元素不进影子库。
func (d *DB) TextPartsOfMessages(messageIDs []string) ([]ShadowPartRow, error) {
	var out []ShadowPartRow
	err := d.forEachChunk(messageIDs, func(placeholders string, args []interface{}) error {
		rows, err := d.db.Query(`
SELECT m.id, m.session_id, m.type,
       COALESCE(json_extract(m.data, '$.agent'), ''),
       COALESCE(json_extract(m.data, '$.model'), '{}'),
       COALESCE(m.time_created, 0), COALESCE(m.time_updated, 0),
       COALESCE(m.data, '')
FROM session_message m
WHERE m.id IN (`+placeholders+`) AND m.type IN `+contentMsgTypes, args...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var msg ShadowMessageRow
			var data string
			if err := rows.Scan(&msg.ID, &msg.SessionID, &msg.Role, &msg.Agent, &msg.ModelJSON, &msg.CreatedMs, &msg.UpdatedMs, &data); err != nil {
				return err
			}
			out = append(out, expandContentParts(msg, data)...)
		}
		return rows.Err()
	})
	return out, err
}
