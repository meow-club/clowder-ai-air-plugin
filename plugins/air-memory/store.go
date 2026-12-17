package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schema string

func openStore(dir string, model *Model) (*Store, error) {
	if dir == "" {
		return nil, errInvalid
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "memory.sqlite")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	f.Close()
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=busy_timeout(2500)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(8)
	if model == nil {
		model = &Model{}
	}
	s := &Store{db: db, dir: dir, wake: make(chan struct{}, 1), slots: make(chan struct{}, 4), now: time.Now}
	s.model.Store(model)
	var version int
	if _, err = db.Exec("PRAGMA journal_mode=WAL"); err == nil {
		err = db.QueryRow("PRAGMA user_version").Scan(&version)
	}
	if err == nil {
		switch version {
		case 0:
			_, err = db.Exec("BEGIN IMMEDIATE;" + schema + "COMMIT;")
		case 1:
		default:
			err = errors.New("unsupported memory database version")
		}
	}
	if err == nil {
		_, err = db.Exec(watcherSchema)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Acquire the WAL writer before reading any state used for a decision. Readers
// use ordinary deferred snapshots on other connections, including during Dream.
func (s *Store) write(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if _, e = tx.ExecContext(ctx, "UPDATE settings SET value=value WHERE 0"); e != nil {
		return e
	}
	if e = fn(tx); e != nil {
		return e
	}
	return tx.Commit()
}

func digest(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func fingerprint(s string) string {
	// Offline extraction strips terminal punctuation. The forget fence must
	// compare the same sentence regardless of which transport saved it.
	return digest(strings.ToLower(strings.TrimRight(strings.Join(strings.Fields(s), " "), "。.!！?？;；")))
}
func labels(raw []string) ([]string, error) {
	out := []string{}
	for _, x := range raw {
		x = strings.TrimSpace(x)
		if !safe(x) || len(x) > 128 {
			return nil, errInvalid
		}
		if x != "" && !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	if len(out) > 16 {
		return nil, errInvalid
	}
	return out, nil
}

func owner(a Actor, scope string) (string, error) {
	switch scope {
	case "global":
		return "", nil
	case "agent":
		if a.Agent != "" {
			return a.Agent, nil
		}
	case "project":
		if a.Project != "" {
			return a.Project, nil
		}
	}
	return "", errDenied
}

func load(ctx context.Context, db reader, id string) (Memory, error) {
	var data string
	var m Memory
	if e := db.QueryRowContext(ctx, "SELECT payload FROM memories WHERE id=?", id).Scan(&data); e != nil {
		return m, e
	}
	err := json.Unmarshal([]byte(data), &m)
	return m, err
}

// All mutation paths, including rollback, rebuild derived data atomically.
func (s *Store) put(ctx context.Context, tx *sql.Tx, m *Memory) error {
	m.Version++
	data, e := json.Marshal(m)
	if e != nil {
		return e
	}
	_, e = tx.ExecContext(ctx, `INSERT INTO memories(id,scope,owner,kind,text,fingerprint,archived,updated,version,payload)
 VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET
 kind=excluded.kind,text=excluded.text,fingerprint=excluded.fingerprint,archived=excluded.archived,
 updated=excluded.updated,version=excluded.version,payload=excluded.payload`, m.ID, m.Scope, m.Owner, m.Kind, m.Text, fingerprint(m.Text), m.Archived, m.Updated, m.Version, string(data))
	if e != nil {
		return e
	}
	if e = reindex(ctx, tx, *m); e != nil {
		return e
	}
	provider := s.model.Load()
	if provider.EmbeddingURL != "" && provider.EmbeddingModel != "" && m.Archived == "" {
		a := Actor{}
		if m.Scope == "project" {
			a.Project = m.Owner
		} else if m.Scope == "agent" {
			a.Agent = m.Owner
		}
		return s.enqueue(ctx, tx, "embed", a, m.ID, m.Version)
	}
	return nil
}

func (s *Store) save(ctx context.Context, tx *sql.Tx, a Actor, m Memory) (Memory, error) {
	m.Text = strings.TrimSpace(m.Text)
	if m.Text == "" || len(m.Text) > 4096 || len(m.Why) > 1024 || len(m.Key) > 160 ||
		!safe(m.Text) || !safe(m.Why) || !safe(m.Topic) || !safe(m.Key) {
		return Memory{}, errInvalid
	}
	var e error
	if m.Tags, e = labels(m.Tags); e != nil {
		return Memory{}, e
	}
	if m.Entities, e = labels(m.Entities); e != nil {
		return Memory{}, e
	}
	m.Entities = union(m.Entities, m.Tags)
	if m.ID != "" {
		old, e := load(ctx, tx, m.ID)
		if e != nil || old.Archived != "" {
			return Memory{}, errDenied
		}
		if m.Scope != "" && m.Scope != old.Scope {
			return Memory{}, errDenied
		}
		m.Scope = old.Scope
		if o, e := owner(a, m.Scope); e != nil || o != old.Owner {
			return Memory{}, errDenied
		}
		if m.Kind == "" {
			m.Kind = old.Kind
		}
		m.Version = old.Version
		m.Topic = old.Topic
	}
	if m.Kind == "" {
		m.Kind = "fact"
	}
	if !slices.Contains(kinds, m.Kind) {
		return Memory{}, errInvalid
	}
	if m.Scope == "" {
		m.Scope = "project"
		if slices.Contains(kinds[:3], m.Kind) {
			m.Scope = "global"
		}
	}
	if m.Owner, e = owner(a, m.Scope); e != nil {
		return Memory{}, e
	}
	m.Project = ""
	if m.ID == "" {
		if m.Source == "turn.after" {
			// An old queued extraction must not revive an explicitly forgotten fact.
			var erased int
			if e = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM memories WHERE scope=? AND owner=? AND fingerprint=? AND archived='forgotten')", m.Scope, m.Owner, fingerprint(m.Text)).Scan(&erased); e != nil {
				return Memory{}, e
			}
			if erased > 0 {
				return Memory{}, errInvalid
			}
			// A delayed retry can finish after the user has already corrected
			// the same attribute. Do not turn completion order into chronology.
			if m.Key != "" {
				var stale bool
				e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM memories
				    WHERE scope=? AND owner=? AND kind=? AND archived=''
				    AND json_extract(payload,'$.key')=? AND json_extract(payload,'$.observation')>?)`,
					m.Scope, m.Owner, m.Kind, m.Key, m.Observation).Scan(&stale)
				if e != nil {
					return Memory{}, e
				}
				if stale {
					return Memory{}, errInvalid
				}
			}
		}
		var id string
		e = tx.QueryRowContext(ctx, "SELECT id FROM memories WHERE scope=? AND owner=? AND kind=? AND fingerprint=? AND archived=''", m.Scope, m.Owner, m.Kind, fingerprint(m.Text)).Scan(&id)
		if e == nil {
			old, e := load(ctx, tx, id)
			if e != nil {
				return Memory{}, e
			}
			old.Strength++
			old.Observation = max(old.Observation, m.Observation)
			old.Tags = union(old.Tags, m.Tags)
			old.Entities = union(old.Entities, m.Entities)
			if m.Why != "" {
				old.Why = m.Why
			}
			if old.Key == "" {
				old.Key = m.Key
			}
			m = old
		} else if e == sql.ErrNoRows {
			m.ID = uuid.NewString()
		} else {
			return Memory{}, e
		}
	}
	m.Updated = s.now().UnixMilli()
	m.Strength = max(1, m.Strength)
	if e = s.put(ctx, tx, &m); e != nil {
		return Memory{}, e
	}
	return m, nil
}

func union(x, y []string) []string {
	v := slices.Clone(x)
	for _, t := range y {
		if len(v) < 16 && !slices.Contains(v, t) {
			v = append(v, t)
		}
	}
	return v
}

func (s *Store) Save(ctx context.Context, a Actor, in Input) (m Memory, err error) {
	a, err = s.Identity(ctx, a, in.Project)
	if err != nil {
		return m, err
	}
	err = s.write(ctx, func(tx *sql.Tx) error {
		if e := register(ctx, tx, a); e != nil {
			return e
		}
		var e error
		m, e = s.save(ctx, tx, a, Memory{Input: in, Source: "manual"})
		return e
	})
	return
}
func register(ctx context.Context, tx *sql.Tx, a Actor) error {
	if e := check(ctx, tx, a); e != nil {
		return e
	}
	_, e := tx.ExecContext(ctx, "INSERT OR IGNORE INTO actors VALUES(?,?)", a.Agent, a.Project)
	return e
}

func (s *Store) Forget(ctx context.Context, a Actor, id string) error {
	a, e := normalize(a)
	if e != nil {
		return e
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		if e := check(ctx, tx, a); e != nil {
			return e
		}
		m, e := load(ctx, tx, id)
		if e != nil || m.Archived != "" {
			return errDenied
		}
		if o, e := owner(a, m.Scope); e != nil || o != m.Owner {
			return errDenied
		}
		m.Archived = "forgotten"
		return s.put(ctx, tx, &m)
	})
}

func scanMemories(rows *sql.Rows) ([]Memory, error) {
	defer rows.Close()
	out := []Memory{}
	for rows.Next() {
		var b []byte
		var m Memory
		if e := rows.Scan(&b); e != nil {
			return nil, e
		}
		if e := json.Unmarshal(b, &m); e != nil {
			return nil, e
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) Search(ctx context.Context, a Actor, q Query) ([]Memory, error) {
	return s.search(ctx, a, q, 0, false, true)
}

func (s *Store) search(ctx context.Context, a Actor, q Query, offset int, archived, remote bool) ([]Memory, error) {
	a, e := s.Identity(ctx, a, q.Project)
	if e != nil {
		return nil, e
	}
	if q.Limit == 0 {
		q.Limit = 10
	}
	if q.Limit < 1 || q.Limit > 50 || offset < 0 || offset > 1000000 || len(q.Tags) > 16 || len(q.Query) > 8192 ||
		(q.Kind != "" && !slices.Contains(kinds, q.Kind)) || !slices.Contains([]string{"", "all", "project", "agent", "global"}, q.Scope) {
		return nil, errInvalid
	}
	q.Query = strings.TrimSpace(q.Query)
	var dense []float32
	provider := s.model.Load()
	if e = check(ctx, s.db, a); e == errDenied {
		return []Memory{}, nil
	} else if e != nil {
		return nil, e
	}
	if remote && q.Query != "" && safe(q.Query) && provider.EmbeddingURL != "" && provider.EmbeddingModel != "" {
		c, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
		dense, _ = s.embed(c, provider, q.Query)
		cancel()
	}
	tx, e := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	var out []Memory
	if q.Query != "" && !archived {
		limit := q.Limit
		q.Limit += offset
		out, e = hybrid(ctx, tx, a, q, dense, provider.vectorID())
		if e == nil {
			out = out[min(offset, len(out)):min(offset+limit, len(out))]
		}
	} else {
		cond, args := visible(a, q)
		if archived {
			cond = strings.Replace(cond, "m.archived=''", "m.archived<>''", 1)
		}
		if q.Query != "" {
			cond += " AND instr(lower(m.text),lower(?))>0"
			args = append(args, q.Query)
		}
		rows, err := tx.QueryContext(ctx, "SELECT m.payload FROM memories m WHERE "+cond+" ORDER BY m.updated DESC,m.rowid DESC LIMIT ? OFFSET ?", append(args, q.Limit, offset)...)
		if err != nil {
			return nil, err
		}
		out, e = scanMemories(rows)
	}
	if e != nil {
		return nil, e
	}
	tx.Rollback()
	// A grant may have changed during a slow model request or snapshot.
	if e = check(ctx, s.db, a); e == errDenied {
		return []Memory{}, nil
	} else if e != nil {
		return nil, e
	}
	if out == nil {
		out = []Memory{}
	}
	return out, nil
}
