package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestProviderWriteOnlyAndRotation(t *testing.T) {
	t.Setenv("AIR_MEMORY_BASE_URL", "")
	t.Setenv("AIR_MEMORY_EMBEDDING_URL", "")
	s := hybridStore(t)
	base := testService(t, s)
	key := "not-a-real-access-credential"
	model := Model{BaseURL: "https://provider.invalid/v1", APIKey: key, EmbeddingURL: "https://vectors.invalid/v1", EmbeddingKey: key, EmbeddingModel: "test"}
	post(t, base+"/api/provider", "host", model, 401)
	post(t, base+"/api/provider", "owner", model, 200)
	for _, check := range []string{"state", "cli"} {
		if bytes.Contains(post(t, base+"/api/"+check, "owner", object{}, 200), []byte(key)) {
			t.Fatal("key returned to panel")
		}
	}
	m, e := loadModel(s.dir)
	if e != nil || *m != model || *s.model.Load() != model {
		t.Fatal("config not persisted or not live")
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		b, e := os.ReadFile(filepath.Join(s.dir, "memory.sqlite"+suffix))
		if e != nil && !os.IsNotExist(e) {
			t.Fatal(e)
		}
		if bytes.Contains(b, []byte(key)) {
			t.Fatal("credential in db")
		}
	}
	model.APIKey = ""
	model.EmbeddingKey = ""
	model.BaseURL = "http://outside.invalid"
	post(t, base+"/api/provider", "owner", model, 400)
	model.BaseURL = "https://different.invalid"
	post(t, base+"/api/provider", "owner", model, 200)
	next := s.model.Load()
	if next.APIKey != "" || next.EmbeddingKey != key {
		t.Fatal("key incorrectly routed across provider change")
	}
}

func TestUntrustedOriginAndBoundIdentity(t *testing.T) {
	s := hybridStore(t)
	ctx := t.Context()
	a := Actor{"dev", t.TempDir()}
	b := Actor{"other", t.TempDir()}
	if _, e := s.Save(ctx, b, Input{Text: "only project b", Scope: "project"}); e != nil {
		t.Fatal(e)
	}
	if _, e := s.Save(ctx, a, Input{Text: "only project a", Scope: "project"}); e != nil {
		t.Fatal(e)
	}
	svc := service{store: s, adminKey: "owner", hostKey: "host", actor: a}
	h := svc.handler()
	for _, origin := range []string{"null", "http://example.invalid", "http://127.0.0.1:12345"} {
		req := httptest.NewRequest("POST", "http://127.0.0.1:12345/mcp", nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("Authorization", "Bearer host")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 403 {
			t.Fatal("browser access to host channel")
		}
	}
	for _, origin := range []string{"null", "http://example.invalid"} {
		req := httptest.NewRequest("POST", "http://127.0.0.1:12345/api/state", strings.NewReader(`{}`))
		req.Header.Set("Origin", origin)
		req.Header.Set("Authorization", "Bearer owner")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != 403 || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatal("untrusted origin on admin channel")
		}
	}
	req := httptest.NewRequest("POST", "http://127.0.0.1:12345/api/state", strings.NewReader(`{}`))
	req.Header.Set("Origin", "http://127.0.0.1:12345")
	req.Header.Set("Authorization", "Bearer owner")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("same-origin admin request or stale CORS: %d %q", w.Code, w.Header().Get("Access-Control-Allow-Origin"))
	}
	forged := func(body string) *http.Request {
		r := httptest.NewRequest("POST", "http://127.0.0.1:12345/mcp", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer host")
		r.Header.Set("X-Clowder-Agent-ID", b.Agent)
		r.Header.Set("X-Clowder-Project-Path", b.Project)
		r.Header.Set("X-Clowder-Topic-ID", "forged")
		return r
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, forged(`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"memory_search","arguments":{"query":"only project","project":"`+strings.ReplaceAll(b.Project, `\`, `\\`)+`"}},"id":1}`))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "denied") {
		t.Fatalf("forged headers escaped bound identity: %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, forged(`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"memory_context","arguments":{}},"id":1}`))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `\"agent\":\"dev\"`) {
		t.Fatalf("context did not report bound identity: %d %s", w.Code, w.Body.String())
	}
	// Removing the peer and hook protocol means those private routes no longer exist.
	for _, hook := range []string{"/hooks/turn.before", "/hooks/turn.after", "/hooks/topic.sealed"} {
		r := httptest.NewRequest("POST", "http://127.0.0.1:12345"+hook, strings.NewReader(`{"userMessage":"sensitive"}`))
		w = httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 404 {
			t.Fatalf("hook route still active %s: %d", hook, w.Code)
		}
	}
}

func TestPatternStrengthAndRollback(t *testing.T) {
	s := hybridStore(t)
	ctx := t.Context()
	a := Actor{"dev", projectKey(t.TempDir())}
	if e := s.write(ctx, func(tx *sql.Tx) error {
		for i, topic := range []string{"one", "two", "three"} {
			m := Memory{Input: Input{Scope: "project", Text: []string{"ship patches", "review logs", "build binaries"}[i]}, Entities: []string{"air", "release"}, Topic: topic, Source: "turn.after"}
			if _, e := s.save(ctx, tx, a, m); e != nil {
				return e
			}
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	if e := s.accept(ctx, "dream", a, Event{TopicID: "three", Reason: "archived"}); e != nil {
		t.Fatal(e)
	}
	if ok, e := s.step(ctx); !ok || e != nil {
		t.Fatal(ok, e)
	}
	graph := func() int {
		edges, e := s.inspect(ctx, a, "graph")
		if e != nil || len(edges) != 1 {
			t.Fatal(edges, e)
		}
		return edges[0]["weight"].(int)
	}
	if graph() != 5 {
		t.Fatal("recurring edge not strengthened")
	}
	runs, e := s.inspect(ctx, a, "runs")
	if e != nil || len(runs) != 1 {
		t.Fatal(e)
	}
	id := runs[0]["id"].(string)
	if !errors.Is(s.rollback(ctx, Actor{"dev", t.TempDir()}, id), errDenied) {
		t.Fatal("foreign rollback")
	}
	if e = s.rollback(ctx, a, id); e != nil || graph() != 3 {
		t.Fatal("incomplete graph rollback", e)
	}
}

func TestForgetFenceAndSanitization(t *testing.T) {
	s := hybridStore(t)
	a := Actor{"dev", t.TempDir()}
	ctx := context.Background()
	const text = "I prefer green tea."
	ev := Event{TopicID: "one", TurnMessages: json.RawMessage(`[{"role":"user","content":"I prefer green tea."},{"role":"user","content":"API_KEY=never-save-this"}]`), ToolSummary: json.RawMessage(`{"environment":{"TEMP":"prevent"},"api_key":"prevent","nested":[{"SERVER_ROOT":"prevent"}]}`)}
	if e := s.accept(ctx, "extract", a, ev); e != nil {
		t.Fatal(e)
	}
	var payload string
	if e := s.db.QueryRow("SELECT payload FROM jobs").Scan(&payload); e != nil || strings.Contains(payload, "never-save") || strings.Contains(payload, "prevent") {
		t.Fatal("unsanitized job")
	}
	for _, v := range []string{"-----BEGIN RSA PRIVATE KEY-----", "Bearer abc123", "sk-proj-abcd1234", "ghp_abcdefgh1234", "https://alice:pwd@corp.invalid", "MY_SERVICE=bad"} {
		if _, e := s.Save(ctx, a, Input{Text: "test", Why: v}); e != errInvalid {
			t.Fatal("accepted unsafe evidence")
		}
	}
	m, e := s.Save(ctx, a, Input{Text: text})
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Forget(ctx, a, m.ID); e != nil {
		t.Fatal(e)
	}
	if ok, e := s.step(ctx); !ok || e != nil {
		t.Fatal(ok, e)
	}
	if hits, e := s.Search(ctx, a, Query{}); len(hits) != 0 || e != nil {
		t.Fatal("forgotten memory resurrected", hits, e)
	}
}

func TestWorkerLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.lock")
	acquire := func() *os.File {
		f, e := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0600)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	a, b := acquire(), acquire()
	if tryLock(a) != nil || tryLock(b) == nil {
		t.Fatal("worker lock not exclusive")
	}
	a.Close()
	if tryLock(b) != nil {
		t.Fatal("worker lock not released")
	}
}

func TestRetryCannotUndoNewerPreference(t *testing.T) {
	var calls atomic.Int32
	server := ptMock(t, func(w http.ResponseWriter, _ *http.Request) {
		choice := "old"
		switch calls.Add(1) {
		case 1:
			w.WriteHeader(503)
			return
		case 2:
			choice = "new"
		}
		ptChat(w, Analysis{Facts: []Fact{{Kind: "preference", Text: choice, Key: "theme"}}})
	})
	ctx := t.Context()
	s := ptOpen(t, t.TempDir(), server.URL)
	a := ptActor(t)
	now := time.Now()
	s.now = func() time.Time { return now }
	for _, topic := range []string{"old", "new"} {
		if e := s.accept(ctx, "extract", a, Event{TopicID: topic, TurnMessages: []byte(`[{"role":"user","content":"choose theme"}]`)}); e != nil {
			t.Fatal(e)
		}
	}
	if ok, e := s.step(ctx); !ok || e == nil {
		t.Fatal("expected retry", ok, e)
	}
	if ok, e := s.step(ctx); !ok || e != nil {
		t.Fatal("new preference", ok, e)
	}
	now = now.Add(2 * time.Second)
	if ok, e := s.step(ctx); !ok || e != nil {
		t.Fatal("late retry", ok, e)
	}
	active := ptActive(t, ctx, s, a)
	if len(active) != 1 || active[0].Text != "new" || calls.Load() != 3 {
		t.Fatal(active, calls.Load())
	}
}

func TestBeforeNeedsMeaningfulOverlap(t *testing.T) {
	s := hybridStore(t)
	ctx := t.Context()
	a := ptActor(t)
	for _, in := range []Input{
		{Text: "我喜欢在周五发布。", Scope: "project", Tags: []string{"Air"}},
		{Text: "离线打包检查", Scope: "project", Tags: []string{"Air"}},
		{Text: "无关的成员信息", Scope: "agent", Tags: []string{"Air"}},
		{Text: "Please use the green theme.", Scope: "global"},
	} {
		if _, e := s.Save(ctx, a, in); e != nil {
			t.Fatal(e)
		}
	}
	for _, query := range []string{"我的天气怎么样", "What is the forecast?"} {
		if got := s.before(ctx, a, query, time.Now()); got != "" {
			t.Fatal("weak match", got)
		}
	}
	got := s.before(ctx, a, "发布流程", time.Now())
	if !strings.Contains(got, "周五") || !strings.Contains(got, "打包") || strings.Contains(got, "成员") {
		t.Fatal("incorrect expansion", got)
	}
}
