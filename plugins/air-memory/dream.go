package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/google/uuid"
)

type change struct {
	Before Memory `json:"before"`
	After  Memory `json:"after"`
	Action string `json:"action"`
}
type run struct {
	ID         string   `json:"id"`
	At         int64    `json:"at"`
	Scope      string   `json:"scope"`
	Owner      string   `json:"owner"`
	Reason     string   `json:"reason"`
	RolledBack bool     `json:"rolledBack"`
	Changes    []change `json:"changes"`
}

func (s *Store) record(ctx context.Context, tx *sql.Tx, scope, owner, reason string, changes []change) error {
	b, e := json.Marshal(changes)
	if e != nil {
		return e
	}
	_, e = tx.ExecContext(ctx, "INSERT INTO dream_runs(id,scope,owner,at,reason,changes) VALUES(?,?,?,?,?,?)",
		uuid.NewString(), scope, owner, s.now().UnixMilli(), reason, string(b))
	return e
}

// Corrections use exactly the same reviewable snapshots and version fence
// as a scheduled run. Never let an extracted claim replace a manual rule.
func (s *Store) correct(ctx context.Context, tx *sql.Tx, fresh Memory) error {
	rows, e := tx.QueryContext(ctx, `SELECT payload FROM memories WHERE scope=? AND owner=? AND kind=?
 AND archived='' AND id<>? AND json_extract(payload,'$.key')=?
 AND json_extract(payload,'$.source')='turn.after'`, fresh.Scope, fresh.Owner, fresh.Kind, fresh.ID, fresh.Key)
	if e != nil {
		return e
	}
	old, e := scanMemories(rows)
	if e != nil || len(old) == 0 {
		return e
	}
	var changes []change
	for _, m := range old {
		prev := m
		m.Archived = "superseded"
		if e = s.put(ctx, tx, &m); e != nil {
			return e
		}
		changes = append(changes, change{prev, m, "superseded"})
	}
	return s.record(ctx, tx, fresh.Scope, fresh.Owner, "correction", changes)
}

func (s *Store) dream(ctx context.Context, j job, ev Event, c Config) error {
	scope, o := "global", ""
	if j.Project != "" {
		scope, o = "project", j.Project
	} else if j.Agent != "" {
		scope, o = "agent", j.Agent
	}
	rows, e := s.db.QueryContext(ctx, `SELECT payload FROM memories WHERE scope=? AND owner=? AND archived=''
 ORDER BY updated DESC,rowid DESC LIMIT 128`, scope, o)
	if e != nil {
		return e
	}
	items, e := scanMemories(rows)
	if e != nil {
		return e
	}
	var proposals []Proposal
	provider := s.model.Load()
	if c.DreamModel != "" && provider.BaseURL != "" && len(items) > 1 {
		batch := items[:min(24, len(items))]
		if e = s.reserve(ctx, estimateTokens(Event{}, batch)); e != nil {
			return e
		}
		proposals, e = provider.Dream(ctx, c.DreamModel, batch)
		if e != nil {
			return e
		}
	}
	edits := consolidate(items, proposals)
	return s.finish(ctx, j, func(tx *sql.Tx) error {
		for i := range edits {
			edit := &edits[i]
			current, e := load(ctx, tx, edit.Before.ID)
			if e != nil {
				return e
			}
			if current.Version != edit.Before.Version {
				return errors.New("snapshot changed")
			}
			if e = s.put(ctx, tx, &edit.After); e != nil {
				return e
			}
		}
		return s.record(ctx, tx, scope, o, ev.Reason, edits)
	})
}

var polarity = regexp.MustCompile(`(?i)不|未|禁止|避免|取消|弃用|禁用|关闭|\b(no|not|never|avoid|disable|without)\b|[0-9]+(\.[0-9]+)*`)
var keyed = regexp.MustCompile(`^([^:=：\n]{2,48})\s*[:=：]\s*[^:=：\n]+$`)

func attribute(m Memory) string {
	if m.Key != "" {
		return m.Key
	}
	switch m.Kind {
	case "rule", "preference", "fact":
		if parts := keyed.FindStringSubmatch(m.Text); len(parts) > 0 {
			return strings.ToLower(strings.TrimSpace(parts[1]))
		}
	}
	return ""
}

// Newest first, within one ACL only. No model-supplied SQL, replacement
// text or IDs outside this snapshot are accepted.
func consolidate(items []Memory, hints []Proposal) []change {
	next := slices.Clone(items)
	actions := make([]string, len(items))
	vectors := make([]map[string]float64, len(items))
	flags := make([][]string, len(items))
	keys := make([]string, len(items))
	for i, item := range items {
		vectors[i] = sparseOf(tokenize(item.Text))
		flags[i] = polarity.FindAllString(item.Text, -1)
		keys[i] = attribute(item)
	}
	for i, m := range items {
		for k := 0; k < i; k++ {
			n := next[k]
			if n.Archived != "" || n.Kind != m.Kind || n.Scope != m.Scope || n.Owner != m.Owner {
				continue
			}
			if m.Source == "manual" && n.Source != "manual" {
				continue
			}
			same := keys[i] != "" && keys[i] == keys[k]
			hint := ""
			for _, p := range hints {
				if p.Older == m.ID && p.Newer == n.ID {
					hint = p.Reason
					break
				}
			}
			score := cosineMaps(vectors[i], vectors[k])
			stable := slices.Equal(flags[i], flags[k])
			switch {
			case stable && hint != "superseded" && (score >= 0.91 || hint == "duplicate" && score >= 0.55):
				next[i].Archived = "duplicate"
				actions[i] = "duplicate"
				next[k].Tags = union(n.Tags, m.Tags)
				next[k].Entities = union(n.Entities, m.Entities)
				next[k].Strength += m.Strength
				actions[k] = "merge"
			case same || hint == "superseded" && score > 0.5 && m.Kind != "episode":
				next[i].Archived = "superseded"
				actions[i] = "superseded"
			}
			if actions[i] != "" {
				break
			}
		}
	}
	// Mine co-occurrences across distinct source topics. Store the recurring
	// concept pair on one supporting memory rather than fabricating a new fact.
	type pair struct{ x, y string }
	topics := map[pair]map[string]bool{}
	witness := map[pair]int{}
	for i, m := range next {
		if m.Archived != "" || m.Topic == "" {
			continue
		}
		labels := slices.Sorted(slices.Values(m.Entities))
		for k, x := range labels {
			for _, y := range labels[:k] {
				p := pair{y, x}
				if topics[p] == nil {
					topics[p] = map[string]bool{}
					witness[p] = i
				}
				topics[p][m.Topic] = true
			}
		}
	}
	for p, set := range topics {
		i := witness[p]
		if len(set) >= 3 && next[i].Strength < len(set) {
			next[i].Strength = len(set)
			if actions[i] == "" {
				actions[i] = "pattern"
			}
		}
	}
	edits := []change{}
	for i, a := range actions {
		if a != "" {
			edits = append(edits, change{items[i], next[i], a})
		}
	}
	return edits
}

func (s *Store) rollback(ctx context.Context, a Actor, id string) error {
	a, e := normalize(a)
	if e != nil {
		return e
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		if e := check(ctx, tx, a); e != nil {
			return e
		}
		var scope, o string
		var b []byte
		e := tx.QueryRowContext(ctx, "SELECT scope,owner,changes FROM dream_runs WHERE id=? AND rolled_back=0", id).Scan(&scope, &o, &b)
		if e != nil {
			return errDenied
		}
		if key, e := owner(a, scope); e != nil || key != o {
			return errDenied
		}
		var changes []change
		if e = json.Unmarshal(b, &changes); e != nil {
			return e
		}
		for _, v := range changes {
			m, e := load(ctx, tx, v.After.ID)
			if e != nil || m.Version != v.After.Version {
				return errors.New("memory changed after dream")
			}
			restored := v.Before
			restored.Version = m.Version
			if e = s.put(ctx, tx, &restored); e != nil {
				return e
			}
		}
		_, e = tx.ExecContext(ctx, "UPDATE dream_runs SET rolled_back=1 WHERE id=?", id)
		return e
	})
}
