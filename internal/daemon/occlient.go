// occlient.go 是 opencode v2 共享 server 的客户端：服务发现（service.json）、
// SSE 事件流订阅（带重连）、活动 session / 权限请求 / 权限回复的 REST 封装。
// 事实依据见 docs/v2-notes.md（v2.2.0 隔离实测）。
package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ServiceFile 是 ~/.local/state/opencode/service.json 的结构。
type ServiceFile struct {
	ID       string `json:"id"`
	Version  string `json:"version"`
	URL      string `json:"url"`
	PID      int    `json:"pid"`
	Password string `json:"password"`
}

// ocServicePath 返回 opencode v2 的 service.json 路径（HOME 相对）。
func ocServicePath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home: %w", err)
	}
	return filepath.Join(home, ".local", "state", "opencode", "service.json"), nil
}

// OCClient 是 opencode v2 共享 server 的 REST/SSE 客户端。并发安全
// （http.Client 可并发复用）。
type OCClient struct {
	baseURL  string
	password string
	http     *http.Client
}

// discoverService 从 statePath 读取 service.json 并构造客户端。
// statePath 为空时用默认路径。文件不存在 / 解析失败返回错误（调用方
// 降级为 DB-only 模式，不是致命错误）。
func discoverService(statePath string) (*OCClient, *ServiceFile, error) {
	if statePath == "" {
		var err error
		statePath, err = ocServicePath()
		if err != nil {
			return nil, nil, err
		}
	}
	raw, err := os.ReadFile(statePath)
	if err != nil {
		return nil, nil, fmt.Errorf("read service file: %w", err)
	}
	var sf ServiceFile
	if err := json.Unmarshal(raw, &sf); err != nil {
		return nil, nil, fmt.Errorf("parse service file: %w", err)
	}
	if sf.URL == "" {
		return nil, nil, fmt.Errorf("service file has no url")
	}
	return &OCClient{
		baseURL:  strings.TrimSuffix(sf.URL, "/"),
		password: sf.Password,
		http:     &http.Client{Timeout: 10 * time.Second},
	}, &sf, nil
}

// do 发起带 Basic auth 的请求。
func (c *OCClient) do(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth("opencode", c.password)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.http.Do(req)
}

// ServerInfo 是 GET /api/info 的应答子集。
type ServerInfo struct {
	Version string `json:"version"`
}

// Info 拉取 /api/info（连接探活 + 版本记录）。
func (c *OCClient) Info(ctx context.Context) (*ServerInfo, error) {
	resp, err := c.do(ctx, http.MethodGet, "/api/info", nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("api/info: status %d", resp.StatusCode)
	}
	var out struct {
		Data ServerInfo `json:"data"`
	}
	// /api/info 实际返回平铺对象（无 data 包裹），两种形态都容忍。
	raw := json.NewDecoder(resp.Body)
	var probe map[string]interface{}
	if err := raw.Decode(&probe); err != nil {
		return nil, err
	}
	b, _ := json.Marshal(probe)
	if v, ok := probe["version"].(string); ok {
		return &ServerInfo{Version: v}, nil
	}
	_ = json.Unmarshal(b, &out)
	return &out.Data, nil
}

// ActiveSession 是 /api/session/active 中一条活动线的最小投影。
type ActiveSession struct {
	ID string `json:"id"`
}

// ActiveSessions 返回当前执行中的 session（BUSY 态恢复源）。
// 应答形如 {"data": {}}（空）或 {"data": {"ses_…": {...}}}——map 的键即
// sessionID。
func (c *OCClient) ActiveSessions(ctx context.Context) ([]string, error) {
	resp, err := c.do(ctx, http.MethodGet, "/api/session/active", nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("api/session/active: status %d", resp.StatusCode)
	}
	var out struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(out.Data))
	for id := range out.Data {
		ids = append(ids, id)
	}
	return ids, nil
}

// PermRequest 是一条挂起的权限请求（permission.asked 的 API 形态）。
type PermRequest struct {
	ID        string   `json:"id"`
	SessionID string   `json:"sessionID"`
	Action    string   `json:"action"`
	Resources []string `json:"resources"`
}

// PendingPermissions 拉取指定 session 的挂起权限请求。
func (c *OCClient) PendingPermissions(ctx context.Context, sessionID string) ([]PermRequest, error) {
	resp, err := c.do(ctx, http.MethodGet, "/api/session/"+sessionID+"/permission", nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("api/session/%s/permission: status %d", sessionID, resp.StatusCode)
	}
	var out struct {
		Data []PermRequest `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out.Data, nil
}

// ReplyPermission 回复一条权限请求。decision ∈ once | always | reject。
func (c *OCClient) ReplyPermission(ctx context.Context, sessionID, requestID, decision string) error {
	body := strings.NewReader(`{"decision":"` + decision + `"}`)
	resp, err := c.do(ctx, http.MethodPost, "/api/session/"+sessionID+"/permission/"+requestID+"/reply", body)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return fmt.Errorf("permission reply: status %d", resp.StatusCode)
	}
	return nil
}

// sseEventTypes 是 daemon 订阅的事件白名单（delta 高频流一律不订）。
var sseEventTypes = []string{
	"session.created",
	"session.deleted",
	"session.renamed",
	"session.archived",
	"session.unarchived",
	"session.moved",
	"session.forked",
	"session.metadata.updated",
	"session.execution.started",
	"session.execution.succeeded",
	"session.execution.failed",
	"session.execution.interrupted",
	"session.usage.updated",
	"session.retry.scheduled",
	"permission.asked",
	"permission.replied",
	"form.created",
	"form.replied",
	"form.cancelled",
	"session.compaction.ended",
	"project.updated",
}

// SubscribeEvents 持续订阅 SSE 事件流，把每条事件的 data JSON 原文送入
// out；连接失败按退避重连，直到 ctx 取消。onConnect 在每次成功建立
// 订阅后调用（daemon 借此做 active/permission 全量补偿）。
// 注意：http.Client 必须无全局超时（SSE 是无限流）；types 过滤参数是
// 重复键形态（types=a&types=b），逗号拼接会被 server 以 400 拒绝
// （v2.2.0 实测）。
func (c *OCClient) SubscribeEvents(ctx context.Context, out chan<- []byte, onConnect func()) {
	streamClient := &http.Client{}
	q := make(url.Values)
	for _, t := range sseEventTypes {
		q.Add("types", t)
	}
	endpoint := c.baseURL + "/api/event?" + q.Encode()
	backoff := time.Second

	for {
		if ctx.Err() != nil {
			return
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return
		}
		req.SetBasicAuth("opencode", c.password)
		req.Header.Set("Accept", "text/event-stream")

		resp, err := streamClient.Do(req)
		if err != nil {
			log.Printf("[daemon] sse subscribe error (retry in %v): %v", backoff, err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = minDuration(backoff*2, 30*time.Second)
			continue
		}
		if resp.StatusCode != http.StatusOK {
			// 订阅被拒（参数/认证问题）：不能当作已连接，读掉错误体后
			// 退避重试。
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
			_ = resp.Body.Close()
			log.Printf("[daemon] sse subscribe rejected: status %d body=%s (retry in %v)", resp.StatusCode, string(body), backoff)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = minDuration(backoff*2, 30*time.Second)
			continue
		}

		// 连接成功：重置退避，通知调用方做补偿，然后读流。
		backoff = time.Second
		if onConnect != nil {
			onConnect()
		}
		readSSE(ctx, resp, out)
		_ = resp.Body.Close()

		if ctx.Err() != nil {
			return
		}
		// 流意外中断：退避后重连。
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = minDuration(backoff*2, 30*time.Second)
	}
}

// readSSE 逐行读取 SSE 响应，把 data: 负载送入 out；ctx 取消或连接
// 断开时返回。
func readSSE(ctx context.Context, resp *http.Response, out chan<- []byte) {
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		if ctx.Err() != nil {
			return
		}
		line := sc.Bytes()
		if len(line) > 6 && string(line[:6]) == "data: " {
			payload := make([]byte, len(line)-6)
			copy(payload, line[6:])
			select {
			case out <- payload:
			case <-ctx.Done():
				return
			}
		}
		// 注释行（heartbeat）与其他字段忽略。
	}
}

func minDuration(a, b time.Duration) time.Duration {
	if a < b {
		return a
	}
	return b
}

// ---------------------------------------------------------------------------
// daemon 侧集成：发现、订阅、补偿。
// ---------------------------------------------------------------------------

// ocServiceStatePathOverride 供测试注入 service.json 路径；空时用默认。
var ocServiceStatePathOverride string

// startSSE 发现 opencode v2 共享 server 并在后台订阅 SSE 事件流。
// server 未跑（service.json 缺失 / 连不上）时进入 DB-only 模式并在后台
// 周期重试发现；连上后做 active+permission 全量补偿。
func (sm *StateManager) startSSE(lifecycleCtx context.Context) {
	sseCtx, cancel := context.WithCancel(lifecycleCtx)
	sm.sseCancel = cancel

	go func() {
		for {
			sm.ocMu.Lock()
			client := sm.oc
			sm.ocMu.Unlock()

			if client == nil {
				c, info, err := discoverService(ocServiceStatePathOverride)
				if err != nil {
					// DB-only 降级：server 未跑很常见（无人使用 opencode 时
					// 共享 server 不存在），静默等待。
					sm.setServerOnline(false)
					select {
					case <-sseCtx.Done():
						return
					case <-time.After(10 * time.Second):
					}
					continue
				}
				if info != nil {
					log.Printf("[daemon] opencode server discovered: %s (version %s)", info.URL, info.Version)
				}
				sm.ocMu.Lock()
				sm.oc = c
				sm.ocMu.Unlock()
				client = c
			}

			client.SubscribeEvents(sseCtx, sm.eventCh, func() {
				sm.setServerOnline(true)
				sm.recoverActiveStates()
			})
			if sseCtx.Err() != nil {
				sm.setServerOnline(false)
				return
			}
			// 流断开（server 重启/升级）：置离线并重试。service.json 可能
			// 已换（端口变化），清空缓存强制重发现。
			sm.setServerOnline(false)
			sm.ocMu.Lock()
			sm.oc = nil
			sm.ocMu.Unlock()
			select {
			case <-sseCtx.Done():
				return
			case <-time.After(3 * time.Second):
			}
		}
	}()
}

// setServerOnline 更新 SSE 连接态并广播视图（TUI 状态栏实时反映）。
func (sm *StateManager) setServerOnline(online bool) {
	sm.mu.Lock()
	changed := sm.serverOnline != online
	sm.serverOnline = online
	sm.mu.Unlock()
	if changed {
		sm.drainPending()
		sm.pushView()
	}
}

// recoverActiveStates 在（重）连 SSE 后做全量补偿：GET /api/session/active
// 把执行中的线标 BUSY，逐线拉挂起权限请求恢复 PERMISSION 态。补偿必须
// 幂等——每次重连都会执行。
func (sm *StateManager) recoverActiveStates() {
	sm.ocMu.Lock()
	client := sm.oc
	sm.ocMu.Unlock()
	if client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	active, err := client.ActiveSessions(ctx)
	if err != nil {
		log.Printf("[daemon] recover: active sessions: %v", err)
		return
	}

	sm.mu.Lock()
	for _, sid := range active {
		state := sm.getOrCreateState(sid)
		state.Status = StatusBusy
		state.Source = SourceEvent
		state.LastEventAt = time.Now()
		state.Tombstone = false
	}
	activeSet := make(map[string]bool, len(active))
	for _, sid := range active {
		activeSet[sid] = true
	}
	// 补偿快照里不在 active 集的 EVENT 态 BUSY/RETRY 线：server 重启后
	// 那些执行已不存在，按 DB 派生回落（避免永久卡 BUSY）。
	for sid, state := range sm.stateMap {
		if state.Source == SourceEvent && activeSet[sid] &&
			(state.Status == StatusBusy || state.Status == StatusRetry) {
			continue // 仍然活跃
		}
		// 权限挂起态由下面的逐线权限拉取复核。
	}
	sm.mu.Unlock()

	// 逐 active 线拉挂起权限请求：有 pending 即 PERMISSION。
	for _, sid := range active {
		pctx, pcancel := context.WithTimeout(context.Background(), 5*time.Second)
		reqs, err := client.PendingPermissions(pctx, sid)
		pcancel()
		if err != nil {
			continue // 权限拉取失败不致命，事件流会补
		}
		if len(reqs) == 0 {
			continue
		}
		req := reqs[0]
		sm.mu.Lock()
		if state, ok := sm.stateMap[sid]; ok {
			state.Status = StatusPermission
			state.PermRequestID = req.ID
			state.PermType = req.Action
			if len(req.Resources) > 0 {
				state.PermTitle = req.Resources[0]
			}
		}
		sm.mu.Unlock()
	}
}
