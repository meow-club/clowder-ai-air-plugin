package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode"
)

// Apply before serialization (including the job payload), and again to model
// output. A secret-looking fact is discarded as a whole, never partially indexed.
var secret = regexp.MustCompile(`(?i)(-----[\w ]*private key|\b(?:sk|rk|pk|xox[baprs])-[a-z0-9_-]{6,}|\b(?:gh[pousr]_|github_pat_|glpat-|AKIA|ASIA|AIza|npm_|hf_|sk_live_|sk_test_|ya29\.)[a-z0-9_-]{8,}|\beyJ[\w-]+\.[\w-]+\.[\w-]+|[a-z]+://[^ /:@]+:[^ /@]+@|\b(?:bearer|basic)\s+\S+|(?:token|api[-_ ]?key|secret|private[-_ ]?key|access[-_ ]?key|password|passwd|pwd|authorization|cookie|密码|密钥|令牌)["' ]*\s*(?:[:=：]|is\s|为|是|\s)\s*\S+|\b[A-Z_][A-Z_0-9]{2,}=["']?[^\s]+)`)

var opaque = regexp.MustCompile(`\b[0-9a-zA-Z_+-]{40,}={0,2}`)

func safeID(s string) bool { return !secret.MatchString(s) && !strings.ContainsRune(s, 0) }
func safe(s string) bool {
	if !safeID(s) {
		return false
	}
	for _, v := range opaque.FindAllString(s, -1) {
		if strings.IndexFunc(v, unicode.IsDigit) >= 0 && strings.IndexFunc(v, unicode.IsLetter) >= 0 {
			return false
		}
	}
	return true
}

var envName = regexp.MustCompile(`^[A-Z_][A-Z_0-9]{2,}$`)

func sanitize(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	var visit func(any, int) any
	visit = func(x any, depth int) any {
		if depth > 12 {
			return nil
		}
		switch t := x.(type) {
		case string:
			if !safe(t) {
				return "[redacted]"
			}
		case []any:
			for i, item := range t {
				t[i] = visit(item, depth+1)
			}
		case map[string]any:
			for k, item := range t {
				if !safe(k+": value") || strings.EqualFold(k, "env") || strings.EqualFold(k, "environment") || envName.MatchString(k) {
					delete(t, k)
					continue
				}
				t[k] = visit(item, depth+1)
			}
		}
		return x
	}
	b, _ := json.Marshal(visit(v, 0))
	return b
}

func projectKey(p string) string {
	if p == "" {
		return ""
	}
	p = filepath.Clean(p)
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p
}

func normalize(a Actor) (Actor, error) {
	if len(a.Agent) > 128 || len(a.Project) > 2048 || !safe(a.Agent) || !safeID(a.Project) ||
		strings.IndexFunc(a.Agent, unicode.IsControl) >= 0 || strings.IndexFunc(a.Project, unicode.IsControl) >= 0 ||
		(a.Project != "" && !filepath.IsAbs(a.Project)) || strings.TrimSpace(a.Agent) != a.Agent {
		return Actor{}, errInvalid
	}
	a.Project = projectKey(a.Project)
	return a, nil
}

func (s *Store) Identity(_ context.Context, a Actor, requested string) (Actor, error) {
	a, err := normalize(a)
	if err != nil || requested != "" && projectKey(requested) != a.Project {
		return Actor{}, errDenied
	}
	return a, nil
}

type reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func check(ctx context.Context, db reader, a Actor) error {
	var n int
	err := db.QueryRowContext(ctx, "SELECT count(*) FROM revoked WHERE (scope='project' AND owner=?) OR (scope='agent' AND owner=?)", a.Project, a.Agent).Scan(&n)
	if err != nil {
		return err
	}
	if n != 0 {
		return errDenied
	}
	return nil
}

func visible(a Actor, q Query) (string, []any) {
	cond := "(m.scope='global' OR (m.scope='project' AND m.owner=?) OR (m.scope='agent' AND m.owner=?)) AND m.archived=''"
	args := []any{projectKey(a.Project), a.Agent}
	if q.Scope != "" && q.Scope != "all" {
		cond += " AND m.scope=?"
		args = append(args, q.Scope)
	}
	if q.Kind != "" {
		cond += " AND m.kind=?"
		args = append(args, q.Kind)
	}
	for _, tag := range q.Tags {
		cond += " AND EXISTS (SELECT 1 FROM json_each(m.payload,'$.tags') WHERE value=?)"
		args = append(args, tag)
	}
	return cond, args
}

func (s *Store) revoke(ctx context.Context, scope, owner string, revoke bool) error {
	col := "agent"
	if scope == "project" {
		if !filepath.IsAbs(owner) {
			return errInvalid
		}
		col = "project"
		owner = projectKey(owner)
	} else if scope != "agent" {
		return errInvalid
	}
	if owner == "" || !safeID(owner) {
		return errInvalid
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		if !revoke {
			_, e := tx.ExecContext(ctx, "DELETE FROM revoked WHERE scope=? AND owner=?", scope, owner)
			return e
		}
		if _, e := tx.ExecContext(ctx, "INSERT OR IGNORE INTO revoked VALUES(?,?)", scope, owner); e != nil {
			return e
		}
		// Invalidate leases too. Granting access later cannot resurrect pending jobs.
		_, e := tx.ExecContext(ctx, "DELETE FROM jobs WHERE "+col+"=?", owner)
		return e
	})
}
