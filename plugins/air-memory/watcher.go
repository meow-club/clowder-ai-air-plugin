package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Read-only collection state lives beside the memory database. It stores only
// message ids, rowids, states and cursors, never message text or secrets.
const watcherSchema = `
CREATE TABLE IF NOT EXISTS watch_state (
 key TEXT PRIMARY KEY, value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS watch_messages (
 id TEXT PRIMARY KEY, topic_id TEXT NOT NULL, rowid INTEGER NOT NULL,
 state TEXT NOT NULL, checked INTEGER NOT NULL DEFAULT 0, added INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS watch_messages_pending ON watch_messages(state,checked,rowid);
CREATE INDEX IF NOT EXISTS watch_messages_rowid ON watch_messages(rowid);
CREATE TABLE IF NOT EXISTS watch_topics (
 topic_id TEXT PRIMARY KEY, archived_at TEXT NOT NULL DEFAULT ''
);
`

const (
	watchBatchLimit      = 100
	watchPendingLimit    = 64
	watchAirTimeout      = 3 * time.Second
	watchMaxContentBytes = 48 << 10
	watchMaxEventBytes   = 120 << 10
	watchPendingTTL      = 24 * time.Hour
	watchPollInterval    = time.Second
)

var errWatchIncompatible = errors.New("air database incompatible")

func watchBackfillEnabled() bool {
	return strings.TrimSpace(os.Getenv("AIR_MEMORY_BACKFILL")) == "1"
}

// watchAirDSN escapes the file path and opens the Air library strictly
// read-only. Missing files are never created and no journal or checkpoint
// pragma is issued.
func watchAirDSN(path string) (string, error) {
	abs, err := filepath.Abs(strings.TrimSpace(path))
	if err != nil {
		return "", err
	}
	slash := filepath.ToSlash(abs)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	u := url.URL{
		Scheme:   "file",
		Path:     slash,
		RawQuery: "mode=ro&_busy_timeout=2000&_pragma=busy_timeout(2000)&_pragma=query_only(1)",
	}
	return u.String(), nil
}

func openWatchAir(path string) (*sql.DB, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errInvalid
	}
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if fi.IsDir() {
		return nil, errInvalid
	}
	dsn, err := watchAirDSN(path)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db, nil
}

func (s *Store) watchLoop(ctx context.Context) {
	if s == nil || strings.TrimSpace(s.airPath) == "" {
		return
	}
	_ = s.collectAir(ctx)
	tick := time.NewTicker(watchPollInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if ctx.Err() != nil {
				return
			}
			_ = s.collectAir(ctx)
		}
	}
}

// collectAir performs one short read batch followed by one atomic local write.
// Busy, missing or incompatible Air databases surface as an error for the
// caller to ignore; MCP traffic is never gated on collection.
func (s *Store) collectAir(ctx context.Context) error {
	if s == nil || strings.TrimSpace(s.airPath) == "" || ctx.Err() != nil {
		return nil
	}
	if err := s.watchInit(ctx); err != nil {
		return err
	}
	cur, pending, archives, err := s.watchLocal(ctx)
	if err != nil {
		return err
	}
	batch, err := s.watchRead(ctx, cur, pending, archives)
	if err != nil {
		return err
	}
	if batch == nil {
		return nil
	}
	if err := s.watchCommit(ctx, batch); err != nil {
		return err
	}
	if len(batch.events)+len(batch.dreams) > 0 {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
	return nil
}

type watchCursor struct {
	initialized bool
	rowid       int64
	id          string
}

type watchPending struct {
	ID      string
	TopicID string
	Rowid   int64
	Added   int64
}

type watchArchiveUpdate struct {
	TopicID    string
	ArchivedAt string
}

type watchBase struct {
	maxRowid int64
	boundary string
	pending  []watchPending
	archived []watchArchiveUpdate
}

type watchMsg struct {
	Rowid      int64
	ID         string
	TopicID    string
	Seq        int64
	Channel    string
	SenderType string
	AgentID    string
	Recipient  string
	PeerTopic  string
	PeerDir    string
	Status     string
	Trigger    string
}

const watchMetaColumns = "rowid,id,topic_id,seq,channel,sender_type,agent_id,recipient_agent_id,peer_topic_id,peer_direction,status,trigger_message_id"

func scanWatchMsg(sc interface{ Scan(...any) error }) (watchMsg, error) {
	var m watchMsg
	err := sc.Scan(&m.Rowid, &m.ID, &m.TopicID, &m.Seq, &m.Channel, &m.SenderType,
		&m.AgentID, &m.Recipient, &m.PeerTopic, &m.PeerDir, &m.Status, &m.Trigger)
	return m, err
}

type watchMessageUpdate struct {
	ID      string
	TopicID string
	Rowid   int64
	State   string
	Checked int64
	Added   int64
}

type watchEvent struct {
	TopicID string
	Actor   Actor
	Ev      Event
}

type watchDream struct {
	Actor Actor
	Ev    Event
}

type watchBatch struct {
	cursorSet   bool
	cursorRowid int64
	cursorID    string
	messages    []watchMessageUpdate
	events      []watchEvent
	dreams      []watchDream
	archives    []watchArchiveUpdate
}

func watchAirSchema(ctx context.Context, tx *sql.Tx) error {
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table'
 AND name IN ('messages','topics','topic_projects','projects')`).Scan(&n); err != nil {
		return err
	}
	if n != 4 {
		return errWatchIncompatible
	}
	return nil
}

func putWatchState(ctx context.Context, tx *sql.Tx, key, value string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO watch_state(key,value) VALUES(?,?)
 ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

func watchCursorID(id string) string {
	if id == "" {
		return ""
	}
	return digest([]any{"watch-message", id})
}

func (s *Store) watchInit(ctx context.Context) error {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM watch_state WHERE key='initialized'`).Scan(&v)
	if err == nil && v == "1" {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	base, err := s.watchBaseline(ctx)
	if err != nil {
		return err
	}
	backfill := watchBackfillEnabled()
	return s.write(ctx, func(tx *sql.Tx) error {
		var cur string
		e := tx.QueryRowContext(ctx, `SELECT value FROM watch_state WHERE key='initialized'`).Scan(&cur)
		if e == nil && cur == "1" {
			return nil
		}
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		now := s.now().UnixMilli()
		rowid, boundary := base.maxRowid, base.boundary
		if backfill {
			rowid, boundary = 0, ""
		}
		if e = putWatchState(ctx, tx, "initialized", "1"); e != nil {
			return e
		}
		if e = putWatchState(ctx, tx, "cursor_rowid", strconv.FormatInt(rowid, 10)); e != nil {
			return e
		}
		if e = putWatchState(ctx, tx, "cursor_id", watchCursorID(boundary)); e != nil {
			return e
		}
		if !backfill {
			for _, p := range base.pending {
				if p.ID == "" || !safe(p.ID) || !safe(p.TopicID) {
					continue
				}
				if _, e = tx.ExecContext(ctx, `INSERT OR IGNORE INTO watch_messages(id,topic_id,rowid,state,checked,added)
 VALUES(?,?,?,'pending',0,?)`, p.ID, p.TopicID, p.Rowid, now); e != nil {
					return e
				}
			}
		}
		for _, a := range base.archived {
			if a.TopicID == "" || !safe(a.TopicID) || !safe(a.ArchivedAt) {
				continue
			}
			if _, e = tx.ExecContext(ctx, `INSERT OR IGNORE INTO watch_topics(topic_id,archived_at) VALUES(?,?)`,
				a.TopicID, a.ArchivedAt); e != nil {
				return e
			}
		}
		return nil
	})
}

func (s *Store) watchBaseline(ctx context.Context) (watchBase, error) {
	var out watchBase
	db, err := openWatchAir(s.airPath)
	if err != nil {
		return out, err
	}
	defer db.Close()
	qctx, cancel := context.WithTimeout(ctx, watchAirTimeout)
	defer cancel()
	tx, err := db.BeginTx(qctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if err = watchAirSchema(qctx, tx); err != nil {
		return out, err
	}
	if err = tx.QueryRowContext(qctx, `SELECT COALESCE(MAX(rowid),0) FROM messages`).Scan(&out.maxRowid); err != nil {
		return out, err
	}
	if out.maxRowid > 0 {
		err = tx.QueryRowContext(qctx, `SELECT id FROM messages WHERE rowid=?`, out.maxRowid).Scan(&out.boundary)
		if errors.Is(err, sql.ErrNoRows) {
			out.maxRowid, out.boundary = 0, ""
		} else if err != nil {
			return out, err
		}
	}
	rows, err := tx.QueryContext(qctx, `SELECT id,topic_id,rowid FROM messages
 WHERE status<>'complete' AND rowid<=? AND channel='public'
 AND sender_type IN ('user','agent') AND recipient_agent_id=''
 AND peer_topic_id='' AND peer_direction='' ORDER BY rowid`, out.maxRowid)
	if err != nil {
		return out, err
	}
	for rows.Next() {
		var p watchPending
		if err = rows.Scan(&p.ID, &p.TopicID, &p.Rowid); err != nil {
			rows.Close()
			return out, err
		}
		out.pending = append(out.pending, p)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return out, err
	}
	rows.Close()
	arch, err := tx.QueryContext(qctx, `SELECT id,archived_at FROM topics WHERE archived_at<>'' ORDER BY id`)
	if err != nil {
		return out, err
	}
	for arch.Next() {
		var a watchArchiveUpdate
		if err = arch.Scan(&a.TopicID, &a.ArchivedAt); err != nil {
			arch.Close()
			return out, err
		}
		out.archived = append(out.archived, a)
	}
	if err = arch.Err(); err != nil {
		arch.Close()
		return out, err
	}
	arch.Close()
	return out, nil
}

func (s *Store) watchLocal(ctx context.Context) (watchCursor, []watchPending, map[string]string, error) {
	var cur watchCursor
	rows, err := s.db.QueryContext(ctx, `SELECT key,value FROM watch_state
 WHERE key IN ('initialized','cursor_rowid','cursor_id')`)
	if err != nil {
		return cur, nil, nil, err
	}
	for rows.Next() {
		var k, v string
		if err = rows.Scan(&k, &v); err != nil {
			rows.Close()
			return cur, nil, nil, err
		}
		switch k {
		case "initialized":
			cur.initialized = v == "1"
		case "cursor_rowid":
			cur.rowid, _ = strconv.ParseInt(v, 10, 64)
		case "cursor_id":
			cur.id = v
		}
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return cur, nil, nil, err
	}
	rows.Close()

	var pending []watchPending
	prows, err := s.db.QueryContext(ctx, `SELECT id,topic_id,rowid,added FROM watch_messages
 WHERE state='pending' ORDER BY checked,rowid LIMIT ?`, watchPendingLimit)
	if err != nil {
		return cur, nil, nil, err
	}
	for prows.Next() {
		var p watchPending
		if err = prows.Scan(&p.ID, &p.TopicID, &p.Rowid, &p.Added); err != nil {
			prows.Close()
			return cur, nil, nil, err
		}
		pending = append(pending, p)
	}
	if err = prows.Err(); err != nil {
		prows.Close()
		return cur, nil, nil, err
	}
	prows.Close()

	archives := map[string]string{}
	arows, err := s.db.QueryContext(ctx, `SELECT topic_id,archived_at FROM watch_topics`)
	if err != nil {
		return cur, nil, nil, err
	}
	for arows.Next() {
		var id, at string
		if err = arows.Scan(&id, &at); err != nil {
			arows.Close()
			return cur, nil, nil, err
		}
		archives[id] = at
	}
	if err = arows.Err(); err != nil {
		arows.Close()
		return cur, nil, nil, err
	}
	arows.Close()
	return cur, pending, archives, nil
}

// watchTopicPending reports whether a topic still has unresolved streaming or
// incomplete work in the local checkpoint, including rows outside the current
// pending page. Updates from the current batch override the stored state so an
// expired or just-completed row does not delay its archive unnecessarily.
func watchTopicPending(ctx context.Context, db *sql.DB, topicID string, updates map[string]watchMessageUpdate) (bool, error) {
	for _, u := range updates {
		if u.TopicID == topicID && u.State == "pending" {
			return true, nil
		}
	}
	rows, err := db.QueryContext(ctx, `SELECT id FROM watch_messages WHERE topic_id=? AND state='pending'`, topicID)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return false, err
		}
		if u, ok := updates[id]; ok && u.State != "pending" {
			continue
		}
		return true, nil
	}
	return false, rows.Err()
}

func watchEligible(m watchMsg) bool {
	return m.TopicID != "" && len(m.TopicID) <= 256 && safe(m.TopicID) &&
		m.Channel == "public" && m.Recipient == "" && m.PeerTopic == "" && m.PeerDir == "" &&
		(m.SenderType == "user" || m.SenderType == "agent")
}

func watchActor(a Actor) (Actor, bool) {
	if n, err := normalize(a); err == nil {
		return n, true
	}
	if a.Project != "" {
		if n, err := normalize(Actor{Agent: a.Agent}); err == nil {
			return n, true
		}
	}
	if a.Agent != "" {
		if n, err := normalize(Actor{Project: a.Project}); err == nil {
			return n, true
		}
	}
	return Actor{}, false
}

type watchTurn struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type watchCandidate struct {
	meta    watchMsg
	content string
}

type watchGroupKey struct {
	topic   string
	trigger string
	agent   string
}

type watchGroup struct {
	key       watchGroupKey
	trigger   *string
	triggerID string
	replies   []watchCandidate
}

func (s *Store) watchRead(ctx context.Context, cur watchCursor, pending []watchPending, seenArchives map[string]string) (*watchBatch, error) {
	db, err := openWatchAir(s.airPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	qctx, cancel := context.WithTimeout(ctx, watchAirTimeout)
	defer cancel()
	tx, err := db.BeginTx(qctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err = watchAirSchema(qctx, tx); err != nil {
		return nil, err
	}

	b := &watchBatch{}
	now := s.now().UnixMilli()
	effective := cur.rowid
	reset := false
	if effective > 0 {
		var id string
		err = tx.QueryRowContext(qctx, `SELECT id FROM messages WHERE rowid=?`, effective).Scan(&id)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			reset, effective = true, 0
		case err != nil:
			return nil, err
		case watchCursorID(id) != cur.id:
			reset, effective = true, 0
		}
	}

	rows, err := tx.QueryContext(qctx, `SELECT `+watchMetaColumns+` FROM messages
 WHERE rowid>? ORDER BY rowid LIMIT ?`, effective, watchBatchLimit)
	if err != nil {
		return nil, err
	}
	var newRows []watchMsg
	for rows.Next() {
		m, e := scanWatchMsg(rows)
		if e != nil {
			rows.Close()
			return nil, e
		}
		newRows = append(newRows, m)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	moreNew := false
	if len(newRows) == watchBatchLimit {
		var exists int
		if err = tx.QueryRowContext(qctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE rowid>?)`,
			newRows[len(newRows)-1].Rowid).Scan(&exists); err != nil {
			return nil, err
		}
		moreNew = exists != 0
	}
	if len(newRows) > 0 {
		last := newRows[len(newRows)-1]
		b.cursorSet, b.cursorRowid, b.cursorID = true, last.Rowid, watchCursorID(last.ID)
	} else if reset {
		b.cursorSet, b.cursorRowid, b.cursorID = true, 0, ""
	}

	pendingSet := make(map[string]watchPending, len(pending))
	for _, p := range pending {
		pendingSet[p.ID] = p
	}
	metas := make([]watchMsg, 0, len(newRows)+len(pending))
	metaIndex := map[string]int{}
	fromNew := map[string]bool{}
	for _, m := range newRows {
		if _, ok := metaIndex[m.ID]; ok {
			continue
		}
		metaIndex[m.ID] = len(metas)
		metas = append(metas, m)
		fromNew[m.ID] = true
	}
	var missingPending []watchPending
	for _, p := range pending {
		if _, ok := metaIndex[p.ID]; ok {
			continue
		}
		row := tx.QueryRowContext(qctx, `SELECT `+watchMetaColumns+` FROM messages WHERE id=?`, p.ID)
		m, e := scanWatchMsg(row)
		if errors.Is(e, sql.ErrNoRows) {
			missingPending = append(missingPending, p)
			continue
		}
		if e != nil {
			return nil, e
		}
		metaIndex[m.ID] = len(metas)
		metas = append(metas, m)
	}

	known := map[string]bool{}
	if len(metas) > 0 {
		ids := make([]string, len(metas))
		args := make([]any, len(metas))
		for i, m := range metas {
			ids[i], args[i] = m.ID, m.ID
		}
		ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
		krows, e := s.db.QueryContext(ctx, `SELECT id FROM watch_messages WHERE id IN (`+ph+`)`, args...)
		if e != nil {
			return nil, e
		}
		for krows.Next() {
			var id string
			if e = krows.Scan(&id); e != nil {
				krows.Close()
				return nil, e
			}
			known[id] = true
		}
		if e = krows.Err(); e != nil {
			krows.Close()
			return nil, e
		}
		krows.Close()
	}

	updates := map[string]watchMessageUpdate{}
	setUpdate := func(id, topic string, rowid int64, state string) {
		updates[id] = watchMessageUpdate{ID: id, TopicID: topic, Rowid: rowid, State: state, Checked: now, Added: now}
	}
	for _, p := range missingPending {
		setUpdate(p.ID, p.TopicID, p.Rowid, "skipped")
	}

	var candidates []watchCandidate
	for _, m := range metas {
		_, isPending := pendingSet[m.ID]
		if fromNew[m.ID] && known[m.ID] && !isPending {
			// Cursor reset rescan: this id was already handled before.
			continue
		}
		if !watchEligible(m) {
			setUpdate(m.ID, m.TopicID, m.Rowid, "skipped")
			continue
		}
		if m.Status != "complete" {
			added := now
			if isPending && pendingSet[m.ID].Added > 0 {
				added = pendingSet[m.ID].Added
				if now-added > watchPendingTTL.Milliseconds() {
					setUpdate(m.ID, m.TopicID, m.Rowid, "skipped")
					continue
				}
			}
			updates[m.ID] = watchMessageUpdate{ID: m.ID, TopicID: m.TopicID, Rowid: m.Rowid,
				State: "pending", Checked: now, Added: added}
			continue
		}
		var content string
		e := tx.QueryRowContext(qctx, `SELECT content FROM messages WHERE id=?`, m.ID).Scan(&content)
		if errors.Is(e, sql.ErrNoRows) {
			setUpdate(m.ID, m.TopicID, m.Rowid, "skipped")
			continue
		}
		if e != nil {
			return nil, e
		}
		if strings.TrimSpace(content) == "" || len(content) > watchMaxContentBytes {
			setUpdate(m.ID, m.TopicID, m.Rowid, "skipped")
			continue
		}
		candidates = append(candidates, watchCandidate{meta: m, content: content})
	}

	slices.SortFunc(candidates, func(a, b watchCandidate) int {
		if a.meta.Rowid != b.meta.Rowid {
			if a.meta.Rowid < b.meta.Rowid {
				return -1
			}
			return 1
		}
		return strings.Compare(a.meta.ID, b.meta.ID)
	})

	projectCache := map[string]string{}
	projectFor := func(topicID string) (string, error) {
		if v, ok := projectCache[topicID]; ok {
			return v, nil
		}
		var p string
		e := tx.QueryRowContext(qctx, `SELECT p.path FROM topic_projects tp
 JOIN projects p ON p.id=tp.project_id WHERE tp.topic_id=?
 ORDER BY tp.position, tp.added_at, p.id LIMIT 1`, topicID).Scan(&p)
		if errors.Is(e, sql.ErrNoRows) {
			e, p = nil, ""
		}
		if e != nil {
			return "", e
		}
		projectCache[topicID] = p
		return p, nil
	}
	leadCache := map[string]string{}
	leadFor := func(topicID string) (string, error) {
		if v, ok := leadCache[topicID]; ok {
			return v, nil
		}
		var a string
		e := tx.QueryRowContext(qctx, `SELECT lead_agent_id FROM topics WHERE id=?`, topicID).Scan(&a)
		if errors.Is(e, sql.ErrNoRows) {
			e, a = nil, ""
		}
		if e != nil {
			return "", e
		}
		leadCache[topicID] = a
		return a, nil
	}
	lastAgentCache := map[string]string{}
	lastAgentFor := func(topicID string) (string, error) {
		if v, ok := lastAgentCache[topicID]; ok {
			return v, nil
		}
		var a string
		e := tx.QueryRowContext(qctx, `SELECT agent_id FROM messages WHERE topic_id=?
 AND channel='public' AND sender_type='agent' AND agent_id<>''
 AND recipient_agent_id='' AND peer_topic_id='' AND peer_direction='' AND status='complete'
 ORDER BY seq DESC,rowid DESC LIMIT 1`, topicID).Scan(&a)
		if errors.Is(e, sql.ErrNoRows) {
			e, a = nil, ""
		}
		if e != nil {
			return "", e
		}
		lastAgentCache[topicID] = a
		return a, nil
	}

	triggerCache := map[[2]string]*string{}
	triggerFor := func(topicID, id string) (*string, error) {
		key := [2]string{topicID, id}
		if v, ok := triggerCache[key]; ok {
			return v, nil
		}
		var content string
		e := tx.QueryRowContext(qctx, `SELECT content FROM messages
 WHERE id=? AND topic_id=? AND channel='public' AND sender_type='user'
 AND recipient_agent_id='' AND peer_topic_id='' AND peer_direction='' AND status='complete' LIMIT 1`,
			id, topicID).Scan(&content)
		if errors.Is(e, sql.ErrNoRows) {
			triggerCache[key] = nil
			return nil, nil
		}
		if e != nil {
			return nil, e
		}
		if strings.TrimSpace(content) == "" || len(content) > watchMaxContentBytes {
			triggerCache[key] = nil
			return nil, nil
		}
		triggerCache[key] = &content
		return &content, nil
	}
	replyCache := map[string]bool{}
	hasReply := func(topicID, id string) (bool, error) {
		if v, ok := replyCache[id]; ok {
			return v, nil
		}
		var v bool
		e := tx.QueryRowContext(qctx, `SELECT EXISTS(SELECT 1 FROM messages
 WHERE topic_id=? AND trigger_message_id=? AND channel='public' AND sender_type='agent'
 AND recipient_agent_id='' AND peer_topic_id='' AND peer_direction='' LIMIT 1)`, topicID, id).Scan(&v)
		if e != nil {
			return false, e
		}
		replyCache[id] = v
		return v, nil
	}

	candidateIDs := make(map[string]watchMsg, len(candidates))
	for _, c := range candidates {
		candidateIDs[c.meta.ID] = c.meta
	}
	stateByID := map[string]string{}

	groupIdx := map[watchGroupKey]int{}
	var groups []watchGroup
	var userCands []watchCandidate
	for _, c := range candidates {
		if c.meta.SenderType == "user" {
			userCands = append(userCands, c)
			continue
		}
		var trigger *string
		hasTrigger := false
		if c.meta.Trigger != "" {
			t, e := triggerFor(c.meta.TopicID, c.meta.Trigger)
			if e != nil {
				return nil, e
			}
			if t != nil {
				trigger, hasTrigger = t, true
			}
		}
		key := watchGroupKey{topic: c.meta.TopicID, trigger: "\x00" + c.meta.ID, agent: c.meta.AgentID}
		if hasTrigger {
			key.trigger = c.meta.Trigger
		}
		idx, ok := groupIdx[key]
		if !ok {
			idx = len(groups)
			groupIdx[key] = idx
			groups = append(groups, watchGroup{key: key, trigger: trigger, triggerID: c.meta.Trigger})
		}
		groups[idx].replies = append(groups[idx].replies, c)
	}

	for i := range groups {
		g := &groups[i]
		slices.SortFunc(g.replies, func(a, b watchCandidate) int {
			if a.meta.Seq != b.meta.Seq {
				if a.meta.Seq < b.meta.Seq {
					return -1
				}
				return 1
			}
			if a.meta.Rowid != b.meta.Rowid {
				if a.meta.Rowid < b.meta.Rowid {
					return -1
				}
				return 1
			}
			return strings.Compare(a.meta.ID, b.meta.ID)
		})
		proj, e := projectFor(g.key.topic)
		if e != nil {
			return nil, e
		}
		actor, ok := watchActor(Actor{Agent: g.key.agent, Project: proj})
		if !ok || (actor.Agent == "" && actor.Project == "") {
			for _, r := range g.replies {
				stateByID[r.meta.ID] = "skipped"
			}
			continue
		}
		turns := make([]watchTurn, 0, len(g.replies)+1)
		if g.trigger != nil {
			turns = append(turns, watchTurn{Role: "user", Content: *g.trigger})
		}
		for _, r := range g.replies {
			turns = append(turns, watchTurn{Role: "assistant", Content: r.content})
		}
		raw, e := json.Marshal(turns)
		if e != nil || len(raw) == 0 || len(raw) > watchMaxEventBytes {
			for _, r := range g.replies {
				stateByID[r.meta.ID] = "skipped"
			}
			continue
		}
		b.events = append(b.events, watchEvent{TopicID: g.key.topic, Actor: actor,
			Ev: Event{TopicID: g.key.topic, TurnMessages: raw}})
		for _, r := range g.replies {
			stateByID[r.meta.ID] = "done"
		}
		if g.trigger != nil && g.triggerID != "" {
			if _, isCand := candidateIDs[g.triggerID]; isCand {
				stateByID[g.triggerID] = "done"
			}
		}
	}

	for _, c := range userCands {
		id := c.meta.ID
		if stateByID[id] == "done" {
			continue
		}
		hr, e := hasReply(c.meta.TopicID, id)
		if e != nil {
			return nil, e
		}
		if hr {
			stateByID[id] = "skipped"
			continue
		}
		proj, e := projectFor(c.meta.TopicID)
		if e != nil {
			return nil, e
		}
		lead, e := leadFor(c.meta.TopicID)
		if e != nil {
			return nil, e
		}
		actor, ok := watchActor(Actor{Agent: lead, Project: proj})
		if !ok || (actor.Agent == "" && actor.Project == "") {
			stateByID[id] = "skipped"
			continue
		}
		raw, e := json.Marshal([]watchTurn{{Role: "user", Content: c.content}})
		if e != nil || len(raw) == 0 || len(raw) > watchMaxEventBytes {
			stateByID[id] = "skipped"
			continue
		}
		b.events = append(b.events, watchEvent{TopicID: c.meta.TopicID, Actor: actor,
			Ev: Event{TopicID: c.meta.TopicID, TurnMessages: raw}})
		stateByID[id] = "done"
	}

	for id, m := range candidateIDs {
		state := stateByID[id]
		if state == "" {
			state = "skipped"
		}
		updates[id] = watchMessageUpdate{ID: id, TopicID: m.TopicID, Rowid: m.Rowid,
			State: state, Checked: now, Added: now}
	}

	var changedArchives []watchArchiveUpdate
	if !moreNew {
		arows, err := tx.QueryContext(qctx, `SELECT id,archived_at FROM topics WHERE archived_at<>'' ORDER BY id`)
		if err != nil {
			return nil, err
		}
		for arows.Next() {
			var a watchArchiveUpdate
			if err = arows.Scan(&a.TopicID, &a.ArchivedAt); err != nil {
				arows.Close()
				return nil, err
			}
			if seenArchives[a.TopicID] != a.ArchivedAt {
				changedArchives = append(changedArchives, a)
			}
		}
		if err = arows.Err(); err != nil {
			arows.Close()
			return nil, err
		}
		arows.Close()
	}

	for _, a := range changedArchives {
		if a.TopicID == "" || len(a.TopicID) > 256 || !safe(a.TopicID) {
			b.archives = append(b.archives, a)
			continue
		}
		// Do not seal a topic while a final reply/stream for it can still
		// produce an extraction. The unchanged watch_topics row makes the
		// archive retry on the next collection after the pending row settles.
		pendingTopic, e := watchTopicPending(ctx, s.db, a.TopicID, updates)
		if e != nil {
			return nil, e
		}
		if pendingTopic {
			continue
		}
		b.archives = append(b.archives, a)
		proj, e := projectFor(a.TopicID)
		if e != nil {
			return nil, e
		}
		agent := ""
		if proj == "" {
			if agent, e = leadFor(a.TopicID); e != nil {
				return nil, e
			}
			if agent == "" {
				if agent, e = lastAgentFor(a.TopicID); e != nil {
					return nil, e
				}
			}
		}
		actor, ok := watchActor(Actor{Agent: agent, Project: proj})
		if !ok || (actor.Agent == "" && actor.Project == "") {
			if proj != "" {
				if agent, e = leadFor(a.TopicID); e != nil {
					return nil, e
				}
				if agent == "" {
					if agent, e = lastAgentFor(a.TopicID); e != nil {
						return nil, e
					}
				}
				actor, ok = watchActor(Actor{Agent: agent})
			}
		}
		if !ok || (actor.Agent == "" && actor.Project == "") {
			continue
		}
		b.dreams = append(b.dreams, watchDream{Actor: actor,
			Ev: Event{TopicID: a.TopicID, Reason: "archived"}})
	}

	if len(updates) == 0 && len(b.events) == 0 && len(b.dreams) == 0 &&
		len(b.archives) == 0 && !b.cursorSet {
		return nil, nil
	}
	b.messages = make([]watchMessageUpdate, 0, len(updates))
	for _, u := range updates {
		b.messages = append(b.messages, u)
	}
	slices.SortFunc(b.messages, func(a, b watchMessageUpdate) int {
		if a.Rowid != b.Rowid {
			if a.Rowid < b.Rowid {
				return -1
			}
			return 1
		}
		return strings.Compare(a.ID, b.ID)
	})
	return b, nil
}

func (s *Store) watchCommit(ctx context.Context, b *watchBatch) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		for _, m := range b.messages {
			if m.ID == "" || !safe(m.ID) || !safe(m.TopicID) {
				continue
			}
			if _, e := tx.ExecContext(ctx, `INSERT INTO watch_messages(id,topic_id,rowid,state,checked,added)
 VALUES(?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET
 topic_id=excluded.topic_id,rowid=excluded.rowid,state=excluded.state,checked=excluded.checked`,
				m.ID, m.TopicID, m.Rowid, m.State, m.Checked, m.Added); e != nil {
				return e
			}
		}
		if b.cursorSet {
			if e := putWatchState(ctx, tx, "cursor_rowid", strconv.FormatInt(b.cursorRowid, 10)); e != nil {
				return e
			}
			if e := putWatchState(ctx, tx, "cursor_id", b.cursorID); e != nil {
				return e
			}
		}
		for _, ev := range b.events {
			err := s.acceptTx(ctx, tx, "extract", ev.Actor, ev.Ev)
			if errors.Is(err, errInvalid) || errors.Is(err, errDenied) {
				continue
			}
			if err != nil {
				return err
			}
		}
		for _, d := range b.dreams {
			err := s.acceptTx(ctx, tx, "dream", d.Actor, d.Ev)
			if errors.Is(err, errInvalid) || errors.Is(err, errDenied) {
				continue
			}
			if err != nil {
				return err
			}
		}
		for _, a := range b.archives {
			if a.TopicID == "" || !safe(a.TopicID) || !safe(a.ArchivedAt) {
				continue
			}
			if _, e := tx.ExecContext(ctx, `INSERT INTO watch_topics(topic_id,archived_at) VALUES(?,?)
 ON CONFLICT(topic_id) DO UPDATE SET archived_at=excluded.archived_at`, a.TopicID, a.ArchivedAt); e != nil {
				return e
			}
		}
		return nil
	})
}
