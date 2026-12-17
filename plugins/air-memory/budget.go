package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

var errBudget = errors.New("budget exhausted")

func (s *Store) config(ctx context.Context, r reader) (Config, error) {
	c := Config{true, true, "deepseek-flash", "", 32000, 180000, 30}
	var b []byte
	e := r.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='config'").Scan(&b)
	if e == sql.ErrNoRows {
		return c, nil
	}
	if e != nil {
		return c, e
	}
	e = json.Unmarshal(b, &c)
	return c, e
}
func (s *Store) setConfig(ctx context.Context, c Config) error {
	if c.IdleMinutes < 1 || c.IdleMinutes > 10080 || c.Hourly < 0 || c.Daily < 0 ||
		c.Hourly > 1000000000 || c.Daily > 1000000000 || strings.TrimSpace(c.ExtractModel) == "" ||
		len(c.ExtractModel) > 120 || len(c.DreamModel) > 120 || !safe(c.ExtractModel) || !safe(c.DreamModel) {
		return errInvalid
	}
	b, _ := json.Marshal(c)
	return s.write(ctx, func(tx *sql.Tx) error {
		if _, e := tx.ExecContext(ctx, "INSERT OR REPLACE INTO settings VALUES('config',?)", string(b)); e != nil {
			return e
		}
		for k, on := range map[string]bool{"extract": c.Extract, "dream": c.Dream} {
			if !on {
				if _, e := tx.ExecContext(ctx, "DELETE FROM jobs WHERE kind=?", k); e != nil {
					return e
				}
			}
		}
		return nil
	})
}

type Usage struct {
	Hour int `json:"hour"`
	Day  int `json:"day"`
}

func usage(ctx context.Context, r reader, t time.Time) (Usage, error) {
	var u Usage
	e := r.QueryRowContext(ctx, `SELECT COALESCE(MAX(CASE WHEN bucket=? THEN tokens END),0),
 COALESCE(MAX(CASE WHEN bucket=? THEN tokens END),0) FROM budget`, t.UTC().Format("2006010215"), t.UTC().Format("20060102")).Scan(&u.Hour, &u.Day)
	return u, e
}

// Reserve a conservative prompt + maximum completion before sending. No
// refunds on timeout: the provider may already have charged the request.
func (s *Store) reserve(ctx context.Context, n int) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		c, e := s.config(ctx, tx)
		if e != nil {
			return e
		}
		now := s.now().UTC()
		u, e := usage(ctx, tx, now)
		if e != nil {
			return e
		}
		if n <= 0 || n+u.Hour > c.Hourly || n+u.Day > c.Daily {
			return errBudget
		}
		_, e = tx.ExecContext(ctx, `INSERT INTO budget VALUES(?,?),(?,?)
 ON CONFLICT(bucket) DO UPDATE SET tokens=tokens+excluded.tokens`, now.Format("2006010215"), n, now.Format("20060102"), n)
		return e
	})
}
func (s *Store) embed(ctx context.Context, provider *Model, text string) ([]float32, error) {
	if e := s.reserve(ctx, len(text)+32); e != nil {
		return nil, e
	}
	return provider.Embed(ctx, text)
}
