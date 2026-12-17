package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testService(t *testing.T, s *Store) string {
	return testServiceAs(t, s, Actor{})
}

func testServiceAs(t *testing.T, s *Store, a Actor) string {
	t.Helper()
	srv := httptest.NewServer(service{store: s, adminKey: "owner", hostKey: "host", actor: a}.handler())
	t.Cleanup(srv.Close)
	return srv.URL
}

func postHeaders(t *testing.T, url, key string, headers map[string]string, data any, want int) []byte {
	t.Helper()
	b, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	r, err := http.NewRequest("POST", url, bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != want {
		t.Fatalf("POST %s status=%d want=%d err=%v body=%s", url, res.StatusCode, want, err, out)
	}
	return out
}

func post(t *testing.T, url, key string, data any, want int) []byte {
	t.Helper()
	return postHeaders(t, url, key, nil, data, want)
}

func TestScopedMCPAndAdmin(t *testing.T) {
	s := hybridStore(t)
	a := Actor{"a", t.TempDir()}
	b := Actor{"b", t.TempDir()}
	servers := map[Actor]string{
		a:                testServiceAs(t, s, a),
		b:                testServiceAs(t, s, b),
		{"b", a.Project}: testServiceAs(t, s, Actor{"b", a.Project}),
		{"a", b.Project}: testServiceAs(t, s, Actor{"a", b.Project}),
	}
	call := func(actor Actor, name string, args object) string {
		t.Helper()
		base, ok := servers[actor]
		if !ok {
			t.Fatalf("missing server for %+v", actor)
		}
		data := object{"jsonrpc": "2.0", "method": "tools/call", "params": object{"name": "memory_" + name, "arguments": args}, "id": 1}
		out := post(t, base+"/mcp", "host", data, 200)
		var resp struct {
			Result mcpToolResult `json:"result"`
		}
		if json.Unmarshal(out, &resp) != nil || len(resp.Result.Content) != 1 {
			t.Fatalf("bad rpc: %s", out)
		}
		return resp.Result.Content[0].Text
	}
	if !strings.Contains(call(a, "context", object{}), "agent") {
		t.Fatal("context missing")
	}
	ids := map[string]string{}
	for _, scope := range []string{"global", "project", "agent"} {
		var m Memory
		out := call(a, "save", object{"scope": scope, "text": "espresso " + scope, "tags": []string{"Air", "protocol"}})
		if json.Unmarshal([]byte(out), &m) != nil || m.ID == "" {
			t.Fatal(out)
		}
		ids[scope] = m.ID
	}
	search := func(actor Actor, want int) {
		t.Helper()
		var hits []Memory
		out := call(actor, "search", object{"query": "espresso"})
		if json.Unmarshal([]byte(out), &hits) != nil || len(hits) != want {
			t.Fatalf("actor %+v expected %d got %s", actor, want, out)
		}
	}
	search(a, 3)
	search(b, 1)
	search(Actor{"b", a.Project}, 2)
	search(Actor{"a", b.Project}, 2)
	for _, name := range []string{"search", "context"} {
		if !strings.Contains(call(b, name, object{"project": a.Project}), "denied") {
			t.Fatal("cross-project override")
		}
	}
	for _, scope := range []string{"agent", "project"} {
		if !strings.Contains(call(b, "forget", object{"id": ids[scope]}), "denied") {
			t.Fatal("cross-scope forget")
		}
		if !strings.Contains(call(b, "save", object{"id": ids[scope], "text": "forged"}), "denied") {
			t.Fatal("cross-scope edit")
		}
	}
	baseA := servers[a]
	post(t, baseA+"/mcp", "owner", object{}, 403)
	post(t, baseA+"/api/state", "host", object{}, 401)
	// Request headers are never an identity source. Unknown/forged headers
	// cannot switch the bound process identity or widen a project scope.
	forged := map[string]string{
		"X-Clowder-Agent-ID":     b.Agent,
		"X-Clowder-Project-Path": b.Project,
		"X-Clowder-Topic-ID":     "forged-topic",
	}
	ctxData := object{"jsonrpc": "2.0", "method": "tools/call", "params": object{"name": "memory_context", "arguments": object{}}, "id": 1}
	ctxOut := postHeaders(t, baseA+"/mcp", "host", forged, ctxData, 200)
	var ctxResp struct {
		Result mcpToolResult `json:"result"`
	}
	if json.Unmarshal(ctxOut, &ctxResp) != nil || len(ctxResp.Result.Content) != 1 {
		t.Fatalf("bad forged response: %s", ctxOut)
	}
	var identity struct {
		Identity Actor `json:"identity"`
	}
	if json.Unmarshal([]byte(ctxResp.Result.Content[0].Text), &identity) != nil || identity.Identity.Agent != a.Agent ||
		projectKey(identity.Identity.Project) != projectKey(a.Project) {
		t.Fatalf("forged headers switched identity: %s", ctxResp.Result.Content[0].Text)
	}
	forgedSearch := object{"jsonrpc": "2.0", "method": "tools/call", "params": object{"name": "memory_search", "arguments": object{"query": "espresso", "project": b.Project}}, "id": 1}
	if out := postHeaders(t, baseA+"/mcp", "host", forged, forgedSearch, 200); !bytes.Contains(out, []byte("denied")) {
		t.Fatalf("forged project escalated: %s", out)
	}
	// Private hook routes and peer protocol are gone.
	ev := Event{AgentID: a.Agent, ProjectPaths: []string{a.Project}, UserMessage: "espresso"}
	for _, hook := range []string{"/hooks/turn.before", "/hooks/turn.after", "/hooks/topic.sealed"} {
		post(t, baseA+hook, "", ev, 404)
		post(t, baseA+hook, "host", ev, 404)
	}
	for _, scope := range []string{"agent", "project"} {
		id, _ := owner(a, scope)
		for _, revoked := range []bool{true, false} {
			post(t, baseA+"/api/revoke", "owner", object{"scope": scope, "owner": id, "revoked": revoked}, 200)
			if revoked {
				search(a, 0)
				if got := s.before(context.Background(), Actor{a.Agent, projectKey(a.Project)}, "espresso", time.Now()); got != "" {
					t.Fatalf("local recall survived revoke: %q", got)
				}
				post(t, baseA+"/api/graph", "owner", a, 403)
				if !strings.Contains(call(a, "save", object{"text": "espresso blocked"}), "denied") {
					t.Fatal("write while revoked")
				}
			} else {
				search(a, 3)
				if got := s.before(context.Background(), Actor{a.Agent, projectKey(a.Project)}, "espresso", time.Now()); !strings.Contains(got, "espresso") {
					t.Fatal("grant did not restore recall")
				}
			}
		}
	}
	if !strings.Contains(call(a, "save", object{"id": ids["agent"], "text": "espresso edited"}), "edited") {
		t.Fatal("id-based edit")
	}
	call(a, "forget", object{"id": ids["agent"]})
	search(a, 2)
}

func TestMockModelExtractionAndRecall(t *testing.T) {
	var calls atomic.Int64
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/embeddings" {
			io.WriteString(w, `{"data":[{"embedding":[1,0]}]}`)
			return
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"{\"facts\":[{\"kind\":\"rule\",\"text\":\"release offline\",\"entities\":[\"Air\",\"release\"]}]}"}}]}`)
	}))
	defer llm.Close()
	s, e := openStore(t.TempDir(), &Model{BaseURL: llm.URL, EmbeddingURL: llm.URL, EmbeddingModel: "test"})
	if e != nil {
		t.Fatal(e)
	}
	defer s.db.Close()
	a := Actor{"dev", projectKey(t.TempDir())}
	base := testServiceAs(t, s, a)
	ev := Event{TopicID: "t", AgentID: "dev", ProjectPaths: []string{a.Project}, TurnMessages: json.RawMessage(`[{"role":"user","content":"publish offline"}]`)}
	if e := s.accept(t.Context(), "extract", a, ev); e != nil {
		t.Fatal(e)
	}
	if calls.Load() != 0 {
		t.Fatal("handler invoked model inline")
	}
	for range 2 {
		if ok, e := s.step(t.Context()); !ok || e != nil {
			t.Fatal(ok, e)
		}
	}
	if calls.Load() != 2 {
		t.Fatal("missing extraction or embedding")
	}
	if got := s.before(t.Context(), Actor{a.Agent, projectKey(a.Project)}, "release", time.Now()); !strings.Contains(got, "offline") || calls.Load() != 2 {
		t.Fatal("before must be local")
	}
	if out, e := s.Search(t.Context(), a, Query{Query: "unrelated"}); len(out) != 1 || e != nil || calls.Load() != 3 {
		t.Fatal("semantic search", out, e)
	}
	out := post(t, base+"/mcp", "host", object{
		"jsonrpc": "2.0", "method": "tools/call",
		"params": object{"name": "memory_search", "arguments": object{"query": "release"}}, "id": 1,
	}, 200)
	if !bytes.Contains(out, []byte("offline")) {
		t.Fatalf("MCP recall missing extracted fact: %s", out)
	}
}

// Exercise actual loopback HTTP, not just the search function. A breaker
// returning empty results for every request must never pass this test.
func TestLocalRecallLoad(t *testing.T) {
	if testing.Short() {
		t.Skip("load")
	}
	ctx := t.Context()
	s := hybridStore(t)
	a := Actor{"dev", projectKey(t.TempDir())}
	base := testServiceAs(t, s, a)
	err := s.write(ctx, func(tx *sql.Tx) error {
		for n := range 1000 {
			m := Memory{Input: Input{Text: fmt.Sprintf("版本验收 checklist%d", n), Scope: "project", Tags: []string{fmt.Sprintf("group%d", n%100), "air"}}}
			if _, e := s.save(ctx, tx, a, m); e != nil {
				return e
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	samples := []time.Duration{}
	for n := range 100 {
		needle := fmt.Sprintf("checklist%d", n*9)
		data := object{
			"jsonrpc": "2.0", "method": "tools/call",
			"params": object{"name": "memory_search", "arguments": object{"query": needle}},
			"id":     n + 1,
		}
		start := time.Now()
		raw := post(t, base+"/mcp", "host", data, 200)
		samples = append(samples, time.Since(start))
		if !strings.Contains(string(raw), needle) {
			t.Fatalf("missing %s at %v: %s", needle, time.Since(start), raw)
		}
	}
	slices.Sort(samples)
	budget := 80 * time.Millisecond
	if raceDetectorEnabled {
		budget = 500 * time.Millisecond
	}
	t.Logf("1000 memories / 100 HTTP MCP requests, 100 hits, p50=%v p95=%v max=%v budget=%v", samples[49], samples[94], samples[99], budget)
	if samples[99] >= budget {
		t.Fatalf("over budget %v (budget %v)", samples[99], budget)
	}
	s.db.SetMaxOpenConns(1)
	c, e := s.db.Conn(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	t0 := time.Now()
	recallBudget := 80 * time.Millisecond
	if raceDetectorEnabled {
		recallBudget = 250 * time.Millisecond
	}
	if s.before(context.Background(), a, "checklist0", t0) != "" || time.Since(t0) >= recallBudget {
		t.Fatal("deadline missed on a saturated pool")
	}
}
