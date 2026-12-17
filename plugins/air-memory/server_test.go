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
	t.Helper()
	srv := httptest.NewServer(service{store: s, adminKey: "owner", hostKey: "host"}.handler())
	t.Cleanup(srv.Close)
	return srv.URL
}

func post(t *testing.T, url, key string, a Actor, data any, want int) []byte {
	t.Helper()
	b, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	r, err := http.NewRequest("POST", url, bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+key)
	r.Header.Set("X-Clowder-Agent-ID", a.Agent)
	r.Header.Set("X-Clowder-Project-Path", a.Project)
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

func TestScopedMCPAndHook(t *testing.T) {
	s := hybridStore(t)
	base := testService(t, s)
	a := Actor{"a", t.TempDir()}
	b := Actor{"b", t.TempDir()}
	req := func(actor Actor, name string, args object) string {
		data := object{"jsonrpc": "2.0", "method": "tools/call", "params": object{"name": "memory_" + name, "arguments": args}, "id": 1}
		out := post(t, base+"/mcp", "host", actor, data, 200)
		var resp struct {
			Result mcpToolResult `json:"result"`
		}
		if json.Unmarshal(out, &resp) != nil || len(resp.Result.Content) != 1 {
			t.Fatalf("bad rpc: %s", out)
		}
		return resp.Result.Content[0].Text
	}
	if !strings.Contains(req(a, "context", object{}), "agent") {
		t.Fatal("context missing")
	}
	ids := map[string]string{}
	for _, scope := range []string{"global", "project", "agent"} {
		var m Memory
		out := req(a, "save", object{"scope": scope, "text": "espresso " + scope, "tags": []string{"Air", "protocol"}})
		if json.Unmarshal([]byte(out), &m) != nil || m.ID == "" {
			t.Fatal(out)
		}
		ids[scope] = m.ID
	}
	search := func(actor Actor, want int) {
		t.Helper()
		var hits []Memory
		out := req(actor, "search", object{"query": "espresso"})
		if json.Unmarshal([]byte(out), &hits) != nil || len(hits) != want {
			t.Fatalf("actor %+v expected %d got %s", actor, want, out)
		}
	}
	search(a, 3)
	search(b, 1)
	search(Actor{"b", a.Project}, 2)
	search(Actor{"a", b.Project}, 2)
	for _, name := range []string{"search", "context"} {
		if !strings.Contains(req(b, name, object{"project": a.Project}), "denied") {
			t.Fatal("cross-project override")
		}
	}
	for _, scope := range []string{"agent", "project"} {
		if !strings.Contains(req(b, "forget", object{"id": ids[scope]}), "denied") {
			t.Fatal("cross-scope forget")
		}
		if !strings.Contains(req(b, "save", object{"id": ids[scope], "text": "forged"}), "denied") {
			t.Fatal("cross-scope edit")
		}
	}
	post(t, base+"/mcp", "owner", a, object{}, 403)
	post(t, base+"/api/state", "host", a, object{}, 401)
	ev := Event{AgentID: a.Agent, ProjectPaths: []string{a.Project}, UserMessage: "espresso"}
	before := base + "/hooks/turn.before"
	post(t, before, "", a, ev, 403)
	post(t, before, "host", b, ev, 403)
	for _, scope := range []string{"agent", "project"} {
		id, _ := owner(a, scope)
		for _, revoked := range []bool{true, false} {
			post(t, base+"/api/revoke", "owner", a, object{"scope": scope, "owner": id, "revoked": revoked}, 200)
			out := post(t, before, "host", a, ev, 200)
			if revoked {
				search(a, 0)
				if !strings.Contains(string(out), `"injectedMarkdown":""`) {
					t.Fatal(string(out))
				}
				post(t, base+"/api/graph", "owner", a, a, 403)
				if !strings.Contains(req(a, "save", object{"text": "espresso blocked"}), "denied") {
					t.Fatal("write while revoked")
				}
			} else {
				search(a, 3)
				if !bytes.Contains(out, []byte("espresso")) {
					t.Fatal("grant did not restore recall")
				}
			}
		}
	}
	if !strings.Contains(req(a, "save", object{"id": ids["agent"], "text": "espresso edited"}), "edited") {
		t.Fatal("id-based edit")
	}
	req(a, "forget", object{"id": ids["agent"]})
	search(a, 2)
}

func TestMockHookRoundTrip(t *testing.T) {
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
	base := testService(t, s)
	a := Actor{"dev", t.TempDir()}
	ev := Event{TopicID: "t", AgentID: "dev", ProjectPaths: []string{a.Project}, TurnMessages: json.RawMessage(`[{"role":"user","content":"publish offline"}]`)}
	post(t, base+"/hooks/turn.after", "host", a, ev, 202)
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
	ev.UserMessage = "release"
	if !bytes.Contains(post(t, base+"/hooks/turn.before", "host", a, ev, 200), []byte("offline")) || calls.Load() != 2 {
		t.Fatal("before must be local")
	}
	if out, e := s.Search(t.Context(), a, Query{Query: "unrelated"}); len(out) != 1 || e != nil || calls.Load() != 3 {
		t.Fatal("semantic search", out, e)
	}
}

// Exercise actual loopback HTTP, not just the search function. A breaker
// returning empty results for every request must never pass this test.
func TestTurnBeforeLoad(t *testing.T) {
	if testing.Short() {
		t.Skip("load")
	}
	ctx := t.Context()
	s := hybridStore(t)
	base := testService(t, s)
	a := Actor{"dev", projectKey(t.TempDir())}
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
		start := time.Now()
		raw := post(t, base+"/hooks/turn.before", "host", a, Event{UserMessage: needle}, 200)
		samples = append(samples, time.Since(start))
		if !strings.Contains(string(raw), needle) {
			t.Fatalf("missing %s at %v: %s", needle, time.Since(start), raw)
		}
	}
	slices.Sort(samples)
	t.Logf("1000 memories / 100 HTTP requests, 100 hits, p50=%v p95=%v max=%v", samples[49], samples[94], samples[99])
	if samples[99] >= 80*time.Millisecond {
		t.Fatalf("over budget %v", samples[99])
	}
	s.db.SetMaxOpenConns(1)
	c, e := s.db.Conn(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	t0 := time.Now()
	if s.before(context.Background(), a, "checklist0", t0) != "" || time.Since(t0) >= 80*time.Millisecond {
		t.Fatal("deadline missed on a saturated pool")
	}
}
