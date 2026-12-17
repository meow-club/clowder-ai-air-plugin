package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type fakeTools struct {
	mu            sync.Mutex
	identityCalls []string
	searchActor   []Actor
	searchCalls   []Query
	saveActor     []Actor
	saveCalls     []Input
	forgetActor   []Actor
	forgetCalls   []string
	searchResult  []Memory
	searchErr     error
	saveResult    Memory
	saveErr       error
	forgetErr     error
	identityErr   error
}

func (f *fakeTools) Identity(_ context.Context, a Actor, requested string) (Actor, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.identityCalls = append(f.identityCalls, requested)
	if f.identityErr != nil {
		return Actor{}, f.identityErr
	}
	if requested != "" && requested != a.Project {
		return Actor{}, errDenied
	}
	return a, nil
}

func (f *fakeTools) Search(_ context.Context, a Actor, q Query) ([]Memory, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.searchActor = append(f.searchActor, a)
	f.searchCalls = append(f.searchCalls, q)
	if f.searchErr != nil {
		return nil, f.searchErr
	}
	if f.searchResult == nil {
		return []Memory{}, nil
	}
	return f.searchResult, nil
}

func (f *fakeTools) Save(_ context.Context, a Actor, in Input) (Memory, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saveActor = append(f.saveActor, a)
	f.saveCalls = append(f.saveCalls, in)
	if f.saveErr != nil {
		return Memory{}, f.saveErr
	}
	if f.saveResult.ID != "" {
		return f.saveResult, nil
	}
	return Memory{Input: in, Owner: a.Project, Version: 1, Strength: 1, Source: "manual"}, nil
}

func (f *fakeTools) Forget(_ context.Context, a Actor, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forgetActor = append(f.forgetActor, a)
	f.forgetCalls = append(f.forgetCalls, id)
	return f.forgetErr
}

func mcpTestCall(t *testing.T, f *fakeTools, a Actor, method string, params any, id any) (int, map[string]any) {
	t.Helper()
	req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	serveMCP(w, r, f, a)
	var resp map[string]any
	if w.Body.Len() > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response %q: %v", w.Body.String(), err)
		}
	}
	return w.Code, resp
}

func mcpTestToolCall(t *testing.T, f *fakeTools, a Actor, name string, args any) map[string]any {
	t.Helper()
	status, resp := mcpTestCall(t, f, a, "tools/call", map[string]any{"name": name, "arguments": args}, 1)
	if status != http.StatusOK {
		t.Fatalf("status = %d, body = %v", status, resp)
	}
	return resp
}

func mcpTestText(t *testing.T, resp map[string]any) (string, bool) {
	t.Helper()
	if rpcErr, ok := resp["error"]; ok {
		t.Fatalf("unexpected rpc error: %v", rpcErr)
	}
	res, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("missing result: %v", resp)
	}
	content, ok := res["content"].([]any)
	if !ok || len(content) != 1 {
		t.Fatalf("content = %v", res["content"])
	}
	item, ok := content[0].(map[string]any)
	if !ok || item["type"] != "text" {
		t.Fatalf("content item = %v", content[0])
	}
	text, ok := item["text"].(string)
	if !ok {
		t.Fatalf("text = %v", item["text"])
	}
	isError, _ := res["isError"].(bool)
	return text, isError
}

func mcpTestRPCError(t *testing.T, resp map[string]any, code int) {
	t.Helper()
	e, ok := resp["error"].(map[string]any)
	if !ok {
		t.Fatalf("expected rpc error %d, got %v", code, resp)
	}
	if int(e["code"].(float64)) != code {
		t.Fatalf("error code = %v, want %d", e["code"], code)
	}
}

func mcpTestLines(t *testing.T, out []byte) []map[string]any {
	t.Helper()
	var lines []map[string]any
	for _, raw := range bytes.Split(out, []byte("\n")) {
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("decode line %q: %v", raw, err)
		}
		lines = append(lines, m)
	}
	return lines
}

func mcpTestResult(t *testing.T, resp map[string]any) map[string]any {
	t.Helper()
	if rpcErr, ok := resp["error"]; ok {
		t.Fatalf("unexpected rpc error: %v", rpcErr)
	}
	res, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("missing result: %v", resp)
	}
	return res
}

func TestMCPInitializeAndListStdio(t *testing.T) {
	f := &fakeTools{}
	a := Actor{Agent: "agent-1", Project: "/proj"}
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":"v","method":"initialize","params":{"protocolVersion":"1999-01-01"}}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := serveStdio(context.Background(), f, a, strings.NewReader(input), &out); err != nil {
		t.Fatalf("serveStdio: %v", err)
	}
	lines := mcpTestLines(t, out.Bytes())
	if len(lines) != 4 {
		t.Fatalf("got %d responses, want 4: %v", len(lines), lines)
	}
	init := mcpTestResult(t, lines[0])
	if lines[0]["jsonrpc"] != "2.0" || lines[0]["id"].(float64) != 1 {
		t.Fatalf("bad initialize envelope: %v", lines[0])
	}
	if init["protocolVersion"] != "2025-03-26" {
		t.Fatalf("negotiated version = %v", init["protocolVersion"])
	}
	if _, ok := init["capabilities"].(map[string]any)["tools"]; !ok {
		t.Fatalf("missing tools capability: %v", init)
	}
	if ping := mcpTestResult(t, lines[1]); len(ping) != 0 {
		t.Fatalf("ping result = %v, want empty object", ping)
	}
	list := mcpTestResult(t, lines[2])
	tools, ok := list["tools"].([]any)
	if !ok || len(tools) != 4 {
		t.Fatalf("tools = %v", list["tools"])
	}
	wantNames := []string{"memory_search", "memory_save", "memory_forget", "memory_context"}
	schemas := make([]map[string]any, 4)
	for i, raw := range tools {
		tool := raw.(map[string]any)
		if tool["name"] != wantNames[i] {
			t.Fatalf("tool[%d].name = %v, want %s", i, tool["name"], wantNames[i])
		}
		schemas[i] = tool["inputSchema"].(map[string]any)
		if schemas[i]["additionalProperties"] != false {
			t.Fatalf("%s must reject additional properties", wantNames[i])
		}
	}
	searchProps := schemas[0]["properties"].(map[string]any)
	if searchProps["scope"].(map[string]any)["default"] != "all" ||
		!mcpTestHas(searchProps["scope"].(map[string]any)["enum"], "all") {
		t.Fatalf("bad search scope schema: %v", searchProps["scope"])
	}
	limit := searchProps["limit"].(map[string]any)
	if limit["default"].(float64) != 10 || limit["minimum"].(float64) != 1 || limit["maximum"].(float64) != 50 {
		t.Fatalf("bad search limit schema: %v", limit)
	}
	if len(searchProps["kind"].(map[string]any)["enum"].([]any)) != len(kinds) {
		t.Fatalf("bad kind enum: %v", searchProps["kind"])
	}
	saveProps := schemas[1]["properties"].(map[string]any)
	req := schemas[1]["required"].([]any)
	if len(req) != 1 || req[0] != "text" || saveProps["kind"].(map[string]any)["default"] != "fact" {
		t.Fatalf("bad save schema: %v", schemas[1])
	}
	if saveProps["scope"].(map[string]any)["enum"].([]any)[0] == "all" ||
		len(saveProps["scope"].(map[string]any)["enum"].([]any)) != 3 {
		t.Fatalf("bad save scope enum: %v", saveProps["scope"])
	}
	if req := schemas[2]["required"].([]any); len(req) != 1 || req[0] != "id" {
		t.Fatalf("bad forget schema: %v", schemas[2])
	}
	if _, ok := schemas[3]["properties"].(map[string]any)["project"]; !ok {
		t.Fatalf("context schema missing project: %v", schemas[3])
	}
	fallback := mcpTestResult(t, lines[3])
	if fallback["protocolVersion"] != mcpLatest {
		t.Fatalf("unsupported version fell back to %v, want %s", fallback["protocolVersion"], mcpLatest)
	}
	if len(f.searchCalls)+len(f.saveCalls)+len(f.forgetCalls) != 0 {
		t.Fatal("protocol-only exchange invoked tools")
	}
}

func mcpTestHas(v any, want string) bool {
	for _, item := range v.([]any) {
		if item == want {
			return true
		}
	}
	return false
}

func TestMCPStdioFourTools(t *testing.T) {
	f := &fakeTools{searchResult: []Memory{{
		Input: Input{ID: "m1", Text: "remember this", Kind: "fact", Scope: "project"},
		Owner: "/proj", Version: 2, Strength: 1, Source: "manual",
	}}}
	a := Actor{Agent: "agent-1", Project: "/proj"}
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":"s","method":"tools/call","params":{"name":"memory_save","arguments":{"text":"  remember this ","kind":"preference","project":"/proj","tags":["x"],"why":"because"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"memory_search","arguments":{"query":"remember","project":"/proj"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"memory_context","arguments":{"project":"/proj"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"memory_forget","arguments":{"id":"m1"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"ping"}`,
	}, "\n") + "\n"
	var out bytes.Buffer
	if err := serveStdio(context.Background(), f, a, strings.NewReader(input), &out); err != nil {
		t.Fatalf("serveStdio: %v", err)
	}
	lines := mcpTestLines(t, out.Bytes())
	if len(lines) != 5 {
		t.Fatalf("got %d responses, want 5: %v", len(lines), lines)
	}
	if len(f.saveCalls) != 1 || len(f.saveActor) != 1 || f.saveActor[0] != a {
		t.Fatalf("save calls = %v, actors = %v", f.saveCalls, f.saveActor)
	}
	savedInput := f.saveCalls[0]
	if savedInput.Text != "  remember this " || savedInput.Kind != "preference" ||
		savedInput.Scope != "global" || savedInput.Project != "/proj" ||
		savedInput.Why != "because" || len(savedInput.Tags) != 1 || savedInput.Tags[0] != "x" || savedInput.ID != "" {
		t.Fatalf("saved input = %+v", savedInput)
	}
	text, isErr := mcpTestText(t, lines[0])
	if isErr {
		t.Fatalf("save returned tool error: %s", text)
	}
	var saved Memory
	if err := json.Unmarshal([]byte(text), &saved); err != nil {
		t.Fatalf("save text is not Memory JSON: %q", text)
	}
	if saved.Text != "  remember this " || saved.Scope != "global" || saved.Kind != "preference" {
		t.Fatalf("saved memory = %+v", saved)
	}
	if len(f.searchCalls) != 1 || f.searchActor[0] != a {
		t.Fatalf("search calls = %v", f.searchCalls)
	}
	q := f.searchCalls[0]
	if q.Query != "remember" || q.Scope != "all" || q.Limit != 10 || q.Project != "/proj" || q.Kind != "" || len(q.Tags) != 0 {
		t.Fatalf("search query = %+v", q)
	}
	text, isErr = mcpTestText(t, lines[1])
	if isErr {
		t.Fatalf("search returned tool error: %s", text)
	}
	var memories []Memory
	if err := json.Unmarshal([]byte(text), &memories); err != nil {
		t.Fatalf("search text is not []Memory JSON: %q", text)
	}
	if len(memories) != 1 || memories[0].ID != "m1" || memories[0].Owner != "/proj" {
		t.Fatalf("memories = %+v", memories)
	}
	text, isErr = mcpTestText(t, lines[2])
	if isErr {
		t.Fatalf("context returned tool error: %s", text)
	}
	var ctxInfo struct {
		Identity      Actor             `json:"identity"`
		Scopes        map[string]string `json:"scopes"`
		DefaultByKind map[string]string `json:"defaultScopeByKind"`
		DefaultSearch string            `json:"defaultSearchScope"`
	}
	if err := json.Unmarshal([]byte(text), &ctxInfo); err != nil {
		t.Fatalf("context text is not JSON: %q", text)
	}
	if ctxInfo.Identity != a || ctxInfo.DefaultSearch != "all" ||
		ctxInfo.Scopes["global"] == "" || ctxInfo.Scopes["project"] == "" || ctxInfo.Scopes["agent"] == "" ||
		ctxInfo.DefaultByKind["fact"] != "project" || ctxInfo.DefaultByKind["preference"] != "global" {
		t.Fatalf("context info = %+v", ctxInfo)
	}
	if len(f.forgetCalls) != 1 || f.forgetCalls[0] != "m1" || f.forgetActor[0] != a {
		t.Fatalf("forget calls = %v", f.forgetCalls)
	}
	text, isErr = mcpTestText(t, lines[3])
	if isErr {
		t.Fatalf("forget returned tool error: %s", text)
	}
	var forgot map[string]any
	if err := json.Unmarshal([]byte(text), &forgot); err != nil {
		t.Fatalf("forget text is not JSON: %q", text)
	}
	if forgot["id"] != "m1" || forgot["forgotten"] != true {
		t.Fatalf("forget result = %v", forgot)
	}
	if ping := mcpTestResult(t, lines[4]); len(ping) != 0 {
		t.Fatalf("ping result = %v", ping)
	}
	if len(f.identityCalls) != 3 || f.identityCalls[0] != "/proj" ||
		f.identityCalls[1] != "/proj" || f.identityCalls[2] != "/proj" {
		t.Fatalf("identity calls = %v", f.identityCalls)
	}
}

func mcpTestRaw(t *testing.T, f *fakeTools, a Actor, body string) (int, []byte) {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	serveMCP(w, r, f, a)
	return w.Code, w.Body.Bytes()
}

func mcpTestDecode(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var resp map[string]any
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("decode response %q: %v", raw, err)
	}
	return resp
}

func TestMCPHTTPFourTools(t *testing.T) {
	f := &fakeTools{searchResult: []Memory{{
		Input: Input{ID: "m2", Text: "found", Kind: "fact", Scope: "agent"},
		Owner: "agent-1", Version: 1, Strength: 1, Source: "manual",
	}}}
	a := Actor{Agent: "agent-1", Project: "/proj"}
	w := httptest.NewRecorder()
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"memory_save","arguments":{"id":"old","text":"x","kind":"rule","scope":"agent","tags":["a","b"],"why":"w"}}}`
	r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	serveMCP(w, r, f, a)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("save response: code=%d type=%q body=%s", w.Code, w.Header().Get("Content-Type"), w.Body.String())
	}
	text, isErr := mcpTestText(t, mcpTestDecode(t, w.Body.Bytes()))
	if isErr {
		t.Fatalf("save tool error: %s", text)
	}
	if len(f.saveCalls) != 1 {
		t.Fatalf("save calls = %v", f.saveCalls)
	}
	in := f.saveCalls[0]
	if in.ID != "old" || in.Text != "x" || in.Kind != "rule" || in.Scope != "agent" ||
		in.Why != "w" || len(in.Tags) != 2 || in.Tags[0] != "a" || in.Tags[1] != "b" {
		t.Fatalf("save input = %+v", in)
	}
	_, resp := mcpTestCall(t, f, a, "tools/call", map[string]any{
		"name": "memory_search",
		"arguments": map[string]any{
			"query": "q", "kind": "fact", "scope": "agent", "limit": 5,
			"tags": []string{"a"}, "project": "/proj",
		},
	}, 2)
	text, isErr = mcpTestText(t, resp)
	if isErr {
		t.Fatalf("search tool error: %s", text)
	}
	var found []Memory
	if err := json.Unmarshal([]byte(text), &found); err != nil || len(found) != 1 || found[0].ID != "m2" {
		t.Fatalf("search text = %q, memories = %+v, err = %v", text, found, err)
	}
	if len(f.searchCalls) != 1 {
		t.Fatalf("search calls = %v", f.searchCalls)
	}
	q := f.searchCalls[0]
	if q.Query != "q" || q.Kind != "fact" || q.Scope != "agent" || q.Limit != 5 ||
		q.Project != "/proj" || len(q.Tags) != 1 || q.Tags[0] != "a" {
		t.Fatalf("search query = %+v", q)
	}
	resp = mcpTestToolCall(t, f, a, "memory_forget", map[string]any{"id": "m2"})
	text, isErr = mcpTestText(t, resp)
	if isErr {
		t.Fatalf("forget tool error: %s", text)
	}
	if len(f.forgetCalls) != 1 || f.forgetCalls[0] != "m2" {
		t.Fatalf("forget calls = %v", f.forgetCalls)
	}
	resp = mcpTestToolCall(t, f, a, "memory_context", map[string]any{"project": "/proj"})
	text, isErr = mcpTestText(t, resp)
	if isErr {
		t.Fatalf("context tool error: %s", text)
	}
	var info struct {
		Identity Actor `json:"identity"`
	}
	if err := json.Unmarshal([]byte(text), &info); err != nil || info.Identity != a {
		t.Fatalf("context text = %q, identity = %+v, err = %v", text, info.Identity, err)
	}
}

func TestMCPProtocolErrorsHTTP(t *testing.T) {
	f := &fakeTools{}
	a := Actor{Agent: "agent-1", Project: "/proj"}

	status, raw := mcpTestRaw(t, f, a, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if status != http.StatusAccepted || len(raw) != 0 {
		t.Fatalf("notification response: status=%d body=%q", status, raw)
	}

	status, raw = mcpTestRaw(t, f, a, `{"jsonrpc":`)
	if status != http.StatusBadRequest {
		t.Fatalf("malformed status = %d", status)
	}
	resp := mcpTestDecode(t, raw)
	mcpTestRPCError(t, resp, -32700)
	if resp["id"] != nil {
		t.Fatalf("parse error id = %v, want null", resp["id"])
	}

	cases := []struct {
		name string
		body string
		code int
	}{
		{"non-object", `[]`, -32600},
		{"bad-version", `{"jsonrpc":"1.0","id":7,"method":"ping"}`, -32600},
		{"missing-method", `{"jsonrpc":"2.0","id":7}`, -32600},
		{"bad-id", `{"jsonrpc":"2.0","id":true,"method":"ping"}`, -32600},
		{"null", `null`, -32600},
		{"empty-body", ``, -32700},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, raw := mcpTestRaw(t, f, a, tc.body)
			if tc.code == -32700 && status != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", status)
			}
			if tc.code != -32700 && status != http.StatusOK {
				t.Fatalf("status = %d, want 200", status)
			}
			mcpTestRPCError(t, mcpTestDecode(t, raw), tc.code)
		})
	}

	status, resp = mcpTestCall(t, f, a, "no/such/method", nil, 9)
	if status != http.StatusOK {
		t.Fatalf("unknown method status = %d", status)
	}
	mcpTestRPCError(t, resp, -32601)
	if resp["id"].(float64) != 9 {
		t.Fatalf("error id = %v, want 9", resp["id"])
	}

	resp = mcpTestToolCall(t, f, a, "memory_unknown", map[string]any{})
	mcpTestRPCError(t, resp, -32602)

	_, resp = mcpTestCall(t, f, a, "tools/call", map[string]any{"arguments": map[string]any{}}, 1)
	mcpTestRPCError(t, resp, -32602)
	_, resp = mcpTestCall(t, f, a, "tools/call", map[string]any{
		"name": "memory_search", "arguments": []int{1},
	}, 1)
	mcpTestRPCError(t, resp, -32602)
	_, resp = mcpTestCall(t, f, a, "tools/call", map[string]any{
		"name": "memory_search", "arguments": map[string]any{}, "extra": true,
	}, 1)
	mcpTestRPCError(t, resp, -32602)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	serveMCP(w, r, f, a)
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != http.MethodPost {
		t.Fatalf("GET response: code=%d allow=%q", w.Code, w.Header().Get("Allow"))
	}

	status, raw = mcpTestRaw(t, f, a, strings.Repeat(" ", mcpMaxMessage+1))
	if status != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized status = %d, want 413", status)
	}
	resp = mcpTestDecode(t, raw)
	mcpTestRPCError(t, resp, -32600)
	if msg, _ := resp["error"].(map[string]any)["message"].(string); msg != "request too large" {
		t.Fatalf("oversized error message = %q", msg)
	}

	if len(f.identityCalls)+len(f.searchCalls)+len(f.saveCalls)+len(f.forgetCalls) != 0 {
		t.Fatal("protocol errors must not invoke Tools")
	}
}

func TestMCPToolValidationAndDefaults(t *testing.T) {
	f := &fakeTools{}
	a := Actor{Agent: "agent-1", Project: "/proj"}
	manyTags := make([]string, 17)
	for i := range manyTags {
		manyTags[i] = "tag"
	}
	invalid := []struct {
		name string
		tool string
		args any
	}{
		{"search-extra", "memory_search", map[string]any{"query": "x", "extra": 1}},
		{"search-scope", "memory_search", map[string]any{"scope": "everything"}},
		{"search-scope-empty", "memory_search", map[string]any{"scope": ""}},
		{"search-limit-zero", "memory_search", map[string]any{"limit": 0}},
		{"search-limit-high", "memory_search", map[string]any{"limit": 51}},
		{"search-limit-string", "memory_search", map[string]any{"limit": "10"}},
		{"search-limit-fraction", "memory_search", map[string]any{"limit": 1.5}},
		{"search-limit-null", "memory_search", map[string]any{"limit": nil}},
		{"search-kind", "memory_search", map[string]any{"kind": "bogus"}},
		{"search-kind-empty", "memory_search", map[string]any{"kind": ""}},
		{"search-tags-type", "memory_search", map[string]any{"tags": "x"}},
		{"search-tags-item", "memory_search", map[string]any{"tags": []any{1}}},
		{"search-tags-many", "memory_search", map[string]any{"tags": manyTags}},
		{"search-query-long", "memory_search", map[string]any{"query": strings.Repeat("a", 8193)}},
		{"search-query-num", "memory_search", map[string]any{"query": 5}},
		{"search-project-num", "memory_search", map[string]any{"project": 1}},
		{"save-extra", "memory_save", map[string]any{"text": "x", "owner": "me"}},
		{"save-missing-text", "memory_save", map[string]any{}},
		{"save-empty-text", "memory_save", map[string]any{"text": "   "}},
		{"save-text-num", "memory_save", map[string]any{"text": 5}},
		{"save-text-long", "memory_save", map[string]any{"text": strings.Repeat("a", 4097)}},
		{"save-kind", "memory_save", map[string]any{"text": "x", "kind": "bogus"}},
		{"save-scope-all", "memory_save", map[string]any{"text": "x", "scope": "all"}},
		{"save-scope-empty", "memory_save", map[string]any{"text": "x", "scope": ""}},
		{"save-tags-many", "memory_save", map[string]any{"text": "x", "tags": manyTags}},
		{"save-tags-type", "memory_save", map[string]any{"text": "x", "tags": []any{1}}},
		{"save-why-long", "memory_save", map[string]any{"text": "x", "why": strings.Repeat("w", 1025)}},
		{"save-id-num", "memory_save", map[string]any{"text": "x", "id": 1}},
		{"forget-extra", "memory_forget", map[string]any{"id": "m1", "project": "/proj"}},
		{"forget-missing", "memory_forget", map[string]any{}},
		{"forget-empty", "memory_forget", map[string]any{"id": "  "}},
		{"forget-id-num", "memory_forget", map[string]any{"id": 1}},
		{"context-extra", "memory_context", map[string]any{"scope": "all"}},
		{"context-project-num", "memory_context", map[string]any{"project": 1}},
		{"context-project-null", "memory_context", map[string]any{"project": nil}},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			resp := mcpTestToolCall(t, f, a, tc.tool, tc.args)
			mcpTestRPCError(t, resp, -32602)
		})
	}
	if len(f.identityCalls)+len(f.searchCalls)+len(f.saveCalls)+len(f.forgetCalls) != 0 {
		t.Fatal("invalid params must not invoke Tools")
	}

	if _, isErr := mcpTestText(t, mcpTestToolCall(t, f, a, "memory_search", map[string]any{})); isErr {
		t.Fatal("empty search arguments should be accepted")
	}
	q := f.searchCalls[0]
	if q.Scope != "all" || q.Limit != 10 || q.Query != "" || q.Kind != "" || len(q.Tags) != 0 {
		t.Fatalf("search defaults = %+v", q)
	}
	saves := []struct {
		args  any
		kind  string
		scope string
		id    string
	}{
		{map[string]any{"text": "hello"}, "fact", "project", ""},
		{map[string]any{"text": "hello", "kind": "profile"}, "profile", "global", ""},
		{map[string]any{"text": "hello", "kind": "episode"}, "episode", "project", ""},
		{map[string]any{"text": "hello", "kind": "preference", "scope": "agent"}, "preference", "agent", ""},
		{map[string]any{"text": "hello", "id": "m9"}, "", "", "m9"},
	}
	for _, tc := range saves {
		if _, isErr := mcpTestText(t, mcpTestToolCall(t, f, a, "memory_save", tc.args)); isErr {
			t.Fatalf("save %v returned tool error", tc.args)
		}
	}
	if len(f.saveCalls) != len(saves) {
		t.Fatalf("save calls = %d, want %d", len(f.saveCalls), len(saves))
	}
	for i, tc := range saves {
		in := f.saveCalls[i]
		if in.Kind != tc.kind || in.Scope != tc.scope || in.ID != tc.id || in.Text != "hello" {
			t.Fatalf("save[%d] = %+v, kind=%s scope=%s id=%s", i, in, tc.kind, tc.scope, tc.id)
		}
	}
}

func TestMCPForgedProjectDenied(t *testing.T) {
	f := &fakeTools{}
	a := Actor{Agent: "agent-1", Project: "/proj"}
	cases := []struct {
		name string
		tool string
		args map[string]any
	}{
		{"search", "memory_search", map[string]any{"query": "x", "project": "/other"}},
		{"save", "memory_save", map[string]any{"text": "x", "project": "/other"}},
		{"context", "memory_context", map[string]any{"project": "/other"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := mcpTestToolCall(t, f, a, tc.tool, tc.args)
			text, isErr := mcpTestText(t, resp)
			if !isErr || text != `{"error":"access denied"}` {
				t.Fatalf("result text=%q isError=%v", text, isErr)
			}
		})
	}
	if len(f.searchCalls) != 0 || len(f.saveCalls) != 0 || len(f.forgetCalls) != 0 {
		t.Fatalf("denied project invoked tools: search=%v save=%v forget=%v", f.searchCalls, f.saveCalls, f.forgetCalls)
	}
	if len(f.identityCalls) != 3 {
		t.Fatalf("identity calls = %v, want 3", f.identityCalls)
	}
	for _, p := range f.identityCalls {
		if p != "/other" {
			t.Fatalf("identity request = %q, want /other", p)
		}
	}
}

func TestMCPToolErrorsDoNotLeak(t *testing.T) {
	a := Actor{Agent: "agent-1", Project: "/proj"}
	cases := []struct {
		name string
		fake *fakeTools
		tool string
		args map[string]any
		want string
	}{
		{"denied", &fakeTools{searchErr: errDenied}, "memory_search", map[string]any{}, `{"error":"access denied"}`},
		{"wrapped-denied", &fakeTools{saveErr: errors.Join(errDenied, errors.New("hidden"))}, "memory_save", map[string]any{"text": "x"}, `{"error":"access denied"}`},
		{"invalid", &fakeTools{forgetErr: errInvalid}, "memory_forget", map[string]any{"id": "m1"}, `{"error":"invalid input"}`},
		{"unknown", &fakeTools{saveErr: errors.New("secret /var/db password token")}, "memory_save", map[string]any{"text": "x"}, `{"error":"internal error"}`},
		{"identity", &fakeTools{identityErr: errors.New("secret identity detail")}, "memory_context", map[string]any{}, `{"error":"internal error"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := mcpTestToolCall(t, tc.fake, a, tc.tool, tc.args)
			text, isErr := mcpTestText(t, resp)
			if !isErr || text != tc.want {
				t.Fatalf("result text=%q isError=%v, want %q", text, isErr, tc.want)
			}
			if strings.Contains(text, "secret") || strings.Contains(text, "hidden") || strings.Contains(text, "password") {
				t.Fatalf("error detail leaked in %q", text)
			}
			var body map[string]any
			if err := json.Unmarshal([]byte(text), &body); err != nil || len(body) != 1 || body["error"] == nil {
				t.Fatalf("tool error text is not JSON error object: %q", text)
			}
		})
	}
}

func TestMCPStdioLimitsAndRecovery(t *testing.T) {
	f := &fakeTools{}
	a := Actor{Agent: "agent-1", Project: "/proj"}
	ping := `{"jsonrpc":"2.0","id":"max","method":"ping"}`

	var out bytes.Buffer
	exact := ping + strings.Repeat(" ", mcpMaxMessage-len(ping))
	if err := serveStdio(context.Background(), f, a, strings.NewReader(exact+"\n"), &out); err != nil {
		t.Fatalf("serveStdio exact limit: %v", err)
	}
	lines := mcpTestLines(t, out.Bytes())
	if len(lines) != 1 || lines[0]["id"] != "max" || len(mcpTestResult(t, lines[0])) != 0 {
		t.Fatalf("exact limit responses = %v", lines)
	}

	out.Reset()
	input := strings.Repeat("a", mcpMaxMessage+1) + "\n" + `{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n"
	if err := serveStdio(context.Background(), f, a, strings.NewReader(input), &out); err != nil {
		t.Fatalf("serveStdio oversized line: %v", err)
	}
	lines = mcpTestLines(t, out.Bytes())
	if len(lines) != 2 {
		t.Fatalf("oversized responses = %v", lines)
	}
	mcpTestRPCError(t, lines[0], -32600)
	if msg, _ := lines[0]["error"].(map[string]any)["message"].(string); msg != "request too large" {
		t.Fatalf("oversized message = %q", msg)
	}
	if lines[1]["id"].(float64) != 1 || len(mcpTestResult(t, lines[1])) != 0 {
		t.Fatalf("ping after oversized line = %v", lines[1])
	}

	out.Reset()
	input = "\n{bad\n" +
		`{"jsonrpc":"2.0","method":"notifications/progress","params":{}}` + "\n" +
		`{"jsonrpc":"2.0","id":"p","method":"ping"}` + "\n"
	if err := serveStdio(context.Background(), f, a, strings.NewReader(input), &out); err != nil {
		t.Fatalf("serveStdio recovery: %v", err)
	}
	lines = mcpTestLines(t, out.Bytes())
	if len(lines) != 2 {
		t.Fatalf("recovery responses = %v", lines)
	}
	mcpTestRPCError(t, lines[0], -32700)
	if lines[1]["id"] != "p" || len(mcpTestResult(t, lines[1])) != 0 {
		t.Fatalf("ping after parse error = %v", lines[1])
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := serveStdio(ctx, f, a, strings.NewReader(ping), &bytes.Buffer{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled serveStdio error = %v, want context.Canceled", err)
	}
}
