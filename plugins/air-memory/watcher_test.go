package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const wAirSchema = `
CREATE TABLE projects(id TEXT PRIMARY KEY, name TEXT NOT NULL, path TEXT NOT NULL UNIQUE, created_at TEXT NOT NULL);
CREATE TABLE topics(id TEXT PRIMARY KEY, title TEXT NOT NULL, lead_agent_id TEXT NOT NULL DEFAULT '',
 archived_at TEXT NOT NULL DEFAULT '', updated_at TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL DEFAULT '',
 status TEXT NOT NULL DEFAULT 'idle');
CREATE TABLE topic_projects(topic_id TEXT NOT NULL, project_id TEXT NOT NULL,
 position INTEGER NOT NULL DEFAULT 0, added_at TEXT NOT NULL, PRIMARY KEY(topic_id, project_id));
CREATE TABLE messages(
 id TEXT PRIMARY KEY, topic_id TEXT NOT NULL, seq INTEGER NOT NULL,
 channel TEXT NOT NULL DEFAULT 'public', sender_type TEXT NOT NULL,
 sender_name TEXT NOT NULL DEFAULT '', agent_id TEXT NOT NULL DEFAULT '',
 recipient_agent_id TEXT NOT NULL DEFAULT '', peer_topic_id TEXT NOT NULL DEFAULT '',
 peer_topic_title TEXT NOT NULL DEFAULT '', peer_direction TEXT NOT NULL DEFAULT '',
 content TEXT NOT NULL DEFAULT '', attachments_json TEXT NOT NULL DEFAULT '[]',
 thinking TEXT NOT NULL DEFAULT '', tool_events_json TEXT NOT NULL DEFAULT '[]',
 action_json TEXT NOT NULL DEFAULT '', decision_json TEXT NOT NULL DEFAULT '',
 approval_id TEXT NOT NULL DEFAULT '', work_ref_json TEXT NOT NULL DEFAULT '',
 work_refs_json TEXT NOT NULL DEFAULT '[]', event_meta_json TEXT NOT NULL DEFAULT '',
 schedule_meta_json TEXT NOT NULL DEFAULT '', routing_note TEXT NOT NULL DEFAULT '',
 ping_reason TEXT NOT NULL DEFAULT '', status TEXT NOT NULL,
 trigger_message_id TEXT NOT NULL DEFAULT '', hop_depth INTEGER NOT NULL DEFAULT 0,
 usage_json TEXT NOT NULL DEFAULT '', error_text TEXT NOT NULL DEFAULT '',
 created_at TEXT NOT NULL, UNIQUE(topic_id, seq)
);`

func wOpenAirWrite(t *testing.T, path string) *sql.DB {
	t.Helper()
	slash := filepath.ToSlash(path)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	u := url.URL{Scheme: "file", Path: slash, RawQuery: "_pragma=busy_timeout(2500)&_pragma=foreign_keys(1)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		t.Fatalf("open fake air: %v", err)
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		db.Close()
		t.Fatalf("air wal: %v", err)
	}
	if _, err = db.Exec(wAirSchema); err != nil {
		db.Close()
		t.Fatalf("air schema: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

type wAir struct {
	t    *testing.T
	path string
	db   *sql.DB
}

func newWAir(t *testing.T) *wAir {
	t.Helper()
	// Space and '#' exercise URL escaping in the read-only DSN.
	path := filepath.Join(t.TempDir(), "air data #1.db")
	return &wAir{t: t, path: path, db: wOpenAirWrite(t, path)}
}

func (a *wAir) project(id, path string) {
	a.t.Helper()
	if _, err := a.db.Exec(`INSERT INTO projects(id,name,path,created_at) VALUES(?,?,?,?)`,
		id, id, path, "2025-01-01T00:00:00Z"); err != nil {
		a.t.Fatalf("air project: %v", err)
	}
}

func (a *wAir) topic(id, lead, archived string) {
	a.t.Helper()
	if _, err := a.db.Exec(`INSERT INTO topics(id,title,lead_agent_id,archived_at,updated_at,created_at)
 VALUES(?,?,?,?,?,?)`, id, id, lead, archived, "2025-01-01T00:00:00Z", "2025-01-01T00:00:00Z"); err != nil {
		a.t.Fatalf("air topic: %v", err)
	}
}

func (a *wAir) link(topic, project string, pos int) {
	a.t.Helper()
	if _, err := a.db.Exec(`INSERT INTO topic_projects(topic_id,project_id,position,added_at) VALUES(?,?,?,?)`,
		topic, project, pos, "2025-01-01T00:00:00Z"); err != nil {
		a.t.Fatalf("air link: %v", err)
	}
}

func (a *wAir) archive(topic, at string) {
	a.t.Helper()
	if _, err := a.db.Exec(`UPDATE topics SET archived_at=?,updated_at=? WHERE id=?`, at, at, topic); err != nil {
		a.t.Fatalf("air archive: %v", err)
	}
}

type wMsgSpec struct {
	Rowid                                 int64
	ID, TopicID                           string
	Seq                                   int
	Channel, SenderType, AgentID, Content string
	Status, Trigger, Recipient, PeerTopic string
	PeerDir, Thinking, Tools              string
}

func (a *wAir) msg(m wMsgSpec) {
	a.t.Helper()
	if m.Channel == "" {
		m.Channel = "public"
	}
	if m.Status == "" {
		m.Status = "complete"
	}
	if m.Seq == 0 {
		var maxSeq int
		_ = a.db.QueryRow(`SELECT COALESCE(MAX(seq),0) FROM messages WHERE topic_id=?`, m.TopicID).Scan(&maxSeq)
		m.Seq = maxSeq + 1
	}
	const cols = `id,topic_id,seq,channel,sender_type,agent_id,recipient_agent_id,
 peer_topic_id,peer_direction,content,thinking,tool_events_json,status,trigger_message_id,created_at`
	args := []any{m.ID, m.TopicID, m.Seq, m.Channel, m.SenderType, m.AgentID, m.Recipient,
		m.PeerTopic, m.PeerDir, m.Content, m.Thinking, m.Tools, m.Status, m.Trigger, "2025-01-01T00:00:00Z"}
	var err error
	if m.Rowid > 0 {
		_, err = a.db.Exec(`INSERT INTO messages(rowid,`+cols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			append([]any{m.Rowid}, args...)...)
	} else {
		_, err = a.db.Exec(`INSERT INTO messages(`+cols+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, args...)
	}
	if err != nil {
		a.t.Fatalf("air msg %s: %v", m.ID, err)
	}
}

func (a *wAir) user(id, topic string, seq int, content string) {
	a.t.Helper()
	a.msg(wMsgSpec{ID: id, TopicID: topic, Seq: seq, SenderType: "user", Content: content})
}

func (a *wAir) agent(id, topic string, seq int, agentID, trigger, content string) {
	a.t.Helper()
	a.msg(wMsgSpec{ID: id, TopicID: topic, Seq: seq, SenderType: "agent", AgentID: agentID,
		Trigger: trigger, Content: content})
}

func (a *wAir) setStatus(id, status string) {
	a.t.Helper()
	if _, err := a.db.Exec(`UPDATE messages SET status=? WHERE id=?`, status, id); err != nil {
		a.t.Fatalf("air status: %v", err)
	}
}

func (a *wAir) setContentStatus(id, content, status string) {
	a.t.Helper()
	if _, err := a.db.Exec(`UPDATE messages SET content=?,status=? WHERE id=?`, content, status, id); err != nil {
		a.t.Fatalf("air content: %v", err)
	}
}

func (a *wAir) maxRowid() int64 {
	a.t.Helper()
	var n int64
	if err := a.db.QueryRow(`SELECT COALESCE(MAX(rowid),0) FROM messages`).Scan(&n); err != nil {
		a.t.Fatalf("air max rowid: %v", err)
	}
	return n
}

func wOpenStoreDir(t *testing.T, dir string, model *Model) *Store {
	t.Helper()
	if model == nil {
		model = &Model{}
	}
	s, err := openStore(dir, model)
	if err != nil {
		t.Fatalf("openStore: %v", err)
	}
	t.Cleanup(func() { _ = s.db.Close() })
	return s
}

func wStore(t *testing.T, airPath string) *Store {
	t.Helper()
	s := wOpenStoreDir(t, t.TempDir(), &Model{})
	s.airPath = airPath
	return s
}

func wConfig() Config {
	return Config{Extract: true, Dream: true, ExtractModel: "mock", Hourly: 1000000, Daily: 1000000, IdleMinutes: 30}
}

func wConfigure(t *testing.T, ctx context.Context, s *Store, c Config) {
	t.Helper()
	if err := s.setConfig(ctx, c); err != nil {
		t.Fatalf("setConfig: %v", err)
	}
}

func wCount(t *testing.T, s *Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("count query: %v", err)
	}
	return n
}

type wJob struct {
	ID, Kind, Agent, Project, State, Payload string
}

func wJobs(t *testing.T, s *Store) []wJob {
	t.Helper()
	rows, err := s.db.Query(`SELECT id,kind,agent,project,state,payload FROM jobs ORDER BY rowid`)
	if err != nil {
		t.Fatalf("jobs query: %v", err)
	}
	defer rows.Close()
	var out []wJob
	for rows.Next() {
		var j wJob
		if err := rows.Scan(&j.ID, &j.Kind, &j.Agent, &j.Project, &j.State, &j.Payload); err != nil {
			t.Fatalf("jobs scan: %v", err)
		}
		out = append(out, j)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("jobs rows: %v", err)
	}
	return out
}

func wDecodeEvent(t *testing.T, payload string) Event {
	t.Helper()
	var ev Event
	if err := json.Unmarshal([]byte(payload), &ev); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	return ev
}

func wTurns(t *testing.T, ev Event) []watchTurn {
	t.Helper()
	var turns []watchTurn
	if err := json.Unmarshal(ev.TurnMessages, &turns); err != nil {
		t.Fatalf("decode turns: %v", err)
	}
	return turns
}

func wJobPayloadContains(t *testing.T, jobs []wJob, text string) bool {
	t.Helper()
	for _, j := range jobs {
		if strings.Contains(j.Payload, text) {
			return true
		}
	}
	return false
}

func TestWatchBaselineBackfillAndArchive(t *testing.T) {
	ctx := context.Background()
	t.Run("default", func(t *testing.T) {
		air := newWAir(t)
		proj := filepath.Join(t.TempDir(), "Project One")
		air.project("p1", proj)
		air.topic("t1", "lead-a", "")
		air.topic("t-old", "lead-a", "2025-01-01T00:00:00Z")
		air.link("t1", "p1", 0)
		air.link("t-old", "p1", 0)
		air.user("u-old", "t1", 1, "I prefer baseline old.")
		air.agent("a-old", "t1", 2, "agent-old", "u-old", "Baseline reply.")
		air.user("u-stream", "t1", 3, "I prefer tracked streaming.")
		air.msg(wMsgSpec{ID: "a-stream", TopicID: "t1", Seq: 4, SenderType: "agent",
			AgentID: "agent-a", Content: "partial stream", Status: "streaming", Trigger: "u-stream"})
		maxRow := air.maxRowid()

		s := wStore(t, air.path)
		now := time.Date(2025, 1, 2, 10, 0, 0, 0, time.UTC)
		s.now = func() time.Time { return now }
		wConfigure(t, ctx, s, wConfig())
		if err := s.collectAir(ctx); err != nil {
			t.Fatalf("initial collect: %v", err)
		}
		if jobs := wJobs(t, s); len(jobs) != 0 {
			t.Fatalf("baseline exported work: %+v", jobs)
		}
		if n := wCount(t, s, `SELECT count(*) FROM watch_state WHERE key='initialized' AND value='1'`); n != 1 {
			t.Fatal("watcher not initialized")
		}
		var cur, curID string
		_ = s.db.QueryRow(`SELECT value FROM watch_state WHERE key='cursor_rowid'`).Scan(&cur)
		_ = s.db.QueryRow(`SELECT value FROM watch_state WHERE key='cursor_id'`).Scan(&curID)
		if cur != strconv.FormatInt(maxRow, 10) || curID == "" {
			t.Fatalf("cursor=%q id=%q want row %d", cur, curID, maxRow)
		}
		if curID == "a-stream" || curID == "u-stream" {
			t.Fatalf("cursor stored raw message id: %q", curID)
		}
		if n := wCount(t, s, `SELECT count(*) FROM watch_messages WHERE id='a-stream' AND state='pending'`); n != 1 {
			t.Fatal("streaming baseline row not tracked")
		}
		if n := wCount(t, s, `SELECT count(*) FROM watch_messages WHERE id='u-old'`); n != 0 {
			t.Fatal("completed baseline message was tracked")
		}
		if n := wCount(t, s, `SELECT count(*) FROM watch_topics WHERE topic_id='t-old'`); n != 1 {
			t.Fatal("archived baseline not recorded")
		}
		if n := wCount(t, s, `SELECT count(*) FROM jobs WHERE kind='dream'`); n != 0 {
			t.Fatal("baseline archive queued a dream")
		}

		air.setContentStatus("a-stream", "final stream", "complete")
		if err := s.collectAir(ctx); err != nil {
			t.Fatalf("pending collect: %v", err)
		}
		jobs := wJobs(t, s)
		if len(jobs) != 1 || jobs[0].Kind != "extract" || jobs[0].Agent != "agent-a" ||
			jobs[0].Project != projectKey(proj) {
			t.Fatalf("streaming completion job: %+v", jobs)
		}
		ev := wDecodeEvent(t, jobs[0].Payload)
		if ev.TopicID != "t1" {
			t.Fatalf("event topic=%q", ev.TopicID)
		}
		turns := wTurns(t, ev)
		if len(turns) != 2 || turns[0].Role != "user" || turns[0].Content != "I prefer tracked streaming." ||
			turns[1].Role != "assistant" || turns[1].Content != "final stream" {
			t.Fatalf("turns=%+v", turns)
		}
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		if n := len(wJobs(t, s)); n != 1 {
			t.Fatalf("duplicate collect jobs=%d", n)
		}

		// Archive change with no new messages still queues one dream.
		air.archive("t1", "2025-01-02T10:05:00Z")
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		jobs = wJobs(t, s)
		if len(jobs) != 2 || jobs[1].Kind != "dream" || jobs[1].Project != projectKey(proj) {
			t.Fatalf("archive dream jobs: %+v", jobs)
		}
		if dev := wDecodeEvent(t, jobs[1].Payload); dev.Reason != "archived" || dev.TopicID != "t1" {
			t.Fatalf("archive dream payload: %+v", dev)
		}
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		if n := len(wJobs(t, s)); n != 2 {
			t.Fatalf("archive dream duplicated: %d", n)
		}
	})

	t.Run("backfill", func(t *testing.T) {
		t.Setenv("AIR_MEMORY_BACKFILL", "1")
		air := newWAir(t)
		proj := filepath.Join(t.TempDir(), "Backfill Project")
		air.project("p1", proj)
		air.topic("t1", "lead-a", "")
		air.topic("t2", "lead-a", "")
		air.topic("t-old", "lead-a", "2025-01-01T00:00:00Z")
		air.link("t1", "p1", 0)
		air.link("t2", "p1", 0)
		air.link("t-old", "p1", 0)
		air.user("u1", "t1", 1, "I prefer backfill one.")
		air.agent("r1", "t1", 2, "agent-a", "u1", "Backfill reply.")
		air.user("u2", "t2", 1, "I prefer backfill two.")
		s := wStore(t, air.path)
		wConfigure(t, ctx, s, wConfig())
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		jobs := wJobs(t, s)
		if len(jobs) != 2 {
			t.Fatalf("backfill jobs=%d: %+v", len(jobs), jobs)
		}
		if n := wCount(t, s, `SELECT count(*) FROM jobs WHERE kind='dream'`); n != 0 {
			t.Fatalf("baseline archived dream during backfill: %d", n)
		}
		for _, j := range jobs {
			if j.Kind != "extract" || j.Project != projectKey(proj) {
				t.Fatalf("backfill job %+v", j)
			}
			ev := wDecodeEvent(t, j.Payload)
			turns := wTurns(t, ev)
			if ev.TopicID == "t1" && (len(turns) != 2 || turns[1].Content != "Backfill reply.") {
				t.Fatalf("grouped backfill turns=%+v", turns)
			}
			if ev.TopicID == "t2" && (len(turns) != 1 || turns[0].Content != "I prefer backfill two.") {
				t.Fatalf("standalone backfill turns=%+v", turns)
			}
		}
		air.archive("t2", "2025-02-01T00:00:00Z")
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		if n := wCount(t, s, `SELECT count(*) FROM jobs WHERE kind='dream'`); n != 1 {
			t.Fatalf("changed archive dream path failed: %d", n)
		}
	})
}

func TestWatchStreamingRepliesRestartAndBoundary(t *testing.T) {
	ctx := context.Background()
	air := newWAir(t)
	proj := filepath.Join(t.TempDir(), "Stream Project")
	air.project("p1", proj)
	air.topic("t1", "lead-a", "")
	air.topic("t2", "lead-a", "")
	air.link("t1", "p1", 0)
	air.link("t2", "p1", 0)

	dir := t.TempDir()
	s := wOpenStoreDir(t, dir, &Model{})
	s.airPath = air.path
	now := time.Date(2025, 1, 3, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	wConfigure(t, ctx, s, wConfig())
	if err := s.collectAir(ctx); err != nil {
		t.Fatalf("init collect: %v", err)
	}

	air.user("u1", "t1", 1, "I prefer dark mode.")
	air.agent("r1", "t1", 2, "agent-a", "u1", "Reply one.")
	air.agent("r2", "t1", 3, "agent-a", "u1", "Reply two.")
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	jobs := wJobs(t, s)
	if len(jobs) != 1 || jobs[0].Agent != "agent-a" || jobs[0].Project != projectKey(proj) {
		t.Fatalf("multi reply job: %+v", jobs)
	}
	turns := wTurns(t, wDecodeEvent(t, jobs[0].Payload))
	if len(turns) != 3 || turns[0].Content != "I prefer dark mode." ||
		turns[1].Content != "Reply one." || turns[2].Content != "Reply two." {
		t.Fatalf("multi reply turns=%+v", turns)
	}
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(wJobs(t, s)); n != 1 {
		t.Fatalf("duplicate scan jobs=%d", n)
	}

	air.agent("rb", "t1", 4, "agent-b", "u1", "Reply from b.")
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	jobs = wJobs(t, s)
	if len(jobs) != 2 || jobs[1].Agent != "agent-b" {
		t.Fatalf("second member job: %+v", jobs)
	}
	turns = wTurns(t, wDecodeEvent(t, jobs[1].Payload))
	if len(turns) != 2 || turns[1].Content != "Reply from b." || strings.Contains(jobs[1].Payload, "Reply one.") {
		t.Fatalf("second member turns=%+v payload=%s", turns, jobs[1].Payload)
	}

	// Streaming row inserted before later completed rows; completion arrives
	// after the cursor has moved past its rowid.
	air.user("u2", "t1", 5, "I prefer streamed later.")
	air.msg(wMsgSpec{ID: "rstream", TopicID: "t1", Seq: 6, SenderType: "agent",
		AgentID: "agent-a", Content: "partial", Status: "streaming", Trigger: "u2"})
	air.user("u3", "t1", 7, "I prefer later row.")
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	jobs = wJobs(t, s)
	if len(jobs) != 3 || !strings.Contains(jobs[2].Payload, "I prefer later row.") {
		t.Fatalf("later row job: %+v", jobs)
	}
	if n := wCount(t, s, `SELECT count(*) FROM watch_messages WHERE id='rstream' AND state='pending'`); n != 1 {
		t.Fatal("streaming row not pending")
	}
	air.setContentStatus("rstream", "final streamed reply", "complete")
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	jobs = wJobs(t, s)
	if len(jobs) != 4 || !strings.Contains(jobs[3].Payload, "I prefer streamed later.") ||
		!strings.Contains(jobs[3].Payload, "final streamed reply") {
		t.Fatalf("streaming completion job: %+v", jobs)
	}
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(wJobs(t, s)); n != 4 {
		t.Fatalf("streaming completion duplicate jobs=%d", n)
	}

	// Restart keeps cursor and avoids reprocessing old messages.
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	s2 := wOpenStoreDir(t, dir, &Model{})
	s2.airPath = air.path
	s2.now = func() time.Time { return now }
	if err := s2.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(wJobs(t, s2)); n != 4 {
		t.Fatalf("restart reprocessed old rows: %d", n)
	}
	air.user("u4", "t1", 8, "I prefer after restart.")
	air.agent("r4", "t1", 9, "agent-a", "u4", "Restart reply.")
	if err := s2.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	jobs = wJobs(t, s2)
	if len(jobs) != 5 || !strings.Contains(jobs[4].Payload, "Restart reply.") {
		t.Fatalf("restart new job: %+v", jobs)
	}

	// Simulate rowid boundary reuse: delete the highest row and reuse its rowid.
	h := air.maxRowid()
	if _, err := air.db.Exec(`DELETE FROM messages WHERE rowid=?`, h); err != nil {
		t.Fatal(err)
	}
	air.msg(wMsgSpec{Rowid: h, ID: "u-reuse", TopicID: "t2", Seq: 1, SenderType: "user",
		Content: "I prefer reused row."})
	if err := s2.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	jobs = wJobs(t, s2)
	if len(jobs) != 6 || !strings.Contains(jobs[5].Payload, "I prefer reused row.") {
		t.Fatalf("boundary reuse job: %+v", jobs)
	}
	if wCount(t, s2, `SELECT count(*) FROM jobs WHERE payload LIKE '%Reply one.%' AND kind='extract'`) != 1 {
		t.Fatal("boundary reset duplicated old extraction")
	}
	var curID string
	_ = s2.db.QueryRow(`SELECT value FROM watch_state WHERE key='cursor_id'`).Scan(&curID)
	if curID != watchCursorID("u-reuse") {
		t.Fatalf("cursor boundary=%q", curID)
	}
}

func TestWatchBatchIncrementalNoMaxSkip(t *testing.T) {
	ctx := context.Background()
	air := newWAir(t)
	proj := filepath.Join(t.TempDir(), "Batch Project")
	air.project("p1", proj)
	air.topic("t1", "lead-a", "")
	air.link("t1", "p1", 0)
	s := wStore(t, air.path)
	wConfigure(t, ctx, s, wConfig())
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= watchBatchLimit+5; i++ {
		air.user("u-"+strconv.Itoa(i), "t1", i, "I prefer batch item "+strconv.Itoa(i)+".")
	}
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	if n := wCount(t, s, `SELECT count(*) FROM jobs WHERE kind='extract'`); n != watchBatchLimit {
		t.Fatalf("first batch jobs=%d", n)
	}
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	jobs := wJobs(t, s)
	if len(jobs) != watchBatchLimit+5 {
		t.Fatalf("total batch jobs=%d", len(jobs))
	}
	if !wJobPayloadContains(t, jobs, "batch item "+strconv.Itoa(watchBatchLimit+5)+".") {
		t.Fatal("last incremental message missed")
	}
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(wJobs(t, s)); n != watchBatchLimit+5 {
		t.Fatalf("batch rescanned: %d", n)
	}
}

func TestWatchArchiveDreamAfterExtractionWithMockLLM(t *testing.T) {
	t.Setenv("AIR_MEMORY_BACKFILL", "1")
	ctx := context.Background()
	var mu sync.Mutex
	var bodies []string
	srv := ptMock(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		mu.Unlock()
		ptChat(w, Analysis{
			Summary: "用户偏好绿茶",
			Facts:   []Fact{{Text: "用户偏好绿茶", Kind: "preference", Tags: []string{"drink"}}},
		})
	})
	air := newWAir(t)
	proj := filepath.Join(t.TempDir(), "Dream Project")
	air.project("p1", proj)
	air.topic("t1", "lead-a", "")
	air.link("t1", "p1", 0)
	air.msg(wMsgSpec{ID: "u1", TopicID: "t1", Seq: 1, SenderType: "user",
		Content: "I prefer green tea."})
	air.msg(wMsgSpec{ID: "r1", TopicID: "t1", Seq: 2, SenderType: "agent", AgentID: "agent-a",
		Trigger: "u1", Content: "Green tea noted.", Thinking: "THINK_SENTINEL",
		Tools: "TOOL_SENTINEL"})
	s := wOpenStoreDir(t, t.TempDir(), &Model{BaseURL: srv.URL})
	s.airPath = air.path
	now := time.Date(2025, 1, 4, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	wConfigure(t, ctx, s, wConfig())
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	air.archive("t1", "2025-01-04T10:02:00Z")
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	jobs := wJobs(t, s)
	if len(jobs) != 2 || jobs[0].Kind != "extract" || jobs[1].Kind != "dream" {
		t.Fatalf("extract then archive dream jobs: %+v", jobs)
	}
	if dev := wDecodeEvent(t, jobs[1].Payload); dev.Reason != "archived" || dev.TopicID != "t1" {
		t.Fatalf("archive payload: %+v", dev)
	}
	if ok, err := s.step(ctx); err != nil || !ok {
		t.Fatalf("extract step ok=%v err=%v", ok, err)
	}
	mu.Lock()
	if len(bodies) != 1 {
		mu.Unlock()
		t.Fatalf("mock calls=%d", len(bodies))
	}
	body := bodies[0]
	mu.Unlock()
	if !strings.Contains(body, "I prefer green tea.") || !strings.Contains(body, "Green tea noted.") ||
		strings.Contains(body, "THINK_SENTINEL") || strings.Contains(body, "TOOL_SENTINEL") {
		t.Fatalf("mock input leaked unexpected fields: %s", body)
	}
	actor, err := normalize(Actor{Agent: "agent-a", Project: proj})
	if err != nil {
		t.Fatal(err)
	}
	ms, err := s.Search(ctx, actor, Query{Query: "绿茶", Limit: 10})
	if err != nil || len(ms) == 0 {
		t.Fatalf("mock memory=%+v err=%v", ms, err)
	}
	foundFact := false
	for _, m := range ms {
		if m.Text == "用户偏好绿茶" && m.Kind == "preference" && m.Scope == "project" &&
			m.Owner == projectKey(proj) && m.Topic == "t1" && m.Source == "turn.after" {
			foundFact = true
		}
	}
	if !foundFact {
		t.Fatalf("mock preference memory missing: %+v", ms)
	}
	if ok, err := s.step(ctx); err != nil || !ok {
		t.Fatalf("dream step ok=%v err=%v", ok, err)
	}
	if n := wCount(t, s, `SELECT count(*) FROM dream_runs WHERE reason='archived' AND scope='project' AND owner=?`, projectKey(proj)); n != 1 {
		t.Fatalf("archived dream runs=%d", n)
	}
	mu.Lock()
	calls := len(bodies)
	mu.Unlock()
	if calls != 1 {
		t.Fatalf("local dream called mock: %d", calls)
	}
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	if n := len(wJobs(t, s)); n != 2 {
		t.Fatalf("archive dream duplicated: %d", n)
	}
}

func TestWatchArchiveDreamWaitsForExtractRetries(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	calls := map[string]int{}
	srv := ptMock(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body := string(b)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.Contains(body, "flaky extraction"):
			calls["flaky"]++
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		case strings.Contains(body, "unrelated project"):
			calls["unrelated"]++
			ptChat(w, Analysis{Facts: []Fact{{Text: "unrelated project preference", Kind: "preference"}}})
		default:
			http.Error(w, "unexpected request", http.StatusInternalServerError)
		}
	})
	air := newWAir(t)
	proj := filepath.Join(t.TempDir(), "Retry Project")
	other := filepath.Join(t.TempDir(), "Other Project")
	air.project("p1", proj)
	air.project("p2", other)
	air.topic("t1", "lead-a", "")
	air.topic("t2", "lead-a", "")
	air.link("t1", "p1", 0)
	air.link("t2", "p2", 0)
	s := wOpenStoreDir(t, t.TempDir(), &Model{BaseURL: srv.URL})
	s.airPath = air.path
	now := time.Date(2025, 1, 7, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	wConfigure(t, ctx, s, wConfig())
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	air.user("u1", "t1", 1, "I prefer flaky extraction.")
	air.agent("r1", "t1", 2, "agent-a", "u1", "Flaky reply.")
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	air.archive("t1", "2025-01-07T10:01:00Z")
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	jobs := wJobs(t, s)
	if len(jobs) != 2 || jobs[0].Kind != "extract" || jobs[1].Kind != "dream" {
		t.Fatalf("extract then archive dream jobs: %+v", jobs)
	}

	if ok, err := s.step(ctx); !ok || err == nil {
		t.Fatalf("first retry step: ok=%v err=%v", ok, err)
	}
	if n := wCount(t, s, `SELECT count(*) FROM jobs WHERE kind='extract' AND state='queued' AND attempts=1`); n != 1 {
		t.Fatalf("extract backoff state missing: %d", n)
	}
	if n := wCount(t, s, `SELECT count(*) FROM jobs WHERE kind='dream' AND state='queued' AND attempts=0 AND payload<>''`); n != 1 {
		t.Fatalf("dream consumed during extract backoff: %d", n)
	}
	if n := wCount(t, s, `SELECT count(*) FROM dream_runs WHERE reason='archived'`); n != 0 {
		t.Fatal("archive dream ran before extract retry")
	}
	// The dream is due now but must not be selected while the extract is backing off.
	if ok, err := s.step(ctx); err != nil || ok {
		t.Fatalf("blocked dream selected: ok=%v err=%v", ok, err)
	}

	air.user("u-other", "t2", 1, "I prefer unrelated project.")
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.step(ctx); err != nil || !ok {
		t.Fatalf("unrelated project step: ok=%v err=%v", ok, err)
	}
	if n := wCount(t, s, `SELECT count(*) FROM jobs WHERE kind='extract' AND project=? AND state='done'`, projectKey(other)); n != 1 {
		t.Fatalf("unrelated project extract not completed: %d", n)
	}
	if n := wCount(t, s, `SELECT count(*) FROM dream_runs WHERE reason='archived'`); n != 0 {
		t.Fatal("archive dream ran while unrelated project worked")
	}

	for retry := 2; retry <= 5; retry++ {
		var due int64
		if err := s.db.QueryRow(`SELECT due FROM jobs WHERE kind='extract' AND project=? AND state='queued'`,
			projectKey(proj)).Scan(&due); err != nil {
			t.Fatalf("retry %d due: %v", retry, err)
		}
		now = time.UnixMilli(due).UTC()
		if ok, err := s.step(ctx); !ok || err == nil {
			t.Fatalf("retry %d step: ok=%v err=%v", retry, ok, err)
		}
		if n := wCount(t, s, `SELECT count(*) FROM dream_runs WHERE reason='archived'`); n != 0 {
			t.Fatalf("archive dream ran before retry %d finished", retry)
		}
	}
	mu.Lock()
	flaky, unrelated := calls["flaky"], calls["unrelated"]
	mu.Unlock()
	if flaky != 5 || unrelated != 1 {
		t.Fatalf("model calls flaky=%d unrelated=%d", flaky, unrelated)
	}
	if ok, err := s.step(ctx); err != nil || !ok {
		t.Fatalf("dream after terminal failure: ok=%v err=%v", ok, err)
	}
	if n := wCount(t, s, `SELECT count(*) FROM dream_runs WHERE reason='archived' AND scope='project' AND owner=?`,
		projectKey(proj)); n != 1 {
		t.Fatalf("archive dream runs after terminal failure=%d", n)
	}
}

func TestWatchArchiveDreamBatchStreamOrdering(t *testing.T) {
	ctx := context.Background()
	air := newWAir(t)
	proj := filepath.Join(t.TempDir(), "Batch Stream Project")
	air.project("p1", proj)
	air.topic("t1", "lead-a", "")
	air.link("t1", "p1", 0)
	s := wStore(t, air.path)
	now := time.Date(2025, 1, 8, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	wConfigure(t, ctx, s, wConfig())
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	air.user("u1", "t1", 1, "I prefer batch stream.")
	for i := 2; i <= watchBatchLimit; i++ {
		air.agent("r"+strconv.Itoa(i), "t1", i, "agent-a", "u1", "Repeated reply "+strconv.Itoa(i)+".")
	}
	air.msg(wMsgSpec{ID: "stream-final", TopicID: "t1", Seq: watchBatchLimit + 1,
		SenderType: "agent", AgentID: "agent-a", Trigger: "u1", Content: "partial final", Status: "streaming"})
	air.archive("t1", "2025-01-08T10:05:00Z")

	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	if n := wCount(t, s, `SELECT count(*) FROM jobs WHERE kind='extract'`); n != 1 {
		t.Fatalf("first full batch extracts=%d", n)
	}
	if n := wCount(t, s, `SELECT count(*) FROM jobs WHERE kind='dream'`); n != 0 {
		t.Fatalf("archive dream queued before unread batch rows drained: %d", n)
	}
	var cursor string
	if err := s.db.QueryRow(`SELECT value FROM watch_state WHERE key='cursor_rowid'`).Scan(&cursor); err != nil ||
		cursor != strconv.Itoa(watchBatchLimit) {
		t.Fatalf("cursor after full batch=%q err=%v", cursor, err)
	}
	if n := wCount(t, s, `SELECT count(*) FROM watch_topics WHERE topic_id='t1'`); n != 0 {
		t.Fatal("archive marked seen while batch rows remain")
	}

	// The second collection sees a still-streaming final reply for the same topic.
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	if n := wCount(t, s, `SELECT count(*) FROM jobs WHERE kind='dream'`); n != 0 {
		t.Fatalf("archive dream queued with streaming reply pending: %d", n)
	}
	if n := wCount(t, s, `SELECT count(*) FROM watch_messages WHERE id='stream-final' AND state='pending'`); n != 1 {
		t.Fatal("streaming final reply not pending")
	}
	if n := wCount(t, s, `SELECT count(*) FROM watch_topics WHERE topic_id='t1'`); n != 0 {
		t.Fatal("archive marked seen while stream pending")
	}

	air.setContentStatus("stream-final", "final streamed reply", "complete")
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	jobs := wJobs(t, s)
	if len(jobs) != 3 || jobs[0].Kind != "extract" || jobs[1].Kind != "extract" || jobs[2].Kind != "dream" {
		t.Fatalf("batch stream jobs ordering: %+v", jobs)
	}
	if ev := wDecodeEvent(t, jobs[1].Payload); ev.TopicID != "t1" ||
		!strings.Contains(string(ev.TurnMessages), "final streamed reply") {
		t.Fatalf("stream completion extract payload: %+v", ev)
	}
	if ev := wDecodeEvent(t, jobs[2].Payload); ev.Reason != "archived" || ev.TopicID != "t1" {
		t.Fatalf("archive dream payload: %+v", ev)
	}
	if ok, err := s.step(ctx); err != nil || !ok {
		t.Fatalf("first extract step: ok=%v err=%v", ok, err)
	}
	if n := wCount(t, s, `SELECT count(*) FROM dream_runs WHERE reason='archived'`); n != 0 {
		t.Fatal("archive dream ran with earlier batch extract pending")
	}
	if ok, err := s.step(ctx); err != nil || !ok {
		t.Fatalf("second extract step: ok=%v err=%v", ok, err)
	}
	if n := wCount(t, s, `SELECT count(*) FROM dream_runs WHERE reason='archived'`); n != 0 {
		t.Fatal("archive dream ran before stream extract finished")
	}
	if ok, err := s.step(ctx); err != nil || !ok {
		t.Fatalf("archive dream step: ok=%v err=%v", ok, err)
	}
	if n := wCount(t, s, `SELECT count(*) FROM dream_runs WHERE reason='archived' AND scope='project' AND owner=?`,
		projectKey(proj)); n != 1 {
		t.Fatalf("archive dream runs after batch stream=%d", n)
	}
}

func TestWatchArchiveDreamWaitsForBudgetBackoff(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	calls := 0
	srv := ptMock(t, func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		calls++
		mu.Unlock()
		ptChat(w, Analysis{Facts: []Fact{{Text: "budget preference", Kind: "preference"}}})
	})
	air := newWAir(t)
	proj := filepath.Join(t.TempDir(), "Budget Project")
	air.project("p1", proj)
	air.topic("t1", "lead-a", "")
	air.link("t1", "p1", 0)
	s := wOpenStoreDir(t, t.TempDir(), &Model{BaseURL: srv.URL})
	s.airPath = air.path
	now := time.Date(2025, 1, 10, 10, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	c := wConfig()
	c.Hourly = 0
	wConfigure(t, ctx, s, c)
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	air.user("u1", "t1", 1, "I prefer budgeted extraction.")
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	air.archive("t1", "2025-01-10T10:01:00Z")
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.step(ctx); !ok || !errors.Is(err, errBudget) {
		t.Fatalf("budget step: ok=%v err=%v", ok, err)
	}
	countCalls := func() int {
		mu.Lock()
		defer mu.Unlock()
		return calls
	}
	if countCalls() != 0 {
		t.Fatalf("model called under zero budget: %d", countCalls())
	}
	if n := wCount(t, s, `SELECT count(*) FROM jobs WHERE kind='extract' AND state='queued' AND attempts=0`); n != 1 {
		t.Fatalf("budget-deferred extract state=%d", n)
	}
	if n := wCount(t, s, `SELECT count(*) FROM dream_runs WHERE reason='archived'`); n != 0 {
		t.Fatal("archive dream ran before budget-deferred extract")
	}
	if ok, err := s.step(ctx); err != nil || ok {
		t.Fatalf("blocked dream selected under budget backoff: ok=%v err=%v", ok, err)
	}
	now = time.Date(2025, 1, 10, 11, 0, 0, 0, time.UTC)
	c.Hourly = 1000000
	wConfigure(t, ctx, s, c)
	if ok, err := s.step(ctx); err != nil || !ok {
		t.Fatalf("post-budget extract step: ok=%v err=%v", ok, err)
	}
	if countCalls() != 1 {
		t.Fatalf("model calls after budget restored=%d", countCalls())
	}
	if n := wCount(t, s, `SELECT count(*) FROM dream_runs WHERE reason='archived'`); n != 0 {
		t.Fatal("archive dream ran in the same step as extract")
	}
	if ok, err := s.step(ctx); err != nil || !ok {
		t.Fatalf("post-budget dream step: ok=%v err=%v", ok, err)
	}
	if n := wCount(t, s, `SELECT count(*) FROM dream_runs WHERE reason='archived' AND scope='project' AND owner=?`,
		projectKey(proj)); n != 1 {
		t.Fatalf("archive dream runs after budget restored=%d", n)
	}
}

func TestWatchArchiveDreamNotBlockedByCancelOrRevoke(t *testing.T) {
	ctx := context.Background()
	t.Run("extract disabled releases dream", func(t *testing.T) {
		air := newWAir(t)
		proj := filepath.Join(t.TempDir(), "Cancel Project")
		air.project("p1", proj)
		air.topic("t1", "lead-a", "")
		air.link("t1", "p1", 0)
		s := wStore(t, air.path)
		wConfigure(t, ctx, s, wConfig())
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		air.user("u1", "t1", 1, "I prefer canceled extraction.")
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		air.archive("t1", "2025-01-09T10:00:00Z")
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		if n := wCount(t, s, `SELECT count(*) FROM jobs`); n != 2 {
			t.Fatalf("extract and dream jobs=%d", n)
		}
		c := wConfig()
		c.Extract = false
		wConfigure(t, ctx, s, c)
		if n := wCount(t, s, `SELECT count(*) FROM jobs WHERE kind='extract'`); n != 0 {
			t.Fatalf("canceled extract jobs=%d", n)
		}
		if n := wCount(t, s, `SELECT count(*) FROM jobs WHERE kind='dream'`); n != 1 {
			t.Fatalf("dream canceled with extract=%d", n)
		}
		if ok, err := s.step(ctx); err != nil || !ok {
			t.Fatalf("dream step after extract disable: ok=%v err=%v", ok, err)
		}
		if n := wCount(t, s, `SELECT count(*) FROM dream_runs WHERE reason='archived'`); n != 1 {
			t.Fatalf("archive dream runs after extract disable=%d", n)
		}
	})
	t.Run("revoke removes blocked dream", func(t *testing.T) {
		srv := ptMock(t, func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		})
		air := newWAir(t)
		proj := filepath.Join(t.TempDir(), "Revoke Project")
		air.project("p1", proj)
		air.topic("t1", "lead-a", "")
		air.link("t1", "p1", 0)
		s := wOpenStoreDir(t, t.TempDir(), &Model{BaseURL: srv.URL})
		s.airPath = air.path
		now := time.Date(2025, 1, 9, 10, 0, 0, 0, time.UTC)
		s.now = func() time.Time { return now }
		wConfigure(t, ctx, s, wConfig())
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		air.user("u1", "t1", 1, "I prefer revoked extraction.")
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		air.archive("t1", "2025-01-09T10:01:00Z")
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.step(ctx); !ok || err == nil {
			t.Fatalf("extract failure step: ok=%v err=%v", ok, err)
		}
		if n := wCount(t, s, `SELECT count(*) FROM dream_runs WHERE reason='archived'`); n != 0 {
			t.Fatal("dream ran during extract backoff")
		}
		if err := s.revoke(ctx, "project", proj, true); err != nil {
			t.Fatal(err)
		}
		if n := wCount(t, s, `SELECT count(*) FROM jobs`); n != 0 {
			t.Fatalf("revoked jobs remain=%d", n)
		}
		if ok, err := s.step(ctx); err != nil || ok {
			t.Fatalf("step after revoke: ok=%v err=%v", ok, err)
		}
	})
}

func TestWatchRevocationDiscardAndRestoreNoBackfill(t *testing.T) {
	ctx := context.Background()
	t.Run("pre-revoked", func(t *testing.T) {
		air := newWAir(t)
		proj := filepath.Join(t.TempDir(), "Revoked Project")
		air.project("p1", proj)
		air.topic("t1", "lead-a", "")
		air.link("t1", "p1", 0)
		air.user("u1", "t1", 1, "I prefer revoked text.")
		s := wStore(t, air.path)
		wConfigure(t, ctx, s, wConfig())
		if err := s.revoke(ctx, "project", proj, true); err != nil {
			t.Fatal(err)
		}
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		if n := len(wJobs(t, s)); n != 0 {
			t.Fatalf("revoked extraction queued=%d", n)
		}
		if err := s.revoke(ctx, "project", proj, false); err != nil {
			t.Fatal(err)
		}
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		if n := len(wJobs(t, s)); n != 0 {
			t.Fatalf("restore backfilled revoked message: %d", n)
		}
		air.user("u2", "t1", 2, "I prefer new after restore.")
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		jobs := wJobs(t, s)
		if len(jobs) != 1 || !strings.Contains(jobs[0].Payload, "new after restore") ||
			strings.Contains(jobs[0].Payload, "revoked text") {
			t.Fatalf("post-restore jobs: %+v", jobs)
		}
	})
	t.Run("queued dropped", func(t *testing.T) {
		t.Setenv("AIR_MEMORY_BACKFILL", "1")
		air := newWAir(t)
		proj := filepath.Join(t.TempDir(), "Queued Project")
		air.project("p1", proj)
		air.topic("t1", "lead-a", "")
		air.link("t1", "p1", 0)
		air.user("u1", "t1", 1, "I prefer queued text.")
		s := wStore(t, air.path)
		wConfigure(t, ctx, s, wConfig())
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		if n := len(wJobs(t, s)); n != 1 {
			t.Fatalf("pre-revoke jobs=%d", n)
		}
		if err := s.revoke(ctx, "project", proj, true); err != nil {
			t.Fatal(err)
		}
		if n := len(wJobs(t, s)); n != 0 {
			t.Fatalf("revoke kept jobs=%d", n)
		}
		if err := s.revoke(ctx, "project", proj, false); err != nil {
			t.Fatal(err)
		}
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		if n := len(wJobs(t, s)); n != 0 {
			t.Fatalf("restore requeued revoked job=%d", n)
		}
		air.user("u2", "t1", 2, "I prefer fresh text.")
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		if n := len(wJobs(t, s)); n != 1 {
			t.Fatalf("fresh job after restore=%d", n)
		}
	})
	t.Run("agent scope", func(t *testing.T) {
		air := newWAir(t)
		air.topic("t1", "agent-x", "")
		air.user("u1", "t1", 1, "I prefer agent revoked.")
		s := wStore(t, air.path)
		wConfigure(t, ctx, s, wConfig())
		if err := s.revoke(ctx, "agent", "agent-x", true); err != nil {
			t.Fatal(err)
		}
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		if err := s.revoke(ctx, "agent", "agent-x", false); err != nil {
			t.Fatal(err)
		}
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		if n := len(wJobs(t, s)); n != 0 {
			t.Fatalf("agent revoked jobs=%d", n)
		}
		air.user("u2", "t1", 2, "I prefer agent restored.")
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		jobs := wJobs(t, s)
		if len(jobs) != 1 || jobs[0].Agent != "agent-x" || jobs[0].Project != "" {
			t.Fatalf("agent scope job: %+v", jobs)
		}
	})
}

func TestWatchReadOnlyMissingIncompatibleSafety(t *testing.T) {
	ctx := context.Background()
	t.Run("missing and incompatible", func(t *testing.T) {
		dir := t.TempDir()
		missing := filepath.Join(dir, "missing.db")
		s := wOpenStoreDir(t, t.TempDir(), &Model{})
		s.airPath = missing
		wConfigure(t, ctx, s, wConfig())
		if err := s.collectAir(ctx); err == nil {
			t.Fatal("missing air db did not error")
		}
		if _, err := os.Stat(missing); !os.IsNotExist(err) {
			t.Fatalf("missing air db was created: %v", err)
		}
		actor, err := normalize(Actor{Agent: "mcp-agent", Project: filepath.Join(dir, "mcp")})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Save(ctx, actor, Input{Text: "MCP still works.", Kind: "fact", Scope: "project"}); err != nil {
			t.Fatalf("MCP save blocked: %v", err)
		}
		if hits, err := s.Search(ctx, actor, Query{Query: "MCP", Limit: 5}); err != nil || len(hits) != 1 {
			t.Fatalf("MCP search blocked: hits=%v err=%v", hits, err)
		}

		bad := filepath.Join(dir, "garbage.db")
		if err := os.WriteFile(bad, []byte("not a sqlite database"), 0600); err != nil {
			t.Fatal(err)
		}
		s2 := wOpenStoreDir(t, t.TempDir(), &Model{})
		s2.airPath = bad
		wConfigure(t, ctx, s2, wConfig())
		if err := s2.collectAir(ctx); err == nil {
			t.Fatal("incompatible air db did not error")
		}
		if n := wCount(t, s2, `SELECT count(*) FROM watch_state WHERE key='initialized'`); n != 0 {
			t.Fatal("incompatible air db was initialized")
		}
		if _, err := s2.Save(ctx, actor, Input{Text: "MCP works with bad air.", Kind: "fact"}); err != nil {
			t.Fatalf("MCP save blocked by bad air: %v", err)
		}
	})

	t.Run("dsn read only", func(t *testing.T) {
		air := newWAir(t)
		dsn, err := watchAirDSN(air.path)
		if err != nil {
			t.Fatal(err)
		}
		for _, part := range []string{"mode=ro", "_busy_timeout=2000", "_pragma=busy_timeout(2000)", "query_only"} {
			if !strings.Contains(dsn, part) {
				t.Fatalf("dsn missing %q: %s", part, dsn)
			}
		}
		if strings.Contains(dsn, "#") || strings.Contains(dsn, " ") {
			t.Fatalf("dsn not escaped: %s", dsn)
		}
		db, err := openWatchAir(air.path)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM sqlite_master`).Scan(&n); err != nil || n == 0 {
			t.Fatalf("read fake air: n=%d err=%v", n, err)
		}
		var mode string
		if err := db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || !strings.EqualFold(mode, "wal") {
			t.Fatalf("read-only air journal mode=%q err=%v", mode, err)
		}
		if _, err := db.Exec(`INSERT INTO projects(id,name,path,created_at) VALUES('x','x','x','x')`); err == nil {
			t.Fatal("air connection accepted a write")
		}
	})

	t.Run("safety and malformed rows", func(t *testing.T) {
		t.Setenv("AIR_MEMORY_BACKFILL", "1")
		air := newWAir(t)
		proj := filepath.Join(t.TempDir(), "Safety Project")
		air.project("p1", proj)
		air.topic("t1", "lead-a", "")
		air.topic("t-noproj", "", "")
		air.topic("sk-live1234567890", "lead-a", "")
		air.link("t1", "p1", 0)
		air.msg(wMsgSpec{ID: "dm", TopicID: "t1", Seq: 1, Channel: "dm", SenderType: "user",
			Recipient: "agent-x", Content: "dm-secret-value"})
		air.msg(wMsgSpec{ID: "peer", TopicID: "t1", Seq: 2, SenderType: "user",
			PeerTopic: "other", Content: "peer-secret-value"})
		air.msg(wMsgSpec{ID: "recip", TopicID: "t1", Seq: 3, SenderType: "user",
			Recipient: "agent-x", Content: "recip-secret-value"})
		air.msg(wMsgSpec{ID: "system", TopicID: "t1", Seq: 4, SenderType: "system",
			Content: "system-secret-value"})
		air.msg(wMsgSpec{ID: "empty", TopicID: "t1", Seq: 5, SenderType: "user", Content: "   "})
		air.msg(wMsgSpec{ID: "oversized", TopicID: "t1", Seq: 6, SenderType: "user",
			Content: "oversized-secret " + strings.Repeat("a", watchMaxContentBytes+100)})
		air.msg(wMsgSpec{ID: "u-noident", TopicID: "t-noproj", Seq: 1, SenderType: "user",
			Content: "I prefer no identity."})
		air.msg(wMsgSpec{ID: "u-unsafe", TopicID: "sk-live1234567890", Seq: 1, SenderType: "user",
			Content: "unsafe-topic-secret"})
		air.msg(wMsgSpec{ID: "u-safe", TopicID: "t1", Seq: 7, SenderType: "user",
			Content: "I prefer safe notes.", Thinking: "THINK_SENTINEL", Tools: "TOOL_SENTINEL"})
		air.msg(wMsgSpec{ID: "r-safe", TopicID: "t1", Seq: 8, SenderType: "agent", AgentID: "agent-a",
			Trigger: "u-safe", Content: "Safe reply.", Thinking: "THINK_SENTINEL", Tools: "TOOL_SENTINEL"})
		air.msg(wMsgSpec{ID: "u-sec", TopicID: "t1", Seq: 9, SenderType: "user",
			Content: "password=hunter2"})
		air.msg(wMsgSpec{ID: "r-sec", TopicID: "t1", Seq: 10, SenderType: "agent", AgentID: "agent-a",
			Trigger: "u-sec", Content: "Noted secret."})
		air.msg(wMsgSpec{ID: "u-stuck", TopicID: "t1", Seq: 11, SenderType: "user",
			Content: "I prefer stuck."})
		air.msg(wMsgSpec{ID: "r-stuck", TopicID: "t1", Seq: 12, SenderType: "agent", AgentID: "agent-a",
			Trigger: "u-stuck", Content: "stuck-secret", Status: "streaming"})
		air.msg(wMsgSpec{ID: "u-error", TopicID: "t1", Seq: 13, SenderType: "user",
			Content: "error-secret", Status: "error"})
		air.msg(wMsgSpec{ID: "u-later", TopicID: "t1", Seq: 14, SenderType: "user",
			Content: "I prefer later valid."})

		s := wStore(t, air.path)
		now := time.Date(2025, 1, 5, 10, 0, 0, 0, time.UTC)
		s.now = func() time.Time { return now }
		wConfigure(t, ctx, s, wConfig())
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		jobs := wJobs(t, s)
		if len(jobs) != 3 {
			t.Fatalf("safety jobs=%d: %+v", len(jobs), jobs)
		}
		all := ""
		for _, j := range jobs {
			all += j.Payload
			if j.Kind != "extract" || j.Project != projectKey(proj) {
				t.Fatalf("safety job actor: %+v", j)
			}
		}
		for _, forbidden := range []string{"dm-secret-value", "peer-secret-value", "recip-secret-value",
			"system-secret-value", "oversized-secret", "hunter2", "unsafe-topic-secret",
			"THINK_SENTINEL", "TOOL_SENTINEL", "stuck-secret", "error-secret", "sk-live"} {
			if strings.Contains(all, forbidden) {
				t.Fatalf("payload leaked %q: %s", forbidden, all)
			}
		}
		for _, want := range []string{"I prefer safe notes.", "Safe reply.", "Noted secret.", "I prefer later valid."} {
			if !strings.Contains(all, want) {
				t.Fatalf("payload missing %q: %s", want, all)
			}
		}
		if n := wCount(t, s, `SELECT count(*) FROM watch_messages WHERE id='r-stuck' AND state='pending'`); n != 1 {
			t.Fatal("streaming row not pending")
		}
		if n := wCount(t, s, `SELECT count(*) FROM watch_messages WHERE id='u-error' AND state='pending'`); n != 1 {
			t.Fatal("incomplete row not pending")
		}
		// Local state must not store message text or secret-looking ids.
		stateDump := ""
		rows, err := s.db.Query(`SELECT id,topic_id,state FROM watch_messages`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var id, topic, st string
			if err := rows.Scan(&id, &topic, &st); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			stateDump += id + topic + st
		}
		rows.Close()
		rows, err = s.db.Query(`SELECT key,value FROM watch_state UNION ALL SELECT topic_id,archived_at FROM watch_topics`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var k, v string
			if err := rows.Scan(&k, &v); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			stateDump += k + v
		}
		rows.Close()
		for _, forbidden := range []string{"hunter2", "secret-value", "THINK_SENTINEL", "TOOL_SENTINEL",
			"unsafe-topic-secret", "sk-live", "stuck-secret", "error-secret"} {
			if strings.Contains(stateDump, forbidden) {
				t.Fatalf("local watcher state leaked %q: %s", forbidden, stateDump)
			}
		}

		// Completing the old streaming row still gets processed.
		air.setContentStatus("r-stuck", "Unstuck reply.", "complete")
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		jobs = wJobs(t, s)
		if len(jobs) != 4 || !strings.Contains(jobs[3].Payload, "I prefer stuck.") ||
			!strings.Contains(jobs[3].Payload, "Unstuck reply.") {
			t.Fatalf("unstuck job: %+v", jobs)
		}
		// A permanently stuck incomplete row expires without blocking others.
		now = now.Add(25 * time.Hour)
		air.user("u-final", "t1", 15, "I prefer final valid.")
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		jobs = wJobs(t, s)
		if len(jobs) != 5 || !strings.Contains(jobs[4].Payload, "I prefer final valid.") {
			t.Fatalf("final job: %+v", jobs)
		}
		if n := wCount(t, s, `SELECT count(*) FROM watch_messages WHERE id='u-error' AND state='skipped'`); n != 1 {
			t.Fatal("stuck incomplete row not expired")
		}
	})
}

func TestWatchWorkerLoopImmediateAndStop(t *testing.T) {
	t.Setenv("AIR_MEMORY_BACKFILL", "1")
	ctx := context.Background()
	air := newWAir(t)
	proj := filepath.Join(t.TempDir(), "Worker Project")
	air.project("p1", proj)
	air.topic("t1", "lead-a", "")
	air.link("t1", "p1", 0)
	air.user("u1", "t1", 1, "I prefer worker loop.")
	air.agent("r1", "t1", 2, "agent-a", "u1", "Worker reply.")
	s := wStore(t, air.path)
	wConfigure(t, ctx, s, wConfig())

	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		s.work(ctx)
		close(done)
	}()
	deadline := time.Now().Add(4 * time.Second)
	for {
		var n int
		_ = s.db.QueryRow(`SELECT count(*) FROM memories WHERE text='I prefer worker loop'`).Scan(&n)
		if n >= 1 {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("watcher did not collect and extract promptly")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not stop promptly")
	}
	if n := wCount(t, s, `SELECT count(*) FROM jobs WHERE kind='extract' AND state='done'`); n != 1 {
		t.Fatalf("worker extract jobs done=%d", n)
	}
}

func TestWatchPrimaryProjectByPosition(t *testing.T) {
	ctx := context.Background()
	air := newWAir(t)
	first := filepath.Join(t.TempDir(), "First Project")
	second := filepath.Join(t.TempDir(), "Second Project")
	air.project("z-first", first)
	air.project("a-second", second)
	air.topic("t1", "lead-a", "")
	// Position must beat both project id and link insertion order.
	air.link("t1", "a-second", 1)
	air.link("t1", "z-first", 0)
	s := wStore(t, air.path)
	wConfigure(t, ctx, s, wConfig())
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	air.user("u1", "t1", 1, "I prefer primary project.")
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	jobs := wJobs(t, s)
	if len(jobs) != 1 || jobs[0].Project != projectKey(first) {
		t.Fatalf("primary project job: %+v", jobs)
	}
}

func TestWatchWALConcurrentWrites(t *testing.T) {
	ctx := context.Background()
	air := newWAir(t)
	proj := filepath.Join(t.TempDir(), "WAL Project")
	air.project("p1", proj)
	air.topic("t1", "lead-a", "")
	air.link("t1", "p1", 0)
	s := wStore(t, air.path)
	wConfigure(t, ctx, s, wConfig())
	if err := s.collectAir(ctx); err != nil {
		t.Fatal(err)
	}

	slash := filepath.ToSlash(air.path)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	u := url.URL{Scheme: "file", Path: slash, RawQuery: "_pragma=busy_timeout(2500)&_pragma=foreign_keys(1)"}
	writer, err := sql.Open("sqlite", u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	writer.SetMaxOpenConns(1)

	errCh := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 1; i <= 30; i++ {
			if _, err := writer.Exec(`INSERT INTO messages(id,topic_id,seq,channel,sender_type,content,status,created_at)
 VALUES(?,?,?,'public','user',?,'complete','2025-01-01T00:00:00Z')`,
				"w-"+strconv.Itoa(i), "t1", i, "I prefer wal item "+strconv.Itoa(i)+"."); err != nil {
				errCh <- err
				return
			}
		}
	}()
	var collectErr error
writerLoop:
	for {
		if err := s.collectAir(ctx); err != nil && collectErr == nil {
			collectErr = err
		}
		select {
		case <-done:
			break writerLoop
		default:
		}
		time.Sleep(2 * time.Millisecond)
	}
	select {
	case err := <-errCh:
		t.Fatalf("concurrent air write: %v", err)
	default:
	}
	if collectErr != nil {
		t.Fatalf("concurrent collect: %v", collectErr)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := s.collectAir(ctx); err != nil {
			t.Fatal(err)
		}
		jobs := wJobs(t, s)
		if len(jobs) == 30 {
			if !wJobPayloadContains(t, jobs, "wal item 30.") {
				t.Fatal("last WAL message missed")
			}
			if err := s.collectAir(ctx); err != nil {
				t.Fatal(err)
			}
			if n := len(wJobs(t, s)); n != 30 {
				t.Fatalf("WAL duplicate jobs=%d", n)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("WAL jobs=%d", len(jobs))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestWatchSchemaMigrationExistingStore(t *testing.T) {
	t.Setenv("AIR_MEMORY_BACKFILL", "1")
	ctx := context.Background()
	air := newWAir(t)
	proj := filepath.Join(t.TempDir(), "Migrate Project")
	air.project("p1", proj)
	air.topic("t1", "lead-a", "")
	air.link("t1", "p1", 0)
	air.user("u1", "t1", 1, "I prefer migrated state.")

	dir := t.TempDir()
	s := wOpenStoreDir(t, dir, &Model{})
	for _, table := range []string{"watch_messages", "watch_state", "watch_topics"} {
		if _, err := s.db.Exec(`DROP TABLE IF EXISTS ` + table); err != nil {
			t.Fatalf("drop %s: %v", table, err)
		}
	}
	if err := s.db.Close(); err != nil {
		t.Fatal(err)
	}
	s2 := wOpenStoreDir(t, dir, &Model{})
	s2.airPath = air.path
	s2.now = func() time.Time { return time.Date(2025, 1, 6, 10, 0, 0, 0, time.UTC) }
	wConfigure(t, ctx, s2, wConfig())
	if n := wCount(t, s2, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name IN ('watch_state','watch_messages','watch_topics')`); n != 3 {
		t.Fatalf("watcher schema migration count=%d", n)
	}
	if err := s2.collectAir(ctx); err != nil {
		t.Fatal(err)
	}
	if n := wCount(t, s2, `SELECT count(*) FROM jobs WHERE kind='extract'`); n != 1 {
		t.Fatalf("migrated store watcher jobs=%d", n)
	}
}

func TestWatchBusyAirDoesNotBlockMCP(t *testing.T) {
	ctx := context.Background()
	air := newWAir(t)
	proj := filepath.Join(t.TempDir(), "Busy Project")
	air.project("p1", proj)
	air.topic("t1", "lead-a", "")
	air.link("t1", "p1", 0)
	air.user("u1", "t1", 1, "I prefer busy wait.")
	// Switch this database to rollback journal so an exclusive writer locks readers.
	if _, err := air.db.Exec(`PRAGMA journal_mode=DELETE`); err != nil {
		t.Fatal(err)
	}
	if _, err := air.db.Exec(`BEGIN EXCLUSIVE`); err != nil {
		t.Fatal(err)
	}
	defer air.db.Exec(`ROLLBACK`)

	s := wStore(t, air.path)
	wConfigure(t, ctx, s, wConfig())
	start := time.Now()
	result := make(chan error, 1)
	go func() {
		result <- s.collectAir(ctx)
	}()
	actor, err := normalize(Actor{Agent: "mcp-agent", Project: filepath.Join(t.TempDir(), "local")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(ctx, actor, Input{Text: "Local MCP still responsive.", Kind: "fact", Scope: "project"}); err != nil {
		t.Fatalf("MCP save during busy air: %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("MCP save waited on air lock: %v", elapsed)
	}
	select {
	case <-result:
	case <-time.After(6 * time.Second):
		t.Fatal("collectAir blocked on busy air database")
	}
}
