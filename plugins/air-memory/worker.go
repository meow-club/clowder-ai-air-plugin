package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"
)

type job struct {
	Actor
	id, kind, payload, lease string
	attempts                 int
	seq                      int64
}

// Retain the digest as a delivery receipt, never the turn once completed.
func (s *Store) enqueue(ctx context.Context, tx *sql.Tx, kind string, a Actor, v, nonce any) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	now := s.now().UnixMilli()
	_, e = tx.ExecContext(ctx, `INSERT OR IGNORE INTO jobs(id,kind,agent,project,payload,due,created)
 VALUES(?,?,?,?,?,?,?)`, digest([]any{kind, a, v, nonce}), kind, a.Agent, a.Project, string(b), now, now)
	return e
}

func (s *Store) accept(ctx context.Context, kind string, a Actor, ev Event) error {
	e := s.write(ctx, func(tx *sql.Tx) error {
		return s.acceptTx(ctx, tx, kind, a, ev)
	})
	if e == nil {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
	return e
}

// acceptTx validates and enqueues a job inside the caller's write transaction
// so local collection state and the queued job commit atomically.
func (s *Store) acceptTx(ctx context.Context, tx *sql.Tx, kind string, a Actor, ev Event) error {
	a, e := normalize(a)
	if e != nil || ev.TopicID == "" || len(ev.TopicID) > 256 || !safe(ev.TopicID) {
		return errInvalid
	}
	ev.AgentID = a.Agent
	ev.ProjectPaths = nil
	ev.UserMessage = ""
	ev.TurnMessages = sanitize(ev.TurnMessages)
	ev.ToolSummary = sanitize(ev.ToolSummary)
	if kind == "extract" {
		if len(ev.TurnMessages) == 0 || len(ev.TurnMessages)+len(ev.ToolSummary) > 128<<10 {
			return errInvalid
		}
		ev.Reason = ""
	} else if kind != "dream" || ev.Reason != "archived" && ev.Reason != "idle" {
		return errInvalid
	} else {
		ev.TurnMessages = nil
		ev.ToolSummary = nil
	}
	if e := register(ctx, tx, a); e != nil {
		return e
	}
	c, e := s.config(ctx, tx)
	if e != nil {
		return e
	}
	if kind == "extract" {
		if !c.Extract {
			return nil
		}
		if a.Project == "" && a.Agent == "" {
			return errDenied
		}
		return s.enqueue(ctx, tx, kind, a, ev, nil)
	}
	if !c.Dream {
		return nil
	}
	return s.enqueue(ctx, tx, kind, a, ev, s.now().Unix()/60)
}

// A single OS lock covers all worker processes sharing the same data dir.
// Reclaiming an interrupted job is safe as soon as the previous handle closes.
func (s *Store) work(ctx context.Context) {
	f, e := os.OpenFile(filepath.Join(s.dir, "worker.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return
	}
	defer f.Close()
	for tryLock(f) != nil {
		select {
		case <-ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
	// No previous worker can be running once the lock is held.
	if _, e = s.db.ExecContext(ctx, "UPDATE jobs SET due=0 WHERE state='running'"); e != nil {
		return
	}
	watchCtx, stopWatch := context.WithCancel(ctx)
	var watchers sync.WaitGroup
	if s.airPath != "" {
		watchers.Add(1)
		go func() {
			defer watchers.Done()
			s.watchLoop(watchCtx)
		}()
	}
	defer func() {
		stopWatch()
		watchers.Wait()
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	idle := time.NewTicker(time.Minute)
	defer idle.Stop()
	for ctx.Err() == nil {
		if ok, _ := s.step(ctx); ok {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-tick.C:
		case <-idle.C:
			s.scheduleIdle(ctx)
		}
	}
}

func (s *Store) scheduleIdle(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		c, e := s.config(ctx, tx)
		if e != nil {
			return e
		}
		now := s.now()
		// Bound retention even when inference is paused or a job can never fit the budget.
		if _, e = tx.ExecContext(ctx, "DELETE FROM jobs WHERE created<?", now.Add(-7*24*time.Hour).UnixMilli()); e != nil {
			return e
		}
		if !c.Dream {
			return nil
		}
		cutoff := now.Add(-time.Duration(c.IdleMinutes) * time.Minute).UnixMilli()
		rows, e := tx.QueryContext(ctx, `SELECT scope,owner FROM memories m WHERE archived=''
  AND NOT EXISTS(SELECT 1 FROM revoked r WHERE r.scope=m.scope AND r.owner=m.owner)
  GROUP BY scope,owner HAVING max(updated)<=? AND max(updated)>COALESCE(
  (SELECT max(at) FROM dream_runs d WHERE d.reason<>'correction' AND d.scope=m.scope AND d.owner=m.owner),0)`, cutoff)
		if e != nil {
			return e
		}
		defer rows.Close()
		var actors []Actor
		for rows.Next() {
			var scope, o string
			if e = rows.Scan(&scope, &o); e != nil {
				return e
			}
			a := Actor{}
			if scope == "project" {
				a.Project = o
			} else if scope == "agent" {
				a.Agent = o
			}
			actors = append(actors, a)
		}
		if e = rows.Err(); e != nil {
			return e
		}
		for _, a := range actors {
			if e = s.enqueue(ctx, tx, "dream", a, Event{Reason: "idle"}, now.Unix()/60); e != nil {
				return e
			}
		}
		return nil
	})
}

func (s *Store) step(ctx context.Context) (bool, error) {
	var j job
	// A claim is committed independently of the HTTP call. No writer is held
	// during inference. Each completion must still own its exact lease.
	now := s.now().UnixMilli()
	j.lease = uuid.NewString()
	var id string
	// An archived-topic dream consolidates a whole scope. Never let it pass an
	// older extract for that scope that is still queued or in retry backoff:
	// terminal failures and deleted/revoked jobs are no longer queued/running,
	// so they release the dream instead of wedging it.
	e := s.db.QueryRowContext(ctx, `SELECT j.id FROM jobs j
 WHERE j.state IN ('queued','running') AND j.due<=?
 AND NOT (
  j.kind='dream'
  AND CASE WHEN json_valid(j.payload) THEN COALESCE(json_extract(j.payload,'$.reason'),'') ELSE '' END='archived'
  AND EXISTS (
   SELECT 1 FROM jobs e
   WHERE e.kind='extract' AND e.state IN ('queued','running') AND e.seq<j.seq
   AND (
    (j.project<>'' AND e.project=j.project)
    OR (j.project='' AND j.agent<>'' AND e.project='' AND e.agent=j.agent)
   )
  )
 )
 ORDER BY j.created,j.rowid LIMIT 1`, now).Scan(&id)
	if e == sql.ErrNoRows {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	e = s.db.QueryRowContext(ctx, `UPDATE jobs SET state='running',lease=?,due=?
 WHERE id=? AND state IN ('queued','running') AND due<=?
 RETURNING seq,id,kind,agent,project,payload,attempts`, j.lease, now+120000, id, now).Scan(&j.seq, &j.id, &j.kind, &j.Agent, &j.Project, &j.payload, &j.attempts)
	if e != nil {
		return false, e
	}
	runCtx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	result := s.process(runCtx, j)
	if result == nil {
		return true, nil
	}
	state, delay := "queued", time.Second<<min(j.attempts, 8)
	attempts := j.attempts + 1
	if errors.Is(result, errBudget) {
		delay = s.now().Truncate(time.Hour).Add(time.Hour).Sub(s.now())
		attempts = j.attempts
	} else if attempts >= 5 || errors.Is(result, errInvalid) || errors.Is(result, errDenied) {
		state = "failed"
	}

	_, e = s.db.ExecContext(ctx, `UPDATE jobs SET lease='',state=?,attempts=?,due=?,
 payload=CASE WHEN ?='failed' THEN '' ELSE payload END WHERE id=? AND lease=?`,
		state, attempts, s.now().Add(delay).UnixMilli(), state, j.id, j.lease)
	if e != nil {
		return false, e
	}
	return true, result
}

func (s *Store) finish(ctx context.Context, j job, apply func(*sql.Tx) error) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		if e := check(ctx, tx, j.Actor); e != nil {
			return e
		}
		r, e := tx.ExecContext(ctx, "UPDATE jobs SET state='done',lease='',payload='' WHERE id=? AND lease=?", j.id, j.lease)
		if e != nil {
			return e
		}
		n, e := r.RowsAffected()
		if e != nil || n != 1 {
			return errDenied
		}
		if apply == nil {
			return nil
		}
		return apply(tx)
	})
}

func (s *Store) process(ctx context.Context, j job) error {
	if e := check(ctx, s.db, j.Actor); e != nil {
		return e
	}
	provider := s.model.Load()
	if j.kind == "embed" {
		var id string
		if json.Unmarshal([]byte(j.payload), &id) != nil {
			return errInvalid
		}
		m, e := load(ctx, s.db, id)
		if e != nil {
			return e
		}
		if m.Archived != "" || provider.EmbeddingURL == "" {
			return s.finish(ctx, j, nil)
		}
		v, e := s.embed(ctx, provider, m.Text)
		if e != nil {
			return e
		}
		b, e := json.Marshal(v)
		if e != nil {
			return e
		}
		return s.finish(ctx, j, func(tx *sql.Tx) error {
			_, e := tx.ExecContext(ctx, `UPDATE memory_embeddings SET dense=?,model=? WHERE memory_id=? AND EXISTS
    (SELECT 1 FROM memories WHERE id=? AND version=? AND archived='')`, b, provider.vectorID(), id, id, m.Version)
			return e
		})
	}
	var ev Event
	if json.Unmarshal([]byte(j.payload), &ev) != nil {
		return errInvalid
	}
	c, e := s.config(ctx, s.db)
	if e != nil {
		return e
	}
	if j.kind == "dream" {
		return s.dream(ctx, j, ev, c)
	}
	var result Analysis
	if provider.BaseURL != "" {
		if e = s.reserve(ctx, estimateTokens(ev, nil)); e != nil {
			return e
		}
		result, e = provider.Extract(ctx, c.ExtractModel, ev)
		if e != nil {
			return e
		}
	} else {
		result = offlineExtract(ev)
	}
	return s.finish(ctx, j, func(tx *sql.Tx) error {
		// Explicit MCP saves may be global. Automatic output can never promote
		// a project conversation to global or pick its own ACL.
		scope := "project"
		if j.Project == "" {
			scope = "agent"
		}
		facts := result.Facts[:min(12, len(result.Facts))]
		if result.Summary != "" {
			facts = append(facts, Fact{Text: result.Summary, Kind: "episode"})
		}
		for _, f := range facts {
			m := Memory{Input: Input{Text: f.Text, Kind: f.Kind, Scope: scope, Tags: f.Tags, Why: f.Why}, Key: f.Key, Entities: f.Entities, Topic: ev.TopicID, Source: "turn.after", Observation: j.seq}
			saved, e := s.save(ctx, tx, j.Actor, m)
			if e == errInvalid {
				continue
			}
			if e != nil {
				return e
			}
			if saved.Key != "" && (saved.Kind == "preference" || saved.Kind == "rule") {
				if e = s.correct(ctx, tx, saved); e != nil {
					return e
				}
			}
		}
		return nil
	})
}
