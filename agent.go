package main

// Agent 接入层（v2.0.0）：MCP（Streamable HTTP 无状态）+ REST 双通道，
// 共用同一批核心函数与同一把 Bearer 密钥。仅局域网：所有路由先过
// lanOnly 中间件（私有网段 + 回环 + 链路本地），公网来源直接拒绝，
// 不依赖“路由器不转发端口”这一层。密钥在 5155 管理页生成/轮换/吊销，
// 只回显一次，服务端只存 SHA-256 哈希（config.json 的 agent_key_hash）。

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---- 局域网来源限制 ----

func isLANAddr(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

func lanOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLANAddr(r.RemoteAddr) {
			writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "仅允许局域网访问"})
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ---- 密钥 ----

func hashAgentKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func newAgentKey() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return "owk_" + hex.EncodeToString(b)
}

func agentKeySet() bool { return getConfig().AgentKeyHash != "" }

func agentAuthed(r *http.Request) bool {
	stored := getConfig().AgentKeyHash
	if stored == "" {
		return false
	}
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, "Bearer ") {
		return false
	}
	key := strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
	if key == "" {
		return false
	}
	got := hashAgentKey(key)
	return subtle.ConstantTimeCompare([]byte(got), []byte(stored)) == 1
}

func requireAgentAuth(w http.ResponseWriter, r *http.Request) bool {
	if !agentAuthed(r) {
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "未授权：需要有效的 Bearer 密钥（在 5155 管理页生成）"})
		return false
	}
	return true
}

// 管理页密钥管理：生成/轮换（POST，只回显一次）、吊销（DELETE）、状态（GET）。
// 必须已设置管理密码且已登录，未设密码的 setup 阶段不许生成。
func agentKeyHandler(w http.ResponseWriter, r *http.Request) {
	if getConfig().AdminHash == "" || !authed(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "未登录"})
		return
	}
	switch r.Method {
	case "GET":
		writeJSON(w, 200, map[string]any{"ok": true, "agent_key_set": agentKeySet()})
	case "POST":
		key := newAgentKey()
		cfgMu.Lock()
		cfg.AgentKeyHash = hashAgentKey(key)
		err := saveConfigLocked()
		cfgMu.Unlock()
		if err != nil {
			writeJSON(w, 500, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "key": key, "message": "密钥只显示这一次，请立即保存；服务端只存哈希，丢失只能重新生成"})
	case "DELETE":
		cfgMu.Lock()
		cfg.AgentKeyHash = ""
		err := saveConfigLocked()
		cfgMu.Unlock()
		if err != nil {
			writeJSON(w, 500, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "message": "密钥已吊销"})
	default:
		writeJSON(w, 405, map[string]any{"ok": false, "error": "method"})
	}
}

// ---- 审计日志：最近 100 条，持久化到数据目录 audit.json，重启不丢 ----

type auditEntry struct {
	Time    string `json:"time"`
	Source  string `json:"source"` // mcp | rest
	Action  string `json:"action"`
	Target  string `json:"target,omitempty"`
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
}

var (
	auditMu      sync.Mutex
	auditEntries []auditEntry
)

func auditPath() string { return filepath.Join(dataDir, "audit.json") }

func loadAudit() {
	b, err := os.ReadFile(auditPath())
	if err != nil {
		return
	}
	var list []auditEntry
	if json.Unmarshal(b, &list) == nil {
		if len(list) > 100 {
			list = list[len(list)-100:]
		}
		auditEntries = list
	}
}

func appendAudit(e auditEntry) {
	auditMu.Lock()
	defer auditMu.Unlock()
	auditEntries = append(auditEntries, e)
	if len(auditEntries) > 100 {
		auditEntries = auditEntries[len(auditEntries)-100:]
	}
	if b, err := json.MarshalIndent(auditEntries, "", "  "); err == nil {
		tmp := auditPath() + ".tmp"
		if os.WriteFile(tmp, b, 0o600) == nil {
			_ = os.Rename(tmp, auditPath())
		}
	}
}

func auditList(limit int) []auditEntry {
	auditMu.Lock()
	defer auditMu.Unlock()
	if limit <= 0 || limit > len(auditEntries) {
		limit = len(auditEntries)
	}
	out := make([]auditEntry, 0, limit)
	// 最新在前
	for i := len(auditEntries) - 1; i >= len(auditEntries)-limit; i-- {
		out = append(out, auditEntries[i])
	}
	return out
}

// ---- 写操作冷却：同一目标同一动作 5 秒内只放行一次 ----

var (
	cooldownMu   sync.Mutex
	cooldownLast = map[string]time.Time{}
)

func checkCooldown(key string) error {
	cooldownMu.Lock()
	defer cooldownMu.Unlock()
	if last, ok := cooldownLast[key]; ok && time.Since(last) < 5*time.Second {
		return fmt.Errorf("操作太频繁：同一目标同一动作 5 秒内只放行一次")
	}
	cooldownLast[key] = time.Now()
	return nil
}

// ---- 核心操作（MCP 与 REST 共用） ----

type agentError struct {
	code int
	msg  string
}

func (e *agentError) Error() string { return e.msg }

func agentHealth() map[string]any {
	return map[string]any{"ok": true, "version": appVersion, "name": "openwake"}
}

// agentStatus 只给 id/名字/在线状态，不返回 IP/MAC/主机地址。
func agentStatus() map[string]any {
	statusMu.RLock()
	pcs := pcStatuses
	owOn := owOnline
	statusMu.RUnlock()
	out := make([]map[string]any, 0, len(pcs))
	for _, p := range pcs {
		out = append(out, map[string]any{"id": p.ID, "name": p.Name, "online": p.Online})
	}
	return map[string]any{
		"ok": true, "version": appVersion,
		"pcs": out, "openwrt": map[string]any{"online": owOn},
	}
}

func agentAudit(limit int) map[string]any {
	return map[string]any{"ok": true, "entries": auditList(limit)}
}

// agentWrite 执行写操作：冷却 -> 执行 -> 审计。source 为 mcp/rest。
func agentWrite(source, action, pcID string) (map[string]any, error) {
	target := pcID
	if action == "openwrt_poweroff" {
		target = "openwrt"
	} else if action == "ddns_refresh" {
		target = "ddns"
	}
	if err := checkCooldown(target + ":" + action); err != nil {
		return nil, &agentError{code: 429, msg: err.Error()}
	}
	var err error
	var msg string
	switch action {
	case "pc_wake", "pc_shutdown", "pc_restart":
		if pcID == "" {
			pcID = "pc1"
			target = pcID
		}
		pc := findPC(getConfig(), pcID)
		if pc == nil {
			err = &agentError{code: 404, msg: "找不到该 PC: " + pcID}
			break
		}
		switch action {
		case "pc_wake":
			err = sendWOL(*pc)
			msg = "魔术包已发送，等待 PC 启动（约 10-60 秒）"
		case "pc_shutdown":
			err = windowsShutdown(*pc)
			msg = "关机命令已发送"
		case "pc_restart":
			err = windowsRestart(*pc)
			msg = "重启命令已发送"
		}
	case "openwrt_poweroff":
		err = openWrtPoweroff(getConfig())
		msg = "OpenWrt 关机命令已发送"
	case "ddns_refresh":
		go runDDNSOnce()
		msg = "DDNS 刷新中，稍后查看结果"
	default:
		err = &agentError{code: 404, msg: "未知动作: " + action}
	}
	entry := auditEntry{
		Time:   time.Now().Format("2006-01-02 15:04:05"),
		Source: source, Action: action, Target: target, OK: err == nil,
	}
	if err != nil {
		entry.Message = err.Error()
		appendAudit(entry)
		if ae, ok := err.(*agentError); ok {
			return nil, ae
		}
		return nil, &agentError{code: 500, msg: err.Error()}
	}
	entry.Message = msg
	appendAudit(entry)
	go func() { time.Sleep(3 * time.Second); refreshStatuses() }()
	return map[string]any{"ok": true, "message": msg, "action": action, "target": target}, nil
}

// ---- REST：/api/v1/agent/* ----

func agentREST(w http.ResponseWriter, r *http.Request) {
	if !requireAgentAuth(w, r) {
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/agent/")
	respond := func(res map[string]any, err error) {
		if err != nil {
			code := 500
			if ae, ok := err.(*agentError); ok {
				code = ae.code
			}
			writeJSON(w, code, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, 200, res)
	}
	switch {
	case path == "health" && r.Method == "GET":
		respond(agentHealth(), nil)
	case path == "status" && r.Method == "GET":
		respond(agentStatus(), nil)
	case path == "audit" && r.Method == "GET":
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		respond(agentAudit(limit), nil)
	case path == "openwrt/poweroff" && r.Method == "POST":
		respond(agentWrite("rest", "openwrt_poweroff", ""))
	case path == "ddns/refresh" && r.Method == "POST":
		respond(agentWrite("rest", "ddns_refresh", ""))
	case strings.HasPrefix(path, "pc/") && r.Method == "POST":
		parts := strings.Split(strings.TrimPrefix(path, "pc/"), "/")
		if len(parts) != 2 {
			writeJSON(w, 404, map[string]any{"ok": false, "error": "not found"})
			return
		}
		action := map[string]string{"wake": "pc_wake", "shutdown": "pc_shutdown", "restart": "pc_restart"}[parts[1]]
		if action == "" {
			writeJSON(w, 404, map[string]any{"ok": false, "error": "未知动作"})
			return
		}
		respond(agentWrite("rest", action, parts[0]))
	default:
		writeJSON(w, 404, map[string]any{"ok": false, "error": "not found"})
	}
}

// ---- MCP：POST /mcp，Streamable HTTP 无状态模式 ----

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

func rpcResult(id json.RawMessage, result any) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "result": result}
}

func rpcError(id json.RawMessage, code int, msg string) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg}}
}

var mcpTools = []map[string]any{
	{
		"name":        "openwake_health",
		"description": "OpenWake 健康检查，返回版本号。",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
		"annotations": map[string]any{"readOnlyHint": true},
	},
	{
		"name":        "openwake_status",
		"description": "查询全部 PC 与 OpenWrt 的在线状态（只给 id/名字/在线状态，不返回 IP/MAC）。",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
		"annotations": map[string]any{"readOnlyHint": true},
	},
	{
		"name":        "openwake_audit",
		"description": "查询最近的写操作审计日志（最多 100 条，最新在前）。",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{
			"limit": map[string]any{"type": "integer", "description": "返回条数，默认全部（≤100）"},
		}, "additionalProperties": false},
		"annotations": map[string]any{"readOnlyHint": true},
	},
	{
		"name":        "openwake_pc_wake",
		"description": "发送 Wake-on-LAN 魔术包开机一台 PC（约 10-60 秒上线）。",
		"inputSchema": pcInputSchema(),
	},
	{
		"name":        "openwake_pc_shutdown",
		"description": "通过 SSH 关机一台 Windows PC。",
		"inputSchema": pcInputSchema(),
		"annotations": map[string]any{"destructiveHint": true},
	},
	{
		"name":        "openwake_pc_restart",
		"description": "通过 SSH 重启一台 Windows PC。",
		"inputSchema": pcInputSchema(),
		"annotations": map[string]any{"destructiveHint": true},
	},
	{
		"name":        "openwake_openwrt_poweroff",
		"description": "通过 SSH 关机 OpenWrt 宿主机。关机后 OpenWake 一起下线，只能手动按电源键恢复，慎用。",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
		"annotations": map[string]any{"destructiveHint": true},
	},
	{
		"name":        "openwake_ddns_refresh",
		"description": "立即刷新一次 DDNS（Cloudflare A/AAAA 记录）。",
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
	},
}

func pcInputSchema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{
		"pc_id": map[string]any{"type": "string", "description": "PC 的 id，默认 pc1"},
	}, "additionalProperties": false}
}

func mcpToolCall(params json.RawMessage) (any, *struct {
	code int
	msg  string
}) {
	var in struct {
		Name      string `json:"name"`
		Arguments struct {
			PCID  string `json:"pc_id"`
			Limit int    `json:"limit"`
		} `json:"arguments"`
	}
	if err := json.Unmarshal(params, &in); err != nil {
		return nil, &struct {
			code int
			msg  string
		}{-32602, "参数解析失败"}
	}
	var res map[string]any
	var err error
	switch in.Name {
	case "openwake_health":
		res = agentHealth()
	case "openwake_status":
		res = agentStatus()
	case "openwake_audit":
		res = agentAudit(in.Arguments.Limit)
	case "openwake_pc_wake":
		res, err = agentWrite("mcp", "pc_wake", in.Arguments.PCID)
	case "openwake_pc_shutdown":
		res, err = agentWrite("mcp", "pc_shutdown", in.Arguments.PCID)
	case "openwake_pc_restart":
		res, err = agentWrite("mcp", "pc_restart", in.Arguments.PCID)
	case "openwake_openwrt_poweroff":
		res, err = agentWrite("mcp", "openwrt_poweroff", "")
	case "openwake_ddns_refresh":
		res, err = agentWrite("mcp", "ddns_refresh", "")
	default:
		return nil, &struct {
			code int
			msg  string
		}{-32602, "未知工具: " + in.Name}
	}
	if err != nil {
		text, _ := json.Marshal(map[string]any{"ok": false, "error": err.Error()})
		return map[string]any{
			"content": []map[string]any{{"type": "text", "text": string(text)}},
			"isError": true,
		}, nil
	}
	text, _ := json.Marshal(res)
	return map[string]any{
		"content":           []map[string]any{{"type": "text", "text": string(text)}},
		"structuredContent": res,
		"isError":           false,
	}, nil
}

func mcpHandler(w http.ResponseWriter, r *http.Request) {
	if !requireAgentAuth(w, r) {
		return
	}
	if r.Method != "POST" {
		// 无状态模式不提供 GET SSE 长连接
		writeJSON(w, 405, rpcError(nil, -32000, "Method Not Allowed: 无状态模式只接受 POST"))
		return
	}
	var req rpcRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, 400, rpcError(nil, -32700, "Parse error"))
		return
	}
	// 通知（无 id）：接受并返回 202，无响应体
	if len(req.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	var resp map[string]any
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		ver := p.ProtocolVersion
		if ver == "" {
			ver = "2025-03-26"
		}
		resp = rpcResult(req.ID, map[string]any{
			"protocolVersion": ver,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "openwake", "version": appVersion},
			"instructions":    "OpenWake 局域网电源控制：查状态用 openwake_status，开机 openwake_pc_wake，关机 openwake_pc_shutdown，重启 openwake_pc_restart。写操作同目标同动作 5 秒冷却。",
		})
	case "ping":
		resp = rpcResult(req.ID, map[string]any{})
	case "tools/list":
		resp = rpcResult(req.ID, map[string]any{"tools": mcpTools})
	case "tools/call":
		result, rpcErr := mcpToolCall(req.Params)
		if rpcErr != nil {
			resp = rpcError(req.ID, rpcErr.code, rpcErr.msg)
		} else {
			resp = rpcResult(req.ID, result)
		}
	default:
		resp = rpcError(req.ID, -32601, "Method not found: "+req.Method)
	}
	// 客户端声明接受 SSE 时按 Streamable HTTP 用单条 SSE 事件返回，
	// 否则返回普通 JSON。两种都是规范允许的响应形态。
	if strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		b, _ := json.Marshal(resp)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(200)
		fmt.Fprintf(w, "event: message\ndata: %s\n\n", b)
		return
	}
	writeJSON(w, 200, resp)
}
