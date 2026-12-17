package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"testing"
)

func hybridStore(t *testing.T) *Store {
	t.Helper()
	dir, err := filepath.Abs(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s, err := openStore(dir, &Model{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.db.Close() })
	return s
}

func hybridProject(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestHybridTokenizeAndCosine(t *testing.T) {
	got := tokenize("Go语言, 你好 World42")
	for _, want := range []string{"go", "语", "言", "语言", "你", "好", "你好", "world42"} {
		if !slices.Contains(got, want) {
			t.Fatalf("tokenize missing %q in %v", want, got)
		}
	}
	if slices.Contains(got, "go语言") {
		t.Fatalf("tokens must not glue English and Han: %v", got)
	}
	if score := cosineText("Go 语言 编码", "go 语言 编码"); score < 0.999 {
		t.Fatalf("identical text cosine = %v, want 1", score)
	}
	if score := cosineText("苹果", "香蕉"); score != 0 {
		t.Fatalf("unrelated cosine = %v, want 0", score)
	}
	if score := cosineText("喜欢猫咪", "猫咪很可爱"); score <= 0 || score >= 1 {
		t.Fatalf("partial cosine = %v, want between 0 and 1", score)
	}
	if score := cosineText("", "anything"); score != 0 {
		t.Fatalf("empty cosine = %v, want 0", score)
	}
}

func TestHybridSearchExpansionAndVisibility(t *testing.T) {
	ctx := context.Background()
	s := hybridStore(t)
	project := hybridProject(t)
	actor := Actor{Agent: "agent-a", Project: project}

	a, err := s.Save(ctx, actor, Input{
		Text: "使用 Go 语言编写 SQLite 查询", Kind: "fact", Scope: "project",
		Tags: []string{"golang", "sqlite"},
	})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Save(ctx, actor, Input{
		Text: "完全不同的无关键词内容", Kind: "fact", Scope: "project",
		Tags: []string{"golang"},
	})
	if err != nil {
		t.Fatal(err)
	}
	c, err := s.Save(ctx, actor, Input{
		Text: "完全无关的其他记录", Kind: "fact", Scope: "project",
		Tags: []string{"unrelated"},
	})
	if err != nil {
		t.Fatal(err)
	}

	// A second project shares the same entity text but must stay invisible.
	otherProject := hybridProject(t)
	otherActor := Actor{Agent: "agent-b", Project: otherProject}
	secret, err := s.Save(ctx, otherActor, Input{
		Text: "SQLite 机密 project", Kind: "fact", Scope: "project",
		Tags: []string{"golang", "sqlite"},
	})
	if err != nil {
		t.Fatal(err)
	}

	res, err := s.Search(ctx, actor, Query{Query: "SQLite", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, len(res))
	for i, m := range res {
		ids[i] = m.ID
	}
	if len(res) < 2 || res[0].ID != a.ID {
		t.Fatalf("search order = %v, want A first then expanded B", ids)
	}
	if !slices.Contains(ids, b.ID) {
		t.Fatalf("entity-expanded memory B missing from %v", ids)
	}
	if slices.Contains(ids, c.ID) || slices.Contains(ids, secret.ID) {
		t.Fatalf("unrelated or cross-project memory leaked into %v", ids)
	}

	limited, err := s.Search(ctx, actor, Query{Query: "SQLite", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(limited) != 1 || limited[0].ID != a.ID {
		t.Fatalf("limit 1 = %v, want only A", limited)
	}

	chinese, err := s.Search(ctx, actor, Query{Query: "语言", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(chinese) == 0 || chinese[0].ID != a.ID {
		t.Fatalf("Chinese bigram search missed A: %v", chinese)
	}

	otherRes, err := s.Search(ctx, otherActor, Query{Query: "SQLite", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range otherRes {
		if m.ID == a.ID || m.ID == b.ID {
			t.Fatalf("project A memory leaked to project B: %v", m.ID)
		}
	}
	if len(otherRes) == 0 || otherRes[0].ID != secret.ID {
		t.Fatalf("project B search = %v, want secret first", otherRes)
	}
}

func TestHybridDenseModelGate(t *testing.T) {
	ctx := context.Background()
	s := hybridStore(t)
	project := hybridProject(t)
	actor := Actor{Agent: "agent-a", Project: project}
	a, err := s.Save(ctx, actor, Input{Text: "alpha one", Kind: "fact", Scope: "project", Tags: []string{"x"}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Save(ctx, actor, Input{Text: "beta two", Kind: "fact", Scope: "project", Tags: []string{"y"}})
	if err != nil {
		t.Fatal(err)
	}
	va, _ := json.Marshal([]float32{1, 0})
	vb, _ := json.Marshal([]float32{0, 1})
	if _, err := s.db.ExecContext(ctx, "UPDATE memory_embeddings SET dense=?,model=? WHERE memory_id=?", va, "m1", a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, "UPDATE memory_embeddings SET dense=?,model=? WHERE memory_id=?", vb, "m1", b.ID); err != nil {
		t.Fatal(err)
	}
	run := func(dense []float32, model string) []Memory {
		t.Helper()
		tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		out, err := hybrid(ctx, tx, actor, Query{Query: "gamma", Scope: "project", Limit: 5}, dense, model)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	got := run([]float32{1, 0}, "m1")
	if len(got) != 1 || got[0].ID != a.ID {
		t.Fatalf("dense match = %v, want A only", got)
	}
	got = run([]float32{1, 0}, "m2")
	if len(got) != 0 {
		t.Fatalf("wrong model reused dense vectors: %v", got)
	}
	got = run([]float32{0, 1}, "m1")
	if len(got) != 1 || got[0].ID != b.ID {
		t.Fatalf("dense match = %v, want B only", got)
	}
}

func hybridCount(t *testing.T, s *Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestHybridReindexArchiveAndDenseClear(t *testing.T) {
	ctx := context.Background()
	s := hybridStore(t)
	project := hybridProject(t)
	actor := Actor{Agent: "agent-a", Project: project}
	tags := []string{"t2", "t1"}

	m, err := s.Save(ctx, actor, Input{Text: "old text alpha", Kind: "fact", Scope: "project", Tags: tags})
	if err != nil {
		t.Fatal(err)
	}
	if n := hybridCount(t, s, "SELECT count(*) FROM memory_entities WHERE memory_id=?", m.ID); n != 2 {
		t.Fatalf("entities rows = %d, want 2", n)
	}
	if n := hybridCount(t, s, "SELECT count(*) FROM memory_edges WHERE memory_id=? AND src='t1' AND dst='t2' AND weight=1", m.ID); n != 1 {
		t.Fatalf("ordered edge rows = %d, want 1", n)
	}
	if n := hybridCount(t, s, "SELECT count(*) FROM memories_fts f JOIN memories mm ON mm.rowid=f.rowid WHERE mm.id=?", m.ID); n != 1 {
		t.Fatalf("fts rows = %d, want 1", n)
	}
	var blob []byte
	if err := s.db.QueryRowContext(ctx, "SELECT sparse FROM memory_embeddings WHERE memory_id=?", m.ID).Scan(&blob); err != nil {
		t.Fatal(err)
	}
	var sparse map[string]float64
	if err := json.Unmarshal(blob, &sparse); err != nil {
		t.Fatal(err)
	}
	for _, tok := range []string{"alpha", "t1", "t2"} {
		if sparse[tok] <= 0 {
			t.Fatalf("sparse vector missing %q: %v", tok, sparse)
		}
	}

	dup, err := s.Save(ctx, actor, Input{Text: "old text alpha", Kind: "fact", Scope: "project", Tags: tags})
	if err != nil {
		t.Fatal(err)
	}
	if dup.ID != m.ID || dup.Strength != 2 {
		t.Fatalf("duplicate save = id %s strength %d, want %s/2", dup.ID, dup.Strength, m.ID)
	}
	if n := hybridCount(t, s, "SELECT count(*) FROM memory_edges WHERE memory_id=? AND weight=2", m.ID); n != 1 {
		t.Fatalf("edge weight not refreshed to strength 2: %d", n)
	}
	vec, _ := json.Marshal([]float32{1, 0})
	if _, err := s.db.ExecContext(ctx, "UPDATE memory_embeddings SET dense=?,model='emb' WHERE memory_id=?", vec, m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Save(ctx, actor, Input{Text: "old text alpha", Kind: "fact", Scope: "project", Tags: tags}); err != nil {
		t.Fatal(err)
	}
	var dense []byte
	var model string
	if err := s.db.QueryRowContext(ctx, "SELECT dense,model FROM memory_embeddings WHERE memory_id=?", m.ID).Scan(&dense, &model); err != nil {
		t.Fatal(err)
	}
	if len(dense) == 0 || model != "emb" {
		t.Fatalf("unchanged content dropped dense: len=%d model=%q", len(dense), model)
	}

	if _, err := s.Save(ctx, actor, Input{ID: m.ID, Text: "old text beta", Kind: "fact", Scope: "project", Tags: tags}); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRowContext(ctx, "SELECT dense,model FROM memory_embeddings WHERE memory_id=?", m.ID).Scan(&dense, &model); err != nil {
		t.Fatal(err)
	}
	if len(dense) != 0 || model != "" {
		t.Fatalf("text change kept dense: len=%d model=%q", len(dense), model)
	}

	solo, err := s.Save(ctx, actor, Input{Text: "solo memory", Kind: "fact", Scope: "project", Tags: []string{"only"}})
	if err != nil {
		t.Fatal(err)
	}
	if n := hybridCount(t, s, "SELECT count(*) FROM memory_entities WHERE memory_id=?", solo.ID); n != 1 {
		t.Fatalf("single entity rows = %d, want 1", n)
	}
	if n := hybridCount(t, s, "SELECT count(*) FROM memory_edges WHERE memory_id=?", solo.ID); n != 0 {
		t.Fatalf("single entity produced edges: %d", n)
	}
	if err := s.Forget(ctx, actor, solo.ID); err != nil {
		t.Fatal(err)
	}
	for name, query := range map[string]string{
		"fts":        "SELECT count(*) FROM memories_fts f JOIN memories mm ON mm.rowid=f.rowid WHERE mm.id=?",
		"embeddings": "SELECT count(*) FROM memory_embeddings WHERE memory_id=?",
		"entities":   "SELECT count(*) FROM memory_entities WHERE memory_id=?",
		"edges":      "SELECT count(*) FROM memory_edges WHERE memory_id=?",
	} {
		if n := hybridCount(t, s, query, solo.ID); n != 0 {
			t.Fatalf("archive left %s rows: %d", name, n)
		}
	}
	if n := hybridCount(t, s, "SELECT count(*) FROM memories WHERE id=? AND archived<>''", solo.ID); n != 1 {
		t.Fatalf("archived canonical row missing: %d", n)
	}
}
