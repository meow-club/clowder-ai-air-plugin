package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func ptActor(t *testing.T) Actor {
	t.Helper()
	dir, err := os.MkdirTemp("", "amp-")
	if err != nil {
		t.Fatalf("project temp dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	a, err := normalize(Actor{Agent: "agent-a", Project: filepath.Join(dir, "project")})
	if err != nil {
		t.Fatalf("normalize actor: %v", err)
	}
	return a
}

func ptOpen(t *testing.T, dir, baseURL string) *Store {
	t.Helper()
	s, err := openStore(dir, &Model{BaseURL: baseURL})
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	t.Cleanup(func() { _ = s.db.Close() })
	return s
}

func ptConfigure(t *testing.T, ctx context.Context, s *Store, c Config) {
	t.Helper()
	if err := s.setConfig(ctx, c); err != nil {
		t.Fatalf("setConfig: %v", err)
	}
}

func ptMock(t *testing.T, handle func(http.ResponseWriter, *http.Request)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/chat/completions" {
			http.Error(w, "unexpected request", http.StatusNotFound)
			return
		}
		handle(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func ptChat(w http.ResponseWriter, a Analysis) {
	content, err := json.Marshal(a)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"choices": []any{map[string]any{
			"message": map[string]any{"role": "assistant", "content": string(content)},
		}},
	})
}

func ptActive(t *testing.T, ctx context.Context, s *Store, a Actor) []Memory {
	t.Helper()
	ms, err := s.Search(ctx, a, Query{Limit: 50})
	if err != nil {
		t.Fatalf("search active: %v", err)
	}
	return ms
}

func ptFind(ms []Memory, text string) (Memory, bool) {
	for _, m := range ms {
		if m.Text == text {
			return m, true
		}
	}
	return Memory{}, false
}

func ptCount(t *testing.T, ctx context.Context, s *Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.db.QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
		t.Fatalf("count query: %v", err)
	}
	return n
}

func ptExtractJob(t *testing.T, ctx context.Context, s *Store) (state string, attempts int, due int64, payload string) {
	t.Helper()
	err := s.db.QueryRowContext(ctx, `SELECT state,attempts,due,payload FROM jobs
 WHERE kind='extract' ORDER BY created DESC,rowid DESC LIMIT 1`).Scan(&state, &attempts, &due, &payload)
	if err != nil {
		t.Fatalf("extract job: %v", err)
	}
	return
}

func ptLatestRun(t *testing.T, ctx context.Context, s *Store) string {
	t.Helper()
	var id string
	if err := s.db.QueryRowContext(ctx, `SELECT id FROM dream_runs ORDER BY at DESC,rowid DESC LIMIT 1`).Scan(&id); err != nil {
		t.Fatalf("latest run: %v", err)
	}
	return id
}

func ptChanges(t *testing.T, ctx context.Context, s *Store, runID string) []change {
	t.Helper()
	var raw string
	if err := s.db.QueryRowContext(ctx, `SELECT changes FROM dream_runs WHERE id=?`, runID).Scan(&raw); err != nil {
		t.Fatalf("run changes: %v", err)
	}
	var out []change
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("decode changes: %v", err)
	}
	return out
}

func TestPipelineExtractPersistDedupRestart(t *testing.T) {
	ctx := context.Background()
	actor := ptActor(t)
	const token = "sk-live1234567890"

	var mu sync.Mutex
	calls := 0
	countCalls := func() int {
		mu.Lock()
		defer mu.Unlock()
		return calls
	}
	srv := ptMock(t, func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		ptChat(w, Analysis{
			Summary: "部署端口配置为 11",
			Facts: []Fact{
				{Text: "部署端口: 11", Kind: "fact", Key: "deploy.port", Tags: []string{"deploy"}, Entities: []string{"port"}},
				{Text: "api key: " + token, Kind: "fact"},
			},
		})
	})

	dir := t.TempDir()
	s := ptOpen(t, dir, srv.URL)
	ptConfigure(t, ctx, s, Config{Extract: true, Dream: false, ExtractModel: "mock", Hourly: 32000, Daily: 180000, IdleMinutes: 30})
	ev := Event{
		TopicID:      "topic-1",
		UserMessage:  "password=hunter2",
		TurnMessages: json.RawMessage(`[{"role":"user","content":"部署端口 11"},{"role":"user","content":"token: ` + token + `"}]`),
		ToolSummary:  json.RawMessage(`{"env":"SECRET=1","note":"` + token + `"}`),
	}
	if err := s.accept(ctx, "extract", actor, ev); err != nil {
		t.Fatalf("accept: %v", err)
	}
	if err := s.accept(ctx, "extract", actor, ev); err != nil {
		t.Fatalf("accept duplicate: %v", err)
	}
	if n := ptCount(t, ctx, s, `SELECT count(*) FROM jobs WHERE kind='extract'`); n != 1 {
		t.Fatalf("duplicate accept enqueued %d jobs", n)
	}
	var payload string
	if err := s.db.QueryRowContext(ctx, `SELECT payload FROM jobs`).Scan(&payload); err != nil {
		t.Fatalf("job payload: %v", err)
	}
	if strings.Contains(payload, token) || strings.Contains(payload, "hunter2") ||
		!strings.Contains(payload, "[redacted]") || !strings.Contains(payload, "部署端口 11") {
		t.Fatalf("job payload not sanitized: %s", payload)
	}

	// A fresh Store on the same directory is a process restart: the job survives.
	if err := s.db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	s = ptOpen(t, dir, srv.URL)
	ok, err := s.step(ctx)
	if err != nil || !ok {
		t.Fatalf("step after restart: ok=%v err=%v", ok, err)
	}
	if countCalls() != 1 {
		t.Fatalf("model calls=%d", countCalls())
	}
	active := ptActive(t, ctx, s, actor)
	if len(active) != 2 {
		t.Fatalf("active memories=%d: %+v", len(active), active)
	}
	fact, found := ptFind(active, "部署端口: 11")
	if !found || fact.Key != "deploy.port" || fact.Source != "turn.after" || fact.Strength != 1 {
		t.Fatalf("unexpected fact: %+v", fact)
	}
	factID := fact.ID
	if _, found := ptFind(active, "部署端口配置为 11"); !found {
		t.Fatalf("summary episode missing: %+v", active)
	}
	if n := ptCount(t, ctx, s, `SELECT count(*) FROM memories WHERE text LIKE ? OR payload LIKE ?`, "%"+token+"%", "%"+token+"%"); n != 0 {
		t.Fatalf("secret stored in %d memories", n)
	}

	hits, err := s.Search(ctx, actor, Query{Query: "部署端口", Limit: 10})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if _, found := ptFind(hits, "部署端口: 11"); !found {
		t.Fatalf("query missed stored fact: %+v", hits)
	}

	// A second event reuses the same extracted fact and must deduplicate it.
	ev2 := Event{TopicID: "topic-2", TurnMessages: json.RawMessage(`[{"role":"user","content":"再次确认部署端口 11"}]`)}
	if err := s.accept(ctx, "extract", actor, ev2); err != nil {
		t.Fatalf("accept second: %v", err)
	}
	if ok, err = s.step(ctx); err != nil || !ok {
		t.Fatalf("second step: ok=%v err=%v", ok, err)
	}
	if countCalls() != 2 {
		t.Fatalf("model calls=%d", countCalls())
	}
	active = ptActive(t, ctx, s, actor)
	if len(active) != 2 {
		t.Fatalf("dedup created %d active memories", len(active))
	}
	fact, found = ptFind(active, "部署端口: 11")
	if !found || fact.ID != factID || fact.Strength != 2 {
		t.Fatalf("fact not deduplicated: %+v", fact)
	}
	if summary, found := ptFind(active, "部署端口配置为 11"); !found || summary.Strength != 2 {
		t.Fatalf("summary not deduplicated: %+v", summary)
	}

	if err := s.db.Close(); err != nil {
		t.Fatalf("close for scan: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	for _, entry := range entries {
		b, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", entry.Name(), err)
		}
		if strings.Contains(string(b), token) || strings.Contains(string(b), "hunter2") {
			t.Fatalf("sensitive content persisted in %s", entry.Name())
		}
	}
}

func TestPipelineAsyncWorker(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	actor := ptActor(t)
	srv := ptMock(t, func(w http.ResponseWriter, _ *http.Request) {
		ptChat(w, Analysis{Facts: []Fact{{Text: "异步提取: Go 并发", Kind: "fact"}}})
	})
	s := ptOpen(t, t.TempDir(), srv.URL)
	ptConfigure(t, ctx, s, Config{Extract: true, Dream: false, ExtractModel: "mock", Hourly: 32000, Daily: 180000, IdleMinutes: 30})

	done := make(chan struct{})
	go func() {
		defer close(done)
		s.work(ctx)
	}()
	if err := s.accept(ctx, "extract", actor, Event{TopicID: "topic-async", TurnMessages: json.RawMessage(`[{"role":"user","content":"async turn"}]`)}); err != nil {
		t.Fatalf("accept: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	found := false
	for time.Now().Before(deadline) {
		ms, err := s.Search(ctx, actor, Query{Limit: 10})
		if err != nil {
			t.Fatalf("search: %v", err)
		}
		if _, ok := ptFind(ms, "异步提取: Go 并发"); ok {
			found = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !found {
		t.Fatal("worker did not process the queued job asynchronously")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not stop")
	}
	if n := ptCount(t, context.Background(), s, `SELECT count(*) FROM jobs WHERE state='done' AND payload=''`); n != 1 {
		t.Fatalf("done jobs=%d", n)
	}
}

func TestPipelineRevokeInFlight(t *testing.T) {
	ctx := context.Background()
	actor := ptActor(t)
	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce, releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	srv := ptMock(t, func(w http.ResponseWriter, _ *http.Request) {
		startOnce.Do(func() { close(started) })
		<-release
		ptChat(w, Analysis{Facts: []Fact{{Text: "不应入库的端口: 22", Kind: "fact"}}})
	})
	s := ptOpen(t, t.TempDir(), srv.URL)
	ptConfigure(t, ctx, s, Config{Extract: true, Dream: false, ExtractModel: "mock", Hourly: 32000, Daily: 180000, IdleMinutes: 30})
	if err := s.accept(ctx, "extract", actor, Event{TopicID: "topic-revoke", TurnMessages: json.RawMessage(`[{"role":"user","content":"revoke while running"}]`)}); err != nil {
		t.Fatalf("accept: %v", err)
	}

	type outcome struct {
		ok  bool
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		ok, err := s.step(ctx)
		ch <- outcome{ok, err}
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("model request did not start")
	}
	if err := s.revoke(ctx, "project", actor.Project, true); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	unblock()
	select {
	case out := <-ch:
		if !out.ok || !errors.Is(out.err, errDenied) {
			t.Fatalf("step after revoke: ok=%v err=%v", out.ok, out.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("step did not finish after revoke")
	}

	if n := ptCount(t, ctx, s, `SELECT count(*) FROM memories`); n != 0 {
		t.Fatalf("revoked in-flight task stored %d memories", n)
	}
	if n := ptCount(t, ctx, s, `SELECT count(*) FROM jobs`); n != 0 {
		t.Fatalf("revoked jobs remain: %d", n)
	}
	hits, err := s.Search(ctx, actor, Query{Query: "端口", Limit: 10})
	if err != nil {
		t.Fatalf("search revoked: %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("revoked actor still sees memories: %+v", hits)
	}
	if err := s.accept(ctx, "extract", actor, Event{TopicID: "topic-after", TurnMessages: json.RawMessage(`[{"role":"user","content":"after revoke"}]`)}); !errors.Is(err, errDenied) {
		t.Fatalf("accept after revoke err=%v", err)
	}
	if err := s.revoke(ctx, "project", actor.Project, false); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if n := ptCount(t, ctx, s, `SELECT count(*) FROM jobs`); n != 0 {
		t.Fatalf("restoring access resurrected %d jobs", n)
	}
}

func TestPipelineCorrectionAndSearch(t *testing.T) {
	ctx := context.Background()
	actor := ptActor(t)
	var mu sync.Mutex
	call := 0
	answers := []Analysis{
		{Facts: []Fact{{Text: "部署端口: 11", Kind: "rule", Key: "deploy.port"}}},
		{Facts: []Fact{{Text: "部署端口: 22", Kind: "rule", Key: "deploy.port"}}},
	}
	srv := ptMock(t, func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		i := call
		call++
		mu.Unlock()
		if i >= len(answers) {
			http.Error(w, "unexpected call", http.StatusInternalServerError)
			return
		}
		ptChat(w, answers[i])
	})
	s := ptOpen(t, t.TempDir(), srv.URL)
	ptConfigure(t, ctx, s, Config{Extract: true, Dream: false, ExtractModel: "mock", Hourly: 32000, Daily: 180000, IdleMinutes: 30})

	var manualID string
	if err := s.write(ctx, func(tx *sql.Tx) error {
		m, err := s.save(ctx, tx, actor, Memory{
			Input:  Input{Text: "部署端口: 33", Kind: "rule", Scope: "project"},
			Key:    "deploy.port",
			Source: "manual",
		})
		if err == nil {
			manualID = m.ID
		}
		return err
	}); err != nil {
		t.Fatalf("manual save: %v", err)
	}

	event := func(topic string) Event {
		return Event{TopicID: topic, TurnMessages: json.RawMessage(`[{"role":"user","content":"update deploy port"}]`)}
	}
	if err := s.accept(ctx, "extract", actor, event("topic-1")); err != nil {
		t.Fatalf("accept first: %v", err)
	}
	if ok, err := s.step(ctx); err != nil || !ok {
		t.Fatalf("first step: ok=%v err=%v", ok, err)
	}
	active := ptActive(t, ctx, s, actor)
	old, found := ptFind(active, "部署端口: 11")
	if !found {
		t.Fatalf("first rule missing: %+v", active)
	}

	if err := s.accept(ctx, "extract", actor, event("topic-2")); err != nil {
		t.Fatalf("accept second: %v", err)
	}
	if ok, err := s.step(ctx); err != nil || !ok {
		t.Fatalf("second step: ok=%v err=%v", ok, err)
	}
	stored, err := load(ctx, s.db, old.ID)
	if err != nil {
		t.Fatalf("load old rule: %v", err)
	}
	if stored.Archived != "superseded" {
		t.Fatalf("old rule archived=%q", stored.Archived)
	}
	active = ptActive(t, ctx, s, actor)
	if len(active) != 2 {
		t.Fatalf("active=%d: %+v", len(active), active)
	}
	if _, found := ptFind(active, "部署端口: 11"); found {
		t.Fatal("superseded rule still active")
	}
	if _, found := ptFind(active, "部署端口: 22"); !found {
		t.Fatal("corrected rule missing")
	}
	manual, found := ptFind(active, "部署端口: 33")
	if !found || manual.ID != manualID {
		t.Fatalf("manual rule was replaced: %+v", active)
	}
	hits, err := s.Search(ctx, actor, Query{Query: "部署端口", Limit: 10})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if _, found := ptFind(hits, "部署端口: 22"); !found {
		t.Fatalf("search missed corrected rule: %+v", hits)
	}
	if _, found := ptFind(hits, "部署端口: 11"); found {
		t.Fatalf("search returned superseded rule: %+v", hits)
	}
	if n := ptCount(t, ctx, s, `SELECT count(*) FROM dream_runs WHERE reason='correction'`); n != 1 {
		t.Fatalf("correction audit runs=%d", n)
	}
	changes := ptChanges(t, ctx, s, ptLatestRun(t, ctx, s))
	if len(changes) != 1 || changes[0].Before.ID != old.ID || changes[0].Action != "superseded" {
		t.Fatalf("unexpected correction audit: %+v", changes)
	}
}

func TestPipelineDreamAuditRollbackVersion(t *testing.T) {
	ctx := context.Background()
	actor := ptActor(t)
	now := time.Date(2025, 1, 2, 12, 0, 0, 0, time.UTC)
	s := ptOpen(t, t.TempDir(), "")
	s.now = func() time.Time { return now }
	ptConfigure(t, ctx, s, Config{Extract: false, Dream: true, ExtractModel: "mock", Hourly: 32000, Daily: 180000, IdleMinutes: 30})

	save := func(in Input) Memory {
		t.Helper()
		in.Scope = "project"
		if in.Kind == "" {
			in.Kind = "fact"
		}
		m, err := s.Save(ctx, actor, in)
		if err != nil {
			t.Fatalf("save %q: %v", in.Text, err)
		}
		return m
	}
	port11 := save(Input{Text: "部署端口: 11"})
	port22 := save(Input{Text: "部署端口: 22"})
	nearOld := save(Input{Text: "deploy build cache warm before release alpha beta gamma delta"})
	nearNew := save(Input{Text: "deploy build cache warm before release alpha beta gamma delta extra"})

	dream := func() {
		t.Helper()
		if err := s.accept(ctx, "dream", actor, Event{TopicID: "topic", Reason: "archived"}); err != nil {
			t.Fatalf("accept dream: %v", err)
		}
		ok, err := s.step(ctx)
		if err != nil || !ok {
			t.Fatalf("dream step: ok=%v err=%v", ok, err)
		}
	}
	dream()
	run1 := ptLatestRun(t, ctx, s)
	actions := map[string]string{}
	for _, c := range ptChanges(t, ctx, s, run1) {
		actions[c.After.ID] = c.Action
	}
	if actions[port11.ID] != "superseded" || actions[nearOld.ID] != "duplicate" || actions[nearNew.ID] != "merge" {
		t.Fatalf("unexpected dream actions: %+v", actions)
	}
	active := ptActive(t, ctx, s, actor)
	if len(active) != 2 {
		t.Fatalf("active after dream=%d: %+v", len(active), active)
	}
	if _, found := ptFind(active, "部署端口: 22"); !found {
		t.Fatalf("newer port missing: %+v", active)
	}
	if _, found := ptFind(active, "部署端口: 11"); found {
		t.Fatalf("older port still active: %+v", active)
	}
	merged, found := ptFind(active, nearNew.Text)
	if !found || merged.Strength != 2 {
		t.Fatalf("near duplicate not merged: %+v", active)
	}
	if m, err := load(ctx, s.db, port11.ID); err != nil || m.Archived != "superseded" {
		t.Fatalf("port11 archived=%q err=%v", m.Archived, err)
	}
	if m, err := load(ctx, s.db, nearOld.ID); err != nil || m.Archived != "duplicate" {
		t.Fatalf("nearOld archived=%q err=%v", m.Archived, err)
	}

	if err := s.rollback(ctx, actor, run1); err != nil {
		t.Fatalf("rollback: %v", err)
	}
	active = ptActive(t, ctx, s, actor)
	if len(active) != 4 {
		t.Fatalf("rollback active=%d: %+v", len(active), active)
	}
	for _, text := range []string{port11.Text, port22.Text, nearOld.Text, nearNew.Text} {
		if _, found := ptFind(active, text); !found {
			t.Fatalf("rollback lost %q: %+v", text, active)
		}
	}
	if n := ptCount(t, ctx, s, `SELECT count(*) FROM dream_runs WHERE id=? AND rolled_back=1`, run1); n != 1 {
		t.Fatalf("run1 not marked rolled back")
	}
	if err := s.rollback(ctx, actor, run1); !errors.Is(err, errDenied) {
		t.Fatalf("second rollback err=%v", err)
	}

	now = now.Add(2 * time.Minute)
	dream()
	run2 := ptLatestRun(t, ctx, s)
	if run2 == run1 {
		t.Fatal("second dream reused run id")
	}
	if _, err := s.Save(ctx, actor, Input{ID: nearNew.ID, Text: "构建缓存发布说明已人工编辑", Kind: "fact", Scope: "project"}); err != nil {
		t.Fatalf("edit after dream: %v", err)
	}
	if err := s.rollback(ctx, actor, run2); err == nil || !strings.Contains(err.Error(), "memory changed after dream") {
		t.Fatalf("rollback after edit err=%v", err)
	}
	if n := ptCount(t, ctx, s, `SELECT count(*) FROM dream_runs WHERE id=? AND rolled_back=0`, run2); n != 1 {
		t.Fatal("failed rollback marked the run")
	}
	if m, err := load(ctx, s.db, port11.ID); err != nil || m.Archived != "superseded" {
		t.Fatalf("failed rollback partially restored port11: %+v err=%v", m, err)
	}
	if m, err := load(ctx, s.db, nearOld.ID); err != nil || m.Archived != "duplicate" {
		t.Fatalf("failed rollback partially restored nearOld: %+v err=%v", m, err)
	}
	if m, err := load(ctx, s.db, nearNew.ID); err != nil || m.Text != "构建缓存发布说明已人工编辑" {
		t.Fatalf("edited memory changed: %+v err=%v", m, err)
	}
}

func TestPipelineIdleSchedule(t *testing.T) {
	ctx := context.Background()
	actor := ptActor(t)
	now := time.Date(2025, 1, 2, 10, 0, 0, 0, time.UTC)
	s := ptOpen(t, t.TempDir(), "")
	s.now = func() time.Time { return now }
	ptConfigure(t, ctx, s, Config{Extract: false, Dream: true, ExtractModel: "mock", Hourly: 32000, Daily: 180000, IdleMinutes: 30})

	if _, err := s.Save(ctx, actor, Input{Text: "部署端口: 11", Kind: "fact", Scope: "project"}); err != nil {
		t.Fatalf("save: %v", err)
	}
	if err := s.scheduleIdle(ctx); err != nil {
		t.Fatalf("schedule before cutoff: %v", err)
	}
	if n := ptCount(t, ctx, s, `SELECT count(*) FROM jobs WHERE kind='dream'`); n != 0 {
		t.Fatalf("idle scheduled too early: %d", n)
	}

	now = now.Add(31 * time.Minute)
	if err := s.scheduleIdle(ctx); err != nil {
		t.Fatalf("schedule idle: %v", err)
	}
	if err := s.scheduleIdle(ctx); err != nil {
		t.Fatalf("schedule idle duplicate: %v", err)
	}
	var payload, project, agent string
	if err := s.db.QueryRowContext(ctx, `SELECT payload,project,agent FROM jobs WHERE kind='dream' AND state='queued'`).Scan(&payload, &project, &agent); err != nil {
		t.Fatalf("idle job: %v", err)
	}
	if project != actor.Project || agent != "" || !strings.Contains(payload, `"reason":"idle"`) {
		t.Fatalf("unexpected idle job: project=%q agent=%q payload=%s", project, agent, payload)
	}
	if n := ptCount(t, ctx, s, `SELECT count(*) FROM jobs WHERE kind='dream' AND state='queued'`); n != 1 {
		t.Fatalf("queued idle jobs=%d", n)
	}

	if ok, err := s.step(ctx); err != nil || !ok {
		t.Fatalf("idle step: ok=%v err=%v", ok, err)
	}
	if n := ptCount(t, ctx, s, `SELECT count(*) FROM dream_runs WHERE reason='idle' AND scope='project' AND owner=?`, actor.Project); n != 1 {
		t.Fatalf("idle runs=%d", n)
	}
	if err := s.scheduleIdle(ctx); err != nil {
		t.Fatalf("schedule after dream: %v", err)
	}
	if n := ptCount(t, ctx, s, `SELECT count(*) FROM jobs WHERE kind='dream' AND state='queued'`); n != 0 {
		t.Fatalf("idle rescheduled unchanged memory: %d", n)
	}

	now = now.Add(31 * time.Minute)
	if err := s.scheduleIdle(ctx); err != nil {
		t.Fatalf("schedule unchanged: %v", err)
	}
	if n := ptCount(t, ctx, s, `SELECT count(*) FROM jobs WHERE kind='dream' AND state='queued'`); n != 0 {
		t.Fatalf("idle rescheduled without new writes: %d", n)
	}
	if _, err := s.Save(ctx, actor, Input{Text: "部署端口: 11", Kind: "fact", Scope: "project"}); err != nil {
		t.Fatalf("update memory: %v", err)
	}
	if err := s.scheduleIdle(ctx); err != nil {
		t.Fatalf("schedule fresh update: %v", err)
	}
	if n := ptCount(t, ctx, s, `SELECT count(*) FROM jobs WHERE kind='dream' AND state='queued'`); n != 0 {
		t.Fatalf("idle scheduled fresh update: %d", n)
	}
	now = now.Add(31 * time.Minute)
	if err := s.scheduleIdle(ctx); err != nil {
		t.Fatalf("schedule second idle: %v", err)
	}
	if n := ptCount(t, ctx, s, `SELECT count(*) FROM jobs WHERE kind='dream' AND state='queued'`); n != 1 {
		t.Fatalf("re-scheduled idle jobs=%d", n)
	}
}

func TestPipelineBudgetLockAndBackoff(t *testing.T) {
	t.Run("quota", func(t *testing.T) {
		ctx := context.Background()
		now := time.Date(2025, 1, 2, 10, 0, 0, 0, time.UTC)
		s := ptOpen(t, t.TempDir(), "")
		s.now = func() time.Time { return now }
		ptConfigure(t, ctx, s, Config{Extract: true, Dream: false, ExtractModel: "mock", Hourly: 100, Daily: 100, IdleMinutes: 30})

		var wg sync.WaitGroup
		errs := make(chan error, 2)
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs <- s.reserve(ctx, 60)
			}()
		}
		wg.Wait()
		close(errs)
		success, budget := 0, 0
		for err := range errs {
			switch {
			case err == nil:
				success++
			case errors.Is(err, errBudget):
				budget++
			default:
				t.Fatalf("reserve: %v", err)
			}
		}
		if success != 1 || budget != 1 {
			t.Fatalf("concurrent reserve success=%d budget=%d", success, budget)
		}
		u, err := usage(ctx, s.db, now)
		if err != nil || u.Hour != 60 || u.Day != 60 {
			t.Fatalf("usage after concurrent reserve=%+v err=%v", u, err)
		}
		if err := s.reserve(ctx, 40); err != nil {
			t.Fatalf("reserve to exact cap: %v", err)
		}
		if err := s.reserve(ctx, 1); !errors.Is(err, errBudget) {
			t.Fatalf("over-cap reserve err=%v", err)
		}
	})

	t.Run("lock", func(t *testing.T) {
		ctx := context.Background()
		actor := ptActor(t)
		now := time.Date(2025, 1, 2, 10, 15, 0, 0, time.UTC)
		calls := 0
		var mu sync.Mutex
		srv := ptMock(t, func(w http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			calls++
			mu.Unlock()
			ptChat(w, Analysis{Facts: []Fact{{Text: "部署端口: 11", Kind: "fact"}}})
		})
		s := ptOpen(t, t.TempDir(), srv.URL)
		s.now = func() time.Time { return now }
		ptConfigure(t, ctx, s, Config{Extract: true, Dream: false, ExtractModel: "mock", Hourly: 0, Daily: 1000, IdleMinutes: 30})
		if err := s.accept(ctx, "extract", actor, Event{TopicID: "topic-budget", TurnMessages: json.RawMessage(`[{"role":"user","content":"deploy port"}]`)}); err != nil {
			t.Fatalf("accept: %v", err)
		}
		ok, err := s.step(ctx)
		if !ok || !errors.Is(err, errBudget) {
			t.Fatalf("budget step: ok=%v err=%v", ok, err)
		}
		mu.Lock()
		gotCalls := calls
		mu.Unlock()
		if gotCalls != 0 {
			t.Fatalf("model called despite exhausted budget: %d", gotCalls)
		}
		state, attempts, due, payload := ptExtractJob(t, ctx, s)
		nextHour := time.Date(2025, 1, 2, 11, 0, 0, 0, time.UTC).UnixMilli()
		if state != "queued" || attempts != 0 || due != nextHour || payload == "" {
			t.Fatalf("budget lock state=%q attempts=%d due=%d payload=%q", state, attempts, due, payload)
		}
		if n := ptCount(t, ctx, s, `SELECT count(*) FROM budget`); n != 0 {
			t.Fatalf("failed reserve wrote %d budget rows", n)
		}

		ptConfigure(t, ctx, s, Config{Extract: true, Dream: false, ExtractModel: "mock", Hourly: 32000, Daily: 180000, IdleMinutes: 30})
		if ok, err = s.step(ctx); err != nil || ok {
			t.Fatalf("locked job ran before next hour: ok=%v err=%v", ok, err)
		}
		now = time.Date(2025, 1, 2, 11, 0, 0, 0, time.UTC)
		if ok, err = s.step(ctx); err != nil || !ok {
			t.Fatalf("step at next hour: ok=%v err=%v", ok, err)
		}
		mu.Lock()
		gotCalls = calls
		mu.Unlock()
		if gotCalls != 1 {
			t.Fatalf("model calls=%d", gotCalls)
		}
		if n := ptCount(t, ctx, s, `SELECT count(*) FROM jobs WHERE state='done' AND payload=''`); n != 1 {
			t.Fatalf("done jobs=%d", n)
		}
	})

	t.Run("backoff", func(t *testing.T) {
		ctx := context.Background()
		actor := ptActor(t)
		now := time.Date(2025, 1, 2, 10, 0, 0, 0, time.UTC)
		calls := 0
		var mu sync.Mutex
		srv := ptMock(t, func(w http.ResponseWriter, _ *http.Request) {
			mu.Lock()
			calls++
			mu.Unlock()
			http.Error(w, "boom", http.StatusInternalServerError)
		})
		s := ptOpen(t, t.TempDir(), srv.URL)
		s.now = func() time.Time { return now }
		ptConfigure(t, ctx, s, Config{Extract: true, Dream: false, ExtractModel: "mock", Hourly: 1000000, Daily: 1000000, IdleMinutes: 30})
		if err := s.accept(ctx, "extract", actor, Event{TopicID: "topic-retry", TurnMessages: json.RawMessage(`[{"role":"user","content":"retry me"}]`)}); err != nil {
			t.Fatalf("accept: %v", err)
		}
		for i := 0; i < 5; i++ {
			ok, err := s.step(ctx)
			if !ok || err == nil || errors.Is(err, errBudget) {
				t.Fatalf("attempt %d: ok=%v err=%v", i+1, ok, err)
			}
			state, attempts, due, payload := ptExtractJob(t, ctx, s)
			if attempts != i+1 {
				t.Fatalf("attempt %d recorded attempts=%d", i+1, attempts)
			}
			if i < 4 {
				wantDue := now.Add(time.Second << i).UnixMilli()
				if state != "queued" || due != wantDue || payload == "" {
					t.Fatalf("attempt %d state=%q due=%d want=%d payload=%q", i+1, state, due, wantDue, payload)
				}
				now = time.UnixMilli(due).UTC()
			} else if state != "failed" || payload != "" {
				t.Fatalf("final state=%q payload=%q", state, payload)
			}
		}
		mu.Lock()
		gotCalls := calls
		mu.Unlock()
		if gotCalls != 5 {
			t.Fatalf("model calls=%d", gotCalls)
		}
		u, err := usage(ctx, s.db, now)
		if err != nil || u.Hour <= 0 {
			t.Fatalf("failed attempts were not budgeted: %+v err=%v", u, err)
		}
		if ok, err := s.step(ctx); err != nil || ok {
			t.Fatalf("failed job selected again: ok=%v err=%v", ok, err)
		}
	})
}
