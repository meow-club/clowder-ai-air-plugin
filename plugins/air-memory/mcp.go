package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
)

const (
	mcpMaxMessage = 1 << 20
	mcpLatest     = "2025-06-18"
	mcpServerName = "air-memory"
	mcpServerVer  = "1.0.0"
)

var mcpVersions = []string{"2025-06-18", "2025-03-26", "2024-11-05", "2024-10-07"}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func mcpFail(id json.RawMessage, code int, message string) *rpcResponse {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return &rpcResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: message}}
}

func mcpOK(id json.RawMessage, result any) *rpcResponse {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	return &rpcResponse{JSONRPC: "2.0", ID: id, Result: result}
}

func mcpWrite(w io.Writer, resp *rpcResponse) error {
	b, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	for len(b) > 0 {
		n, err := w.Write(b)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		b = b[n:]
	}
	return nil
}

// mcpReadLine reads one NDJSON line and silently discards bytes past the limit.
func mcpReadLine(br *bufio.Reader) ([]byte, bool, error) {
	var buf []byte
	tooLarge := false
	const limit = mcpMaxMessage + 2 // allow CRLF; the payload itself is checked below
	for {
		frag, err := br.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			if !tooLarge {
				if len(buf)+len(frag) > limit {
					tooLarge, buf = true, nil
				} else {
					buf = append(buf, frag...)
				}
			}
			continue
		}
		if err != nil && err != io.EOF {
			return nil, false, err
		}
		if !tooLarge {
			if len(buf)+len(frag) > limit {
				tooLarge, buf = true, nil
			} else {
				buf = append(buf, frag...)
			}
		}
		if err == io.EOF {
			if tooLarge {
				return nil, true, nil
			}
			if len(buf) == 0 {
				return nil, false, io.EOF
			}
		}
		if !tooLarge && len(bytes.TrimRight(buf, "\r\n")) > mcpMaxMessage {
			tooLarge, buf = true, nil
		}
		return buf, tooLarge, nil
	}
}

func serveStdio(ctx context.Context, t Tools, a Actor, r io.Reader, w io.Writer) error {
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		line, tooLarge, err := mcpReadLine(br)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if tooLarge {
			if err := mcpWrite(w, mcpFail(nil, -32600, "request too large")); err != nil {
				return err
			}
			continue
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		resp, _ := mcpProcess(ctx, t, a, line)
		if resp == nil {
			continue
		}
		if err := mcpWrite(w, resp); err != nil {
			return err
		}
	}
}

func serveMCP(w http.ResponseWriter, r *http.Request, t Tools, a Actor) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, mcpMaxMessage+1))
	if err != nil {
		mcpHTTP(w, http.StatusBadRequest, mcpFail(nil, -32700, "parse error"))
		return
	}
	if len(body) > mcpMaxMessage {
		mcpHTTP(w, http.StatusRequestEntityTooLarge, mcpFail(nil, -32600, "request too large"))
		return
	}
	resp, parseErr := mcpProcess(r.Context(), t, a, body)
	if resp == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	status := http.StatusOK
	if parseErr {
		status = http.StatusBadRequest
	}
	mcpHTTP(w, status, resp)
}

func mcpHTTP(w http.ResponseWriter, status int, resp *rpcResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(resp)
}

// mcpProcess handles one JSON-RPC message. parseErr is true for malformed JSON.
func mcpProcess(ctx context.Context, t Tools, a Actor, data []byte) (*rpcResponse, bool) {
	data = bytes.TrimSpace(data)
	if !json.Valid(data) {
		return mcpFail(nil, -32700, "parse error"), true
	}
	var msg map[string]json.RawMessage
	if err := json.Unmarshal(data, &msg); err != nil || msg == nil {
		return mcpFail(nil, -32600, "invalid request"), false
	}
	id, hasID, idOK := mcpID(msg)
	if !idOK {
		return mcpFail(nil, -32600, "invalid request"), false
	}
	var ver string
	if raw, ok := msg["jsonrpc"]; !ok || json.Unmarshal(raw, &ver) != nil || ver != "2.0" {
		return mcpFail(id, -32600, "invalid request"), false
	}
	var method string
	if raw, ok := msg["method"]; !ok || json.Unmarshal(raw, &method) != nil || method == "" {
		return mcpFail(id, -32600, "invalid request"), false
	}
	if !hasID {
		return nil, false
	}
	params := msg["params"]
	if len(bytes.TrimSpace(params)) == 0 {
		params = json.RawMessage("{}")
	}
	return mcpDispatch(ctx, t, a, method, params, id), false
}

func mcpID(msg map[string]json.RawMessage) (json.RawMessage, bool, bool) {
	raw, ok := msg["id"]
	if !ok {
		return nil, false, true
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, false, false
	}
	if bytes.Equal(raw, []byte("null")) {
		return json.RawMessage("null"), true, true
	}
	switch raw[0] {
	case '"', '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		return raw, true, true
	}
	return nil, false, false
}

func mcpObject(raw json.RawMessage, allowNull bool) (map[string]json.RawMessage, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || (allowNull && bytes.Equal(raw, []byte("null"))) {
		return map[string]json.RawMessage{}, true
	}
	if raw[0] != '{' {
		return nil, false
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return nil, false
	}
	return m, true
}

func mcpAllowed(m map[string]json.RawMessage, keys ...string) bool {
	for k := range m {
		if !slices.Contains(keys, k) {
			return false
		}
	}
	return true
}

func mcpString(m map[string]json.RawMessage, key string) (string, bool, bool) {
	raw, ok := m[key]
	if !ok {
		return "", false, true
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '"' {
		return "", true, false
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return "", true, false
	}
	return s, true, true
}

func mcpInt(m map[string]json.RawMessage, key string) (int, bool, bool) {
	raw, ok := m[key]
	if !ok {
		return 0, false, true
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return 0, true, false
	}
	var n int
	if json.Unmarshal(raw, &n) != nil {
		return 0, true, false
	}
	return n, true, true
}

func mcpStrings(m map[string]json.RawMessage, key string) ([]string, bool, bool) {
	raw, ok := m[key]
	if !ok {
		return nil, false, true
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '[' {
		return nil, true, false
	}
	var v []string
	if json.Unmarshal(raw, &v) != nil {
		return nil, true, false
	}
	return v, true, true
}

func mcpDispatch(ctx context.Context, t Tools, a Actor, method string, params json.RawMessage, id json.RawMessage) *rpcResponse {
	switch method {
	case "initialize":
		p, ok := mcpObject(params, true)
		if !ok {
			return mcpFail(id, -32602, "invalid params")
		}
		ver, _, ok := mcpString(p, "protocolVersion")
		if !ok {
			return mcpFail(id, -32602, "invalid params")
		}
		if !slices.Contains(mcpVersions, ver) {
			ver = mcpLatest
		}
		return mcpOK(id, map[string]any{
			"protocolVersion": ver,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": mcpServerName, "version": mcpServerVer},
		})
	case "ping":
		return mcpOK(id, map[string]any{})
	case "notifications/initialized":
		return mcpOK(id, map[string]any{})
	case "tools/list":
		if _, ok := mcpObject(params, true); !ok {
			return mcpFail(id, -32602, "invalid params")
		}
		return mcpOK(id, map[string]any{"tools": mcpToolSchemas()})
	case "tools/call":
		return mcpToolsCall(ctx, t, a, params, id)
	default:
		return mcpFail(id, -32601, "method not found")
	}
}

func mcpToolSchemas() []map[string]any {
	obj := func(props map[string]any, required ...string) map[string]any {
		schema := map[string]any{
			"type":                 "object",
			"properties":           props,
			"additionalProperties": false,
		}
		if len(required) > 0 {
			schema["required"] = required
		}
		return schema
	}
	scopeAll := []string{"all", "project", "global", "agent"}
	scopeSave := []string{"project", "global", "agent"}
	return []map[string]any{
		{
			"name":        "memory_search",
			"description": "Search memories visible to the current agent and project.",
			"inputSchema": obj(map[string]any{
				"query":   map[string]any{"type": "string", "maxLength": 8192},
				"kind":    map[string]any{"type": "string", "enum": kinds},
				"scope":   map[string]any{"type": "string", "enum": scopeAll, "default": "all"},
				"project": map[string]any{"type": "string"},
				"tags":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": 16},
				"limit":   map[string]any{"type": "integer", "minimum": 1, "maximum": 50, "default": 10},
			}),
		},
		{
			"name":        "memory_save",
			"description": "Save a memory; pass id to update an existing memory.",
			"inputSchema": obj(map[string]any{
				"id":      map[string]any{"type": "string"},
				"text":    map[string]any{"type": "string", "minLength": 1, "maxLength": 4096},
				"kind":    map[string]any{"type": "string", "enum": kinds, "default": "fact"},
				"scope":   map[string]any{"type": "string", "enum": scopeSave, "description": "Defaults to global for profile, preference and rule; otherwise project."},
				"project": map[string]any{"type": "string"},
				"tags":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": 16},
				"why":     map[string]any{"type": "string", "maxLength": 1024},
			}, "text"),
		},
		{
			"name":        "memory_forget",
			"description": "Forget one visible memory by id.",
			"inputSchema": obj(map[string]any{
				"id": map[string]any{"type": "string", "minLength": 1},
			}, "id"),
		},
		{
			"name":        "memory_context",
			"description": "Return the bound identity and memory scope rules.",
			"inputSchema": obj(map[string]any{
				"project": map[string]any{"type": "string"},
			}),
		},
	}
}

type mcpContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type mcpToolResult struct {
	Content []mcpContent `json:"content"`
	IsError bool         `json:"isError,omitempty"`
}

func mcpText(v any, isError bool) *mcpToolResult {
	b, err := json.Marshal(v)
	if err != nil {
		b, isError = []byte(`{"error":"internal error"}`), true
	}
	return &mcpToolResult{Content: []mcpContent{{Type: "text", Text: string(b)}}, IsError: isError}
}

func mcpToolError(err error) *mcpToolResult {
	msg := "internal error"
	if errors.Is(err, errDenied) {
		msg = "access denied"
	} else if errors.Is(err, errInvalid) {
		msg = "invalid input"
	}
	return mcpText(map[string]string{"error": msg}, true)
}

func mcpToolsCall(ctx context.Context, t Tools, a Actor, params json.RawMessage, id json.RawMessage) *rpcResponse {
	p, ok := mcpObject(params, false)
	if !ok || !mcpAllowed(p, "name", "arguments", "_meta") {
		return mcpFail(id, -32602, "invalid params")
	}
	name, present, ok := mcpString(p, "name")
	if !ok || !present || name == "" {
		return mcpFail(id, -32602, "invalid params")
	}
	raw, hasArgs := p["arguments"]
	if !hasArgs {
		raw = json.RawMessage("{}")
	}
	args, ok := mcpObject(raw, true)
	if !ok {
		return mcpFail(id, -32602, "invalid params")
	}
	switch name {
	case "memory_search":
		return mcpSearch(ctx, t, a, args, id)
	case "memory_save":
		return mcpSave(ctx, t, a, args, id)
	case "memory_forget":
		return mcpForget(ctx, t, a, args, id)
	case "memory_context":
		return mcpContext(ctx, t, a, args, id)
	default:
		return mcpFail(id, -32602, "unknown tool")
	}
}

func mcpSearch(ctx context.Context, t Tools, a Actor, args map[string]json.RawMessage, id json.RawMessage) *rpcResponse {
	if !mcpAllowed(args, "query", "kind", "scope", "project", "tags", "limit") {
		return mcpFail(id, -32602, "invalid params")
	}
	var q Query
	var present, ok bool
	if q.Query, _, ok = mcpString(args, "query"); !ok || len(q.Query) > 8192 {
		return mcpFail(id, -32602, "invalid params")
	}
	if q.Kind, present, ok = mcpString(args, "kind"); !ok || (present && !slices.Contains(kinds, q.Kind)) {
		return mcpFail(id, -32602, "invalid params")
	}
	if q.Scope, present, ok = mcpString(args, "scope"); !ok {
		return mcpFail(id, -32602, "invalid params")
	}
	if !present {
		q.Scope = "all"
	} else if !slices.Contains([]string{"all", "project", "global", "agent"}, q.Scope) {
		return mcpFail(id, -32602, "invalid params")
	}
	if q.Project, _, ok = mcpString(args, "project"); !ok {
		return mcpFail(id, -32602, "invalid params")
	}
	if q.Tags, present, ok = mcpStrings(args, "tags"); !ok || (present && len(q.Tags) > 16) {
		return mcpFail(id, -32602, "invalid params")
	}
	if q.Limit, present, ok = mcpInt(args, "limit"); !ok {
		return mcpFail(id, -32602, "invalid params")
	}
	if !present {
		q.Limit = 10
	} else if q.Limit < 1 || q.Limit > 50 {
		return mcpFail(id, -32602, "invalid params")
	}
	actor, err := t.Identity(ctx, a, q.Project)
	if err != nil {
		return mcpOK(id, mcpToolError(err))
	}
	memories, err := t.Search(ctx, actor, q)
	if err != nil {
		return mcpOK(id, mcpToolError(err))
	}
	if memories == nil {
		memories = []Memory{}
	}
	return mcpOK(id, mcpText(memories, false))
}

func mcpSave(ctx context.Context, t Tools, a Actor, args map[string]json.RawMessage, id json.RawMessage) *rpcResponse {
	if !mcpAllowed(args, "id", "text", "kind", "scope", "project", "tags", "why") {
		return mcpFail(id, -32602, "invalid params")
	}
	var in Input
	var present, ok bool
	var text string
	if text, present, ok = mcpString(args, "text"); !ok || !present || strings.TrimSpace(text) == "" || len(text) > 4096 {
		return mcpFail(id, -32602, "invalid params")
	}
	in.Text = text
	if in.ID, _, ok = mcpString(args, "id"); !ok {
		return mcpFail(id, -32602, "invalid params")
	}
	if in.Kind, present, ok = mcpString(args, "kind"); !ok {
		return mcpFail(id, -32602, "invalid params")
	}
	if !present && in.ID == "" {
		in.Kind = "fact"
	} else if present && !slices.Contains(kinds, in.Kind) {
		return mcpFail(id, -32602, "invalid params")
	}
	if in.Scope, present, ok = mcpString(args, "scope"); !ok {
		return mcpFail(id, -32602, "invalid params")
	}
	if present {
		if !slices.Contains([]string{"project", "global", "agent"}, in.Scope) {
			return mcpFail(id, -32602, "invalid params")
		}
	} else if in.ID != "" {
		in.Scope = ""
	} else if slices.Contains(kinds[:3], in.Kind) {
		in.Scope = "global"
	} else {
		in.Scope = "project"
	}
	if in.Project, _, ok = mcpString(args, "project"); !ok {
		return mcpFail(id, -32602, "invalid params")
	}
	if in.Tags, present, ok = mcpStrings(args, "tags"); !ok || (present && len(in.Tags) > 16) {
		return mcpFail(id, -32602, "invalid params")
	}
	if in.Why, _, ok = mcpString(args, "why"); !ok || len(in.Why) > 1024 {
		return mcpFail(id, -32602, "invalid params")
	}
	actor, err := t.Identity(ctx, a, in.Project)
	if err != nil {
		return mcpOK(id, mcpToolError(err))
	}
	m, err := t.Save(ctx, actor, in)
	if err != nil {
		return mcpOK(id, mcpToolError(err))
	}
	return mcpOK(id, mcpText(m, false))
}

func mcpForget(ctx context.Context, t Tools, a Actor, args map[string]json.RawMessage, id json.RawMessage) *rpcResponse {
	if !mcpAllowed(args, "id") {
		return mcpFail(id, -32602, "invalid params")
	}
	target, present, ok := mcpString(args, "id")
	if !ok || !present || strings.TrimSpace(target) == "" {
		return mcpFail(id, -32602, "invalid params")
	}
	if err := t.Forget(ctx, a, target); err != nil {
		return mcpOK(id, mcpToolError(err))
	}
	return mcpOK(id, mcpText(map[string]any{"id": target, "forgotten": true}, false))
}

func mcpContext(ctx context.Context, t Tools, a Actor, args map[string]json.RawMessage, id json.RawMessage) *rpcResponse {
	if !mcpAllowed(args, "project") {
		return mcpFail(id, -32602, "invalid params")
	}
	project, _, ok := mcpString(args, "project")
	if !ok {
		return mcpFail(id, -32602, "invalid params")
	}
	actor, err := t.Identity(ctx, a, project)
	if err != nil {
		return mcpOK(id, mcpToolError(err))
	}
	defaults := map[string]string{}
	for _, kind := range kinds {
		if slices.Contains(kinds[:3], kind) {
			defaults[kind] = "global"
		} else {
			defaults[kind] = "project"
		}
	}
	return mcpOK(id, mcpText(map[string]any{
		"identity": actor,
		"scopes": map[string]string{
			"global":  "Visible to every actor.",
			"project": "Visible to actors bound to the same project.",
			"agent":   "Visible only to the same agent.",
		},
		"defaultScopeByKind": defaults,
		"defaultSearchScope": "all",
	}, false))
}
