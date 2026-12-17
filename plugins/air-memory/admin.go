package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"strconv"
	"strings"
)

type request struct {
	Actor
	Query    string `json:"query"`
	Kind     string `json:"kind"`
	Scope    string `json:"scope"`
	Owner    string `json:"owner"`
	Revoked  bool   `json:"revoked"`
	Archived bool   `json:"archived"`
	ID       string `json:"id"`
	Input    Input  `json:"input"`
	Offset   int    `json:"offset"`
	Limit    int    `json:"limit"`
}

type object = map[string]any

func (s *Store) admin(ctx context.Context, action string, b []byte) (any, error) {
	if action == "provider" {
		return object{"ok": true}, s.configureProvider(b)
	}
	if action == "config" {
		var c Config
		if json.Unmarshal(b, &c) != nil {
			return nil, errInvalid
		}
		return object{"ok": true}, s.setConfig(ctx, c)
	}
	var r request
	if json.Unmarshal(b, &r) != nil {
		return nil, errInvalid
	}
	a, e := normalize(r.Actor)
	if e != nil {
		return nil, e
	}
	switch action {
	case "state":
		return s.state(ctx)
	case "identity":
		return a, nil
	case "revoke":
		return object{"ok": true}, s.revoke(ctx, r.Scope, r.Owner, r.Revoked)
	case "list":
		return s.search(ctx, a, Query{Query: r.Query, Kind: r.Kind, Scope: r.Scope, Limit: r.Limit}, r.Offset, r.Archived, false)
	case "save":
		return s.Save(ctx, a, r.Input)
	case "forget":
		return object{"ok": true}, s.Forget(ctx, a, r.ID)
	case "rollback":
		return object{"ok": true}, s.rollback(ctx, a, r.ID)
	}
	if e = check(ctx, s.db, a); e != nil {
		return nil, e
	}
	switch action {
	case "cli":
		return s.cli(a)
	case "runs", "graph":
		v, e := s.inspect(ctx, a, action)
		if e != nil {
			return nil, e
		}
		return v, check(ctx, s.db, a)
	}
	return nil, errInvalid
}

func (s *Store) state(ctx context.Context) (object, error) {
	cfg, e := s.config(ctx, s.db)
	if e != nil {
		return nil, e
	}
	u, e := usage(ctx, s.db, s.now())
	if e != nil {
		return nil, e
	}
	var count, failed int
	if e = s.db.QueryRowContext(ctx, "SELECT count(*) FILTER(WHERE state IN ('queued','running')),count(*) FILTER(WHERE state='failed') FROM jobs").Scan(&count, &failed); e != nil {
		return nil, e
	}
	actors, revoked := []Actor{}, []object{}
	rows, e := s.db.QueryContext(ctx, "SELECT 0,agent,project FROM actors UNION ALL SELECT 1,scope,owner FROM revoked")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	for rows.Next() {
		var typ int
		var x, y string
		if e = rows.Scan(&typ, &x, &y); e != nil {
			return nil, e
		}
		if typ == 0 {
			actors = append(actors, Actor{x, y})
		} else {
			revoked = append(revoked, object{"scope": x, "owner": y})
		}
	}
	m := s.model.Load()
	return object{"config": cfg, "provider": object{"base": m.BaseURL, "embedding": m.EmbeddingURL, "model": m.EmbeddingModel, "external": externalConfig()},
		"modelReady": m.BaseURL != "", "embeddingReady": m.EmbeddingURL != "" && m.EmbeddingModel != "", "queue": count, "failed": failed, "usage": u, "actors": actors, "revoked": revoked}, rows.Err()
}

func (s *Store) inspect(ctx context.Context, a Actor, action string) ([]object, error) {
	var rows *sql.Rows
	var e error
	if action == "graph" {
		cond, args := visible(a, Query{})
		rows, e = s.db.QueryContext(ctx, `SELECT src,dst,sum(weight) AS n FROM memory_edges
   JOIN memories m ON m.id=memory_id WHERE `+cond+" GROUP BY src,dst ORDER BY n DESC,src,dst LIMIT 80", args...)
	} else {
		rows, e = s.db.QueryContext(ctx, `SELECT id,at,scope,owner,reason,changes,rolled_back FROM dream_runs
    WHERE scope='global' OR (scope='project' AND owner=?) OR (scope='agent' AND owner=?) ORDER BY at DESC,rowid DESC LIMIT 50`, a.Project, a.Agent)
	}
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	out := []object{}
	for rows.Next() {
		if action == "graph" {
			var from, to string
			var weight int
			if e = rows.Scan(&from, &to, &weight); e != nil {
				return nil, e
			}
			out = append(out, object{"from": from, "to": to, "weight": weight})
		} else {
			var v run
			var raw []byte
			if e = rows.Scan(&v.ID, &v.At, &v.Scope, &v.Owner, &v.Reason, &raw, &v.RolledBack); e != nil {
				return nil, e
			}
			if e = json.Unmarshal(raw, &v.Changes); e != nil {
				return nil, e
			}
			changes := []object{}
			for _, ch := range v.Changes {
				after := ch.After.Text
				if ch.After.Archived != "" {
					after = "已归档"
				} else if ch.Before.Strength != ch.After.Strength {
					after += " · 权重 " + strconv.Itoa(ch.After.Strength)
				}
				changes = append(changes, object{"id": ch.Before.ID, "action": ch.Action, "before": ch.Before.Text, "after": after})
			}
			out = append(out, object{"id": v.ID, "at": v.At, "scope": v.Scope, "owner": v.Owner, "reason": v.Reason, "rolledBack": v.RolledBack, "changes": changes})
		}
	}
	return out, rows.Err()
}

func (s *Store) cli(a Actor) (object, error) {
	bin, e := os.Executable()
	if e != nil {
		return nil, e
	}
	env := map[string]string{"CLOWDER_PLUGIN_DATA_DIR": s.dir, "CLOWDER_PROJECT_PATH": a.Project, "CLOWDER_AGENT_ID": a.Agent}
	raw, e := json.MarshalIndent(object{"mcpServers": object{"air-memory": object{"command": bin, "args": []string{"stdio"}, "env": env}}}, "", "  ")
	if e != nil {
		return nil, e
	}
	var toml strings.Builder
	toml.WriteString("[mcp_servers.air-memory]\ncommand = ")
	v, _ := json.Marshal(bin)
	toml.Write(v)
	toml.WriteString("\nargs = [\"stdio\"]\n[mcp_servers.air-memory.env]\n")
	for _, key := range []string{"CLOWDER_PLUGIN_DATA_DIR", "CLOWDER_PROJECT_PATH", "CLOWDER_AGENT_ID"} {
		b, _ := json.Marshal(env[key])
		toml.WriteString(key + " = " + string(b) + "\n")
	}
	return object{"claude": string(raw), "antigravity": string(raw), "codex": toml.String()}, nil
}
