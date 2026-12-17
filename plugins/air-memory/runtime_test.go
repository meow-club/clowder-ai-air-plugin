package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func (b *lockedBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Len()
}

func TestResolvePathsAndAirDSN(t *testing.T) {
	t.Run("data dir precedence", func(t *testing.T) {
		first := filepath.Join(t.TempDir(), "first")
		second := filepath.Join(t.TempDir(), "second")
		third := filepath.Join(t.TempDir(), "third")
		t.Setenv("AIR_MEMORY_DATA_DIR", first)
		t.Setenv("CLOWDER_PLUGIN_DATA_DIR", second)
		t.Setenv("DATA_DIR", third)
		if got, err := resolveDataDir(); err != nil || got != first {
			t.Fatalf("AIR_MEMORY_DATA_DIR: %q %v", got, err)
		}
		t.Setenv("AIR_MEMORY_DATA_DIR", "")
		if got, err := resolveDataDir(); err != nil || got != second {
			t.Fatalf("CLOWDER_PLUGIN_DATA_DIR: %q %v", got, err)
		}
		t.Setenv("CLOWDER_PLUGIN_DATA_DIR", "")
		if got, err := resolveDataDir(); err != nil || got != third {
			t.Fatalf("DATA_DIR: %q %v", got, err)
		}
		t.Setenv("DATA_DIR", "")
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
		t.Setenv("AppData", filepath.Join(home, "appdata"))
		got, err := resolveDataDir()
		if err != nil || !strings.HasSuffix(filepath.ToSlash(got), "/clowder/plugins-data/air-memory") {
			t.Fatalf("default data dir: %q %v", got, err)
		}
	})

	t.Run("air path precedence and off", func(t *testing.T) {
		explicit := filepath.Join(t.TempDir(), "explicit.db")
		clowderData := filepath.Join(t.TempDir(), "clowder.db")
		t.Setenv("AIR_MEMORY_AIR_DB", "off")
		t.Setenv("CLOWDER_DATA_PATH", clowderData)
		if got := resolveAirPath(); got != "" {
			t.Fatalf("off must disable Air DB, got %q", got)
		}
		t.Setenv("AIR_MEMORY_AIR_DB", " OFF ")
		if got := resolveAirPath(); got != "" {
			t.Fatalf("off (case/space) must disable Air DB, got %q", got)
		}
		t.Setenv("AIR_MEMORY_AIR_DB", explicit)
		if got := resolveAirPath(); got != explicit {
			t.Fatalf("explicit Air DB must win: %q", got)
		}
		t.Setenv("AIR_MEMORY_AIR_DB", "")
		if got := resolveAirPath(); got != clowderData {
			t.Fatalf("CLOWDER_DATA_PATH fallback: %q", got)
		}
		t.Setenv("CLOWDER_DATA_PATH", "")
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		want := filepath.Join(home, ".clowder-l", "clowder.db")
		if got := resolveAirPath(); got != want {
			t.Fatalf("default Air DB: got %q want %q", got, want)
		}
	})

	t.Run("read only dsn is escaped and query only", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "air db #1", "clowder.db")
		dsn, err := airReadOnlyDSN(p)
		if err != nil {
			t.Fatal(err)
		}
		const query = "mode=ro&_busy_timeout=2000&_pragma=busy_timeout(2000)&_pragma=query_only(1)"
		if !strings.HasPrefix(dsn, "file://") || !strings.HasSuffix(dsn, "?"+query) {
			t.Fatalf("unexpected read-only DSN: %s", dsn)
		}
		if strings.Contains(dsn, "air db #1") || !strings.Contains(dsn, "air%20db%20%231") {
			t.Fatalf("path was not URL-escaped: %s", dsn)
		}
	})
}

func openFakeAirDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	slash := filepath.ToSlash(abs)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	u := url.URL{Scheme: "file", Path: slash, RawQuery: "_pragma=busy_timeout(2000)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`
CREATE TABLE projects(id TEXT PRIMARY KEY, name TEXT NOT NULL, path TEXT NOT NULL UNIQUE, created_at TEXT NOT NULL);
CREATE TABLE topics(id TEXT PRIMARY KEY);
CREATE TABLE topic_projects(
  topic_id TEXT NOT NULL, project_id TEXT NOT NULL,
  position INTEGER NOT NULL DEFAULT 0, added_at TEXT NOT NULL,
  PRIMARY KEY(topic_id, project_id)
);`); err != nil {
		db.Close()
		t.Fatal(err)
	}
	return db
}

func TestTopicProjectLookupReadOnly(t *testing.T) {
	t.Setenv("AIR_MEMORY_AIR_DB", "off")
	base := filepath.Join(t.TempDir(), "air db #1")
	fake := filepath.Join(base, "clowder.db")
	db := openFakeAirDB(t, fake)
	path := func(name string) string { return filepath.Join(base, "projects", name) }
	for id, name := range map[string]string{
		"pa": "A", "pb": "B", "pc": "C", "pd": "D", "pe": "E", "pf": "F",
	} {
		if _, err := db.Exec("INSERT INTO projects VALUES(?,?,?,?)", id, name, path(name), "2026-01-01"); err != nil {
			t.Fatal(err)
		}
	}
	for _, topic := range []string{"t1", "t2", "t3"} {
		if _, err := db.Exec("INSERT INTO topics VALUES(?)", topic); err != nil {
			t.Fatal(err)
		}
	}
	links := []struct {
		topic, project string
		pos            int
		added          string
	}{
		{"t1", "pa", 1, "2026-01-01"},
		{"t1", "pb", 0, "2026-03-01"},
		{"t2", "pc", 0, "2026-03-01"},
		{"t2", "pd", 0, "2026-02-01"},
		{"t3", "pe", 0, "2026-01-01"},
		{"t3", "pf", 0, "2026-01-01"},
	}
	for _, l := range links {
		if _, err := db.Exec("INSERT INTO topic_projects VALUES(?,?,?,?)", l.topic, l.project, l.pos, l.added); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ topic, want string }{
		{"t1", path("B")},
		{"t2", path("D")},
		{"t3", path("E")},
		{"unknown", ""},
	} {
		got, err := lookupTopicProject(t.Context(), fake, tc.topic)
		if err != nil || got != tc.want {
			t.Fatalf("lookup %s: got %q err=%v want %q", tc.topic, got, err, tc.want)
		}
	}
	if got, err := lookupTopicProject(t.Context(), fake, ""); err != nil || got != "" {
		t.Fatalf("empty topic: %q %v", got, err)
	}

	// The DSN itself must reject writes and must never create a missing file.
	dsn, err := airReadOnlyDSN(fake)
	if err != nil {
		t.Fatal(err)
	}
	ro, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ro.Exec("UPDATE projects SET path='mutated' WHERE id='pa'"); err == nil {
		t.Fatal("read-only Air DSN accepted a write")
	}
	ro.Close()
	rows, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	var p string
	if err := rows.QueryRow("SELECT path FROM projects WHERE id='pa'").Scan(&p); err != nil || p != path("A") {
		t.Fatalf("Air DB changed or unreadable: %q %v", p, err)
	}
	rows.Close()

	missing := filepath.Join(t.TempDir(), "missing.db")
	start := time.Now()
	if got, err := lookupTopicProject(t.Context(), missing, "t1"); err == nil || got != "" {
		t.Fatalf("missing Air DB must fail without result: %q %v", got, err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("missing Air DB did not fail fast: %v", time.Since(start))
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("lookup created a missing Air DB: %v", err)
	}

	corrupt := filepath.Join(t.TempDir(), "corrupt.db")
	if err := os.WriteFile(corrupt, []byte("not a sqlite database"), 0600); err != nil {
		t.Fatal(err)
	}
	start = time.Now()
	if got, err := lookupTopicProject(t.Context(), corrupt, "t1"); err == nil || got != "" {
		t.Fatalf("corrupt Air DB must fail without result: %q %v", got, err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("corrupt Air DB did not fail fast: %v", time.Since(start))
	}

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if got, err := lookupTopicProject(canceled, fake, "t1"); err == nil || got != "" {
		t.Fatalf("canceled lookup: %q %v", got, err)
	}
}

func TestConfiguredActorBindingAndTopicFallback(t *testing.T) {
	t.Setenv("AIR_MEMORY_AIR_DB", "off")
	project := filepath.Join(t.TempDir(), "Project Direct")
	fallbackProject := filepath.Join(t.TempDir(), "Project From Topic")
	fake := filepath.Join(t.TempDir(), "air.db")
	db := openFakeAirDB(t, fake)
	if _, err := db.Exec("INSERT INTO projects VALUES('p1','P1',?,'2026-01-01')", fallbackProject); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO topics VALUES('topic-1')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO topic_projects VALUES('topic-1','p1',0,'2026-01-01')"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	t.Setenv("CLOWDER_AGENT_ID", "agent-x")
	t.Setenv("CLOWDER_PROJECT_PATH", project)
	t.Setenv("CLOWDER_TOPIC_ID", "topic-1")
	wantDirect, err := normalize(Actor{Agent: "agent-x", Project: project})
	if err != nil {
		t.Fatal(err)
	}
	// A configured project must win over the topic fallback, even if the Air DB is unreadable.
	s := &Store{airPath: filepath.Join(t.TempDir(), "unreadable.db")}
	got, err := configuredActor(t.Context(), s)
	if err != nil || got != wantDirect {
		t.Fatalf("direct env identity: got %+v err=%v want %+v", got, err, wantDirect)
	}

	t.Setenv("CLOWDER_PROJECT_PATH", "")
	s.airPath = fake
	wantTopic, err := normalize(Actor{Agent: "agent-x", Project: fallbackProject})
	if err != nil {
		t.Fatal(err)
	}
	got, err = configuredActor(t.Context(), s)
	if err != nil || got != wantTopic {
		t.Fatalf("topic fallback: got %+v err=%v want %+v", got, err, wantTopic)
	}

	// Unknown topic or disabled Air DB leaves project empty and cannot be widened later.
	t.Setenv("CLOWDER_TOPIC_ID", "missing-topic")
	got, err = configuredActor(t.Context(), s)
	if err != nil || got.Agent != "agent-x" || got.Project != "" {
		t.Fatalf("unknown topic: %+v %v", got, err)
	}
	if _, err = s.Identity(t.Context(), got, project); err != errDenied {
		t.Fatalf("empty project must not accept a project override: %v", err)
	}
	t.Setenv("CLOWDER_TOPIC_ID", "topic-1")
	disabled := &Store{airPath: ""}
	got, err = configuredActor(t.Context(), disabled)
	if err != nil || got.Project != "" {
		t.Fatalf("disabled Air DB must not resolve topic: %+v %v", got, err)
	}
	missing := &Store{airPath: filepath.Join(t.TempDir(), "missing.db")}
	if got, err = configuredActor(t.Context(), missing); err != nil || got.Project != "" {
		t.Fatalf("missing Air DB must not resolve topic: %+v %v", got, err)
	}

	// An invalid configured project fails closed and never falls back to Air.
	t.Setenv("CLOWDER_PROJECT_PATH", "relative/project")
	if _, err = configuredActor(t.Context(), s); err == nil {
		t.Fatal("relative configured project must be rejected")
	}
	t.Setenv("CLOWDER_PROJECT_PATH", project)
	t.Setenv("CLOWDER_AGENT_ID", "bad\nagent")
	if _, err = configuredActor(t.Context(), s); err == nil {
		t.Fatal("control characters in agent must be rejected")
	}
}

type roundTripClient struct {
	t    *testing.T
	base string
	http *http.Client
}

func (c roundTripClient) do(method, path, key, origin, body string, headers map[string]string) (*http.Response, []byte) {
	c.t.Helper()
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, c.base+path, rdr)
	if err != nil {
		c.t.Fatal(err)
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	return resp, data
}

func (c roundTripClient) mcp(key string, headers map[string]string, tool string, args object) mcpToolResult {
	c.t.Helper()
	payload, err := json.Marshal(object{
		"jsonrpc": "2.0", "method": "tools/call", "id": 1,
		"params": object{"name": "memory_" + tool, "arguments": args},
	})
	if err != nil {
		c.t.Fatal(err)
	}
	resp, data := c.do("POST", "/mcp", key, "", string(payload), headers)
	if resp.StatusCode != 200 {
		c.t.Fatalf("/mcp status=%d body=%s", resp.StatusCode, data)
	}
	var rpc struct {
		Result mcpToolResult `json:"result"`
		Error  *rpcError     `json:"error"`
	}
	if err := json.Unmarshal(data, &rpc); err != nil || rpc.Error != nil || len(rpc.Result.Content) != 1 {
		c.t.Fatalf("bad rpc response: %s", data)
	}
	return rpc.Result
}

func TestRunMainServeEndToEnd(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "memory data")
	project := filepath.Join(t.TempDir(), "Air Project")
	t.Setenv("AIR_MEMORY_DATA_DIR", dir)
	t.Setenv("AIR_MEMORY_AIR_DB", "off")
	t.Setenv("CLOWDER_AGENT_ID", "serve-agent")
	t.Setenv("CLOWDER_PROJECT_PATH", project)
	t.Setenv("CLOWDER_TOPIC_ID", "ignored-topic")
	t.Setenv("PORT", "0")
	var stdout, stderr lockedBuffer
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- runMainIO(ctx, []string{"serve-ui"}, strings.NewReader(""), &stdout, &stderr)
	}()
	stopped := false
	stop := func() error {
		if stopped {
			return nil
		}
		stopped = true
		cancel()
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			t.Fatal("serve did not stop after cancel")
			return nil
		}
	}
	defer func() {
		if !stopped {
			_ = stop()
		}
	}()

	urlPattern := regexp.MustCompile(`http://127\.0\.0\.1:\d+/ui/`)
	deadline := time.Now().Add(5 * time.Second)
	var bannerURL string
	for bannerURL == "" {
		select {
		case err := <-done:
			stopped = true
			t.Fatalf("serve exited early: %v stderr=%q", err, stderr.String())
		default:
		}
		bannerURL = urlPattern.FindString(stderr.String())
		if bannerURL == "" {
			if time.Now().After(deadline) {
				t.Fatalf("serve did not print address: stderr=%q", stderr.String())
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	base := strings.TrimSuffix(bannerURL, "/ui/")
	if !strings.HasPrefix(bannerURL, "http://127.0.0.1:") {
		t.Fatalf("unexpected banner URL: %q", bannerURL)
	}

	adminRaw, err := os.ReadFile(filepath.Join(dir, "admin.token"))
	if err != nil {
		t.Fatal(err)
	}
	hostRaw, err := os.ReadFile(filepath.Join(dir, "host.token"))
	if err != nil {
		t.Fatal(err)
	}
	admin, host := strings.TrimSpace(string(adminRaw)), strings.TrimSpace(string(hostRaw))
	if len(admin) != 64 || len(host) != 64 || admin == host {
		t.Fatalf("tokens are not independent 64-char secrets")
	}
	if strings.Contains(stderr.String(), admin) || strings.Contains(stderr.String(), host) {
		t.Fatal("server log leaked a token")
	}

	client := roundTripClient{t: t, base: base, http: &http.Client{
		Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}

	// /ui/ is the only page entry; root and /ui redirect with their query.
	for _, tc := range []struct{ path, location string }{
		{"/", "/ui/"},
		{"/?theme=dark", "/ui/?theme=dark"},
		{"/ui", "/ui/"},
	} {
		resp, _ := client.do("GET", tc.path, "", "", "", nil)
		if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != tc.location {
			t.Fatalf("redirect %s: status=%d location=%q", tc.path, resp.StatusCode, resp.Header.Get("Location"))
		}
	}
	resp, page := client.do("GET", "/ui/", "", "", "", nil)
	if resp.StatusCode != 200 || !bytes.Contains(page, []byte("长期记忆")) {
		t.Fatalf("/ui/ failed: %d %s", resp.StatusCode, page)
	}
	csp := resp.Header.Get("Content-Security-Policy")
	if !strings.Contains(csp, "frame-ancestors 'none'") || resp.Header.Get("X-Frame-Options") != "DENY" ||
		resp.Header.Get("X-Content-Type-Options") != "nosniff" || resp.Header.Get("Cache-Control") != "no-store" ||
		resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("missing standalone UI isolation headers: %v", resp.Header)
	}
	resp, asset := client.do("GET", "/ui/app.js", "", "", "", nil)
	if resp.StatusCode != 200 || len(asset) == 0 || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("relative UI asset failed: %d", resp.StatusCode)
	}

	// Host isolation: only 127.0.0.1 is served.
	hostReq, err := http.NewRequest("GET", base+"/ui/", nil)
	if err != nil {
		t.Fatal(err)
	}
	hostReq.Host = "localhost:1234"
	hostResp, err := client.http.Do(hostReq)
	if err != nil {
		t.Fatal(err)
	}
	hostResp.Body.Close()
	if hostResp.StatusCode != 403 {
		t.Fatalf("non-loopback Host accepted: %d", hostResp.StatusCode)
	}

	// /mcp accepts only the host token, rejects browser Origin, and uses bound identity.
	for _, tc := range []struct {
		key, origin string
		want        int
	}{
		{"", "", 403},
		{admin, "", 403},
		{"wrong-token", "", 403},
		{host, base, 403},
		{host, "null", 403},
	} {
		resp, _ := client.do("POST", "/mcp", tc.key, tc.origin, `{}`, nil)
		if resp.StatusCode != tc.want {
			t.Fatalf("/mcp key=%q origin=%q status=%d want=%d", tc.key, tc.origin, resp.StatusCode, tc.want)
		}
	}
	forged := map[string]string{
		"X-Clowder-Agent-ID":     "forged-agent",
		"X-Clowder-Project-Path": filepath.Join(t.TempDir(), "forged"),
		"X-Clowder-Topic-ID":     "forged-topic",
	}
	ctxResult := client.mcp(host, forged, "context", object{})
	var contextDoc struct {
		Identity Actor `json:"identity"`
	}
	if err := json.Unmarshal([]byte(ctxResult.Content[0].Text), &contextDoc); err != nil {
		t.Fatal(err)
	}
	wantActor, err := normalize(Actor{Agent: "serve-agent", Project: project})
	if err != nil {
		t.Fatal(err)
	}
	if contextDoc.Identity != wantActor {
		t.Fatalf("forged headers changed bound identity: %+v want %+v", contextDoc.Identity, wantActor)
	}
	saved := client.mcp(host, forged, "save", object{"text": "serve e2e memory", "scope": "project", "tags": []string{"e2e"}})
	var savedMemory Memory
	if err := json.Unmarshal([]byte(saved.Content[0].Text), &savedMemory); err != nil || savedMemory.ID == "" || savedMemory.Owner != wantActor.Project {
		t.Fatalf("save failed: %s %v", saved.Content[0].Text, err)
	}
	forgedSearch := client.mcp(host, forged, "search", object{
		"query": "serve e2e", "project": forged["X-Clowder-Project-Path"],
	})
	if !forgedSearch.IsError || !strings.Contains(forgedSearch.Content[0].Text, "denied") {
		t.Fatalf("forged project was not denied: %+v", forgedSearch)
	}

	// /api requires the separate admin token and enforces same-origin only.
	for _, tc := range []struct {
		key, origin string
		want        int
	}{
		{"", "", 401},
		{host, "", 401},
		{"wrong-token", "", 401},
		{admin, "http://example.invalid", 403},
		{admin, "null", 403},
	} {
		resp, _ := client.do("POST", "/api/state", tc.key, tc.origin, `{}`, nil)
		if resp.StatusCode != tc.want {
			t.Fatalf("/api/state key=%q origin=%q status=%d want=%d", tc.key, tc.origin, resp.StatusCode, tc.want)
		}
	}
	resp, body := client.do("POST", "/api/state", admin, base, `{}`, nil)
	if resp.StatusCode != 200 || resp.Header.Get("Access-Control-Allow-Origin") != "" || len(body) == 0 {
		t.Fatalf("same-origin admin failed: %d %q %s", resp.StatusCode, resp.Header.Get("Access-Control-Allow-Origin"), body)
	}
	cliResp, cliBody := client.do("POST", "/api/cli", admin, base, `{"agent":"serve-agent","project":"`+strings.ReplaceAll(project, `\`, `\\`)+`"}`, nil)
	if cliResp.StatusCode != 200 {
		t.Fatalf("/api/cli failed: %d %s", cliResp.StatusCode, cliBody)
	}
	var cliDoc map[string]string
	if err := json.Unmarshal(cliBody, &cliDoc); err != nil || cliDoc["air"] == "" || cliDoc["claude"] == "" || cliDoc["codex"] == "" || cliDoc["antigravity"] == "" {
		t.Fatalf("incomplete /api/cli response: %s %v", cliBody, err)
	}
	for _, hook := range []string{"/hooks/turn.before", "/hooks/turn.after", "/hooks/topic.sealed"} {
		for _, key := range []string{"", host} {
			resp, _ := client.do("POST", hook, key, "", `{}`, nil)
			if resp.StatusCode != 404 {
				t.Fatalf("removed hook %s still active (key=%q): %d", hook, key, resp.StatusCode)
			}
		}
	}

	if err := stop(); err != nil {
		t.Fatalf("serve stop error: %v", err)
	}
	if stdout.Len() != 0 {
		t.Fatalf("serve polluted stdout: %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), bannerURL) {
		t.Fatalf("serve banner missing from stderr: %q", stderr.String())
	}
}

func TestRunMainStdioEndToEndAndWorkerLifecycle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "stdio data")
	project := filepath.Join(t.TempDir(), "Stdio Project")
	t.Setenv("AIR_MEMORY_DATA_DIR", dir)
	t.Setenv("AIR_MEMORY_AIR_DB", "off")
	t.Setenv("CLOWDER_AGENT_ID", "stdio-agent")
	t.Setenv("CLOWDER_PROJECT_PATH", project)
	t.Setenv("CLOWDER_TOPIC_ID", "")
	actor, err := normalize(Actor{Agent: "stdio-agent", Project: project})
	if err != nil {
		t.Fatal(err)
	}

	// Queue an offline extraction before stdio starts. Only the stdio worker
	// consumes it, proving stdio holds and runs the background worker.
	s, err := openStore(dir, &Model{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.db.Close() })
	ev := Event{
		TopicID:      "topic-stdio",
		TurnMessages: json.RawMessage(`[{"role":"user","content":"I prefer green tea."}]`),
	}
	if err := s.accept(t.Context(), "extract", actor, ev); err != nil {
		t.Fatal(err)
	}

	pr, pw := io.Pipe()
	var stdout, stderr lockedBuffer
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- runMainIO(ctx, []string{"stdio"}, pr, &stdout, &stderr)
	}()
	stopped := false
	waitDone := func() error {
		if stopped {
			return nil
		}
		stopped = true
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			t.Fatal("stdio did not exit after EOF")
			return nil
		}
	}
	defer func() {
		if !stopped {
			_ = pw.Close()
			_ = waitDone()
		}
	}()

	deadline := time.Now().Add(5 * time.Second)
	var extracted int
	for {
		if err := s.db.QueryRow("SELECT count(*) FROM memories WHERE archived='' AND instr(lower(text),'green')>0").Scan(&extracted); err != nil {
			t.Fatal(err)
		}
		if extracted > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("stdio worker did not consume queued extraction (stderr=%q)", stderr.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	lockPath := filepath.Join(dir, "worker.lock")
	lockProbe, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if tryLock(lockProbe) == nil {
		lockProbe.Close()
		t.Fatal("stdio did not hold the worker lock")
	}
	lockProbe.Close()

	request := `{"jsonrpc":"2.0","method":"tools/call","params":{"name":"memory_search","arguments":{"query":"green"}},"id":7}`
	if _, err := io.WriteString(pw, request+"\n"); err != nil {
		t.Fatal(err)
	}
	if err := pw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := waitDone(); err != nil {
		t.Fatalf("stdio returned error: %v", err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stdio polluted stderr: %q", stderr.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("stdio wrote non-protocol output: %q", stdout.String())
	}
	var rpc struct {
		ID     json.RawMessage `json:"id"`
		Result mcpToolResult   `json:"result"`
		Error  *rpcError       `json:"error"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &rpc); err != nil || rpc.Error != nil || string(rpc.ID) != "7" {
		t.Fatalf("bad stdio response: %s %v", lines[0], err)
	}
	var hits []Memory
	if err := json.Unmarshal([]byte(rpc.Result.Content[0].Text), &hits); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, m := range hits {
		if strings.Contains(strings.ToLower(m.Text), "green tea") && m.Owner == actor.Project && m.Source == "turn.after" {
			found = true
		}
	}
	if !found {
		t.Fatalf("stdio search missed worker-extracted memory: %s", rpc.Result.Content[0].Text)
	}
	var jobState string
	if err := s.db.QueryRow("SELECT state FROM jobs").Scan(&jobState); err != nil || jobState != "done" {
		t.Fatalf("queued extraction job state=%q err=%v", jobState, err)
	}
	lockAfter, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := tryLock(lockAfter); err != nil {
		lockAfter.Close()
		t.Fatalf("worker lock leaked after EOF: %v", err)
	}
	lockAfter.Close()
}

func TestRunMainStdioEOFCancelsWaitingWorker(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "stdio cancel")
	project := filepath.Join(t.TempDir(), "Cancel Project")
	t.Setenv("AIR_MEMORY_DATA_DIR", dir)
	t.Setenv("AIR_MEMORY_AIR_DB", "off")
	t.Setenv("CLOWDER_AGENT_ID", "cancel-agent")
	t.Setenv("CLOWDER_PROJECT_PATH", project)
	t.Setenv("CLOWDER_TOPIC_ID", "")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(dir, "worker.lock")
	holder, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := tryLock(holder); err != nil {
		holder.Close()
		t.Fatal(err)
	}
	defer holder.Close()
	var stdout, stderr lockedBuffer
	start := time.Now()
	if err := runMainIO(t.Context(), []string{"stdio"}, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("stdio EOF: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("EOF did not cancel waiting worker promptly: %v", elapsed)
	}
	if stdout.Len() != 0 || stderr.Len() != 0 {
		t.Fatalf("stdio EOF polluted output: stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
	probe, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if tryLock(probe) == nil {
		probe.Close()
		t.Fatal("lock was released while holder was still alive")
	}
	probe.Close()
}

func TestConfigRuntimeIdentityRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "roundtrip data")
	pinnedProject := filepath.Join(t.TempDir(), "Pinned Project")
	dynamicProject := filepath.Join(t.TempDir(), "Dynamic Project")
	pinned := Actor{Agent: "cfg-agent", Project: pinnedProject}
	t.Setenv("AIR_MEMORY_AIR_DB", "off")
	t.Setenv("AIR_MEMORY_DATA_DIR", dir)
	absDir, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}

	for _, format := range []string{"air", "claude", "antigravity", "codex"} {
		t.Run(format, func(t *testing.T) {
			raw, err := formatMCPConfig(format, pinned, dir)
			if err != nil {
				t.Fatal(err)
			}
			var env map[string]string
			switch format {
			case "air":
				env = decodeAirConfig(t, raw).Env
			case "claude", "antigravity":
				env = decodeJSONMCPConfig(t, raw).MCPServers["air-memory"].Env
			case "codex":
				_, _, env = parseCodexMCPConfig(t, raw)
			}
			// Simulate a parent agent that injects dynamic identity. Config env
			// overrides it only for the pinned formats.
			t.Setenv("CLOWDER_AGENT_ID", "dynamic-agent")
			t.Setenv("CLOWDER_PROJECT_PATH", dynamicProject)
			t.Setenv("CLOWDER_TOPIC_ID", "")
			for key, value := range env {
				t.Setenv(key, value)
			}
			if env["AIR_MEMORY_DATA_DIR"] != absDir || env["AIR_MEMORY_AIR_DB"] != "off" {
				t.Fatalf("config env lost safe overrides: %v", env)
			}
			request := `{"jsonrpc":"2.0","method":"tools/call","params":{"name":"memory_context","arguments":{}},"id":1}` + "\n"
			var stdout, stderr lockedBuffer
			if err := runMainIO(t.Context(), []string{"stdio"}, strings.NewReader(request), &stdout, &stderr); err != nil {
				t.Fatal(err)
			}
			if stderr.Len() != 0 {
				t.Fatalf("stdio stderr: %q", stderr.String())
			}
			lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
			if len(lines) != 1 {
				t.Fatalf("unexpected stdio output: %q", stdout.String())
			}
			var rpc struct {
				Result mcpToolResult `json:"result"`
			}
			if err := json.Unmarshal([]byte(lines[0]), &rpc); err != nil || rpc.Result.Content[0].Type != "text" {
				t.Fatalf("bad context response: %s %v", lines[0], err)
			}
			var doc struct {
				Identity Actor `json:"identity"`
			}
			if err := json.Unmarshal([]byte(rpc.Result.Content[0].Text), &doc); err != nil {
				t.Fatal(err)
			}
			if format == "air" {
				want, err := normalize(Actor{Agent: "dynamic-agent", Project: dynamicProject})
				if err != nil {
					t.Fatal(err)
				}
				if doc.Identity != want {
					t.Fatalf("Air config should inherit dynamic identity: got %+v want %+v", doc.Identity, want)
				}
			} else {
				want, err := normalize(pinned)
				if err != nil {
					t.Fatal(err)
				}
				if doc.Identity != want {
					t.Fatalf("%s config should pin identity: got %+v want %+v", format, doc.Identity, want)
				}
			}
		})
	}
}

func TestRunMainStdioRejectsInvalidIdentity(t *testing.T) {
	t.Setenv("AIR_MEMORY_DATA_DIR", t.TempDir())
	t.Setenv("AIR_MEMORY_AIR_DB", "off")
	t.Setenv("CLOWDER_AGENT_ID", "agent")
	t.Setenv("CLOWDER_PROJECT_PATH", "relative/project")
	var stdout, stderr lockedBuffer
	if err := runMainIO(t.Context(), []string{"stdio"}, strings.NewReader(""), &stdout, &stderr); err == nil {
		t.Fatal("stdio accepted relative configured project")
	}
	if stdout.Len() != 0 {
		t.Fatalf("invalid identity wrote stdout: %q", stdout.String())
	}
}

func TestRunMainStdioTopicProjectFallback(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "topic fallback")
	project := filepath.Join(t.TempDir(), "Air Topic Project")
	fake := filepath.Join(t.TempDir(), "fake air topic.db")
	db := openFakeAirDB(t, fake)
	if _, err := db.Exec("INSERT INTO projects VALUES('p1','P1',?,'2026-01-01')", project); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO topics VALUES('topic-e2e')"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO topic_projects VALUES('topic-e2e','p1',0,'2026-01-01')"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AIR_MEMORY_DATA_DIR", dir)
	t.Setenv("AIR_MEMORY_AIR_DB", fake)
	t.Setenv("CLOWDER_AGENT_ID", "topic-agent")
	t.Setenv("CLOWDER_PROJECT_PATH", "")
	t.Setenv("CLOWDER_TOPIC_ID", "topic-e2e")
	request := `{"jsonrpc":"2.0","method":"tools/call","params":{"name":"memory_context","arguments":{}},"id":1}` + "\n"
	var stdout, stderr lockedBuffer
	if err := runMainIO(t.Context(), []string{"stdio"}, strings.NewReader(request), &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("stdio stderr: %q", stderr.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("unexpected stdio output: %q", stdout.String())
	}
	var rpc struct {
		Result mcpToolResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &rpc); err != nil || len(rpc.Result.Content) != 1 {
		t.Fatalf("bad context response: %s %v", lines[0], err)
	}
	var doc struct {
		Identity Actor `json:"identity"`
	}
	if err := json.Unmarshal([]byte(rpc.Result.Content[0].Text), &doc); err != nil {
		t.Fatal(err)
	}
	want, err := normalize(Actor{Agent: "topic-agent", Project: project})
	if err != nil {
		t.Fatal(err)
	}
	if doc.Identity != want {
		t.Fatalf("stdio topic fallback identity: got %+v want %+v", doc.Identity, want)
	}

	t.Setenv("AIR_MEMORY_DATA_DIR", filepath.Join(t.TempDir(), "unknown topic"))
	t.Setenv("CLOWDER_TOPIC_ID", "missing-topic")
	search := `{"jsonrpc":"2.0","method":"tools/call","params":{"name":"memory_search","arguments":{"query":"x","project":` +
		strings.TrimSpace(string(mustJSON(t, project))) + `}},"id":2}` + "\n"
	var unknownOut, unknownErr lockedBuffer
	if err := runMainIO(t.Context(), []string{"stdio"}, strings.NewReader(search), &unknownOut, &unknownErr); err != nil {
		t.Fatal(err)
	}
	if unknownErr.Len() != 0 {
		t.Fatalf("unknown-topic stderr: %q", unknownErr.String())
	}
	lines = strings.Split(strings.TrimSpace(unknownOut.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("unexpected unknown-topic output: %q", unknownOut.String())
	}
	if err := json.Unmarshal([]byte(lines[0]), &rpc); err != nil || len(rpc.Result.Content) != 1 ||
		!rpc.Result.IsError || !strings.Contains(rpc.Result.Content[0].Text, "denied") {
		t.Fatalf("unknown topic widened a project request: %s", lines[0])
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestAPITokenAndMCPAuthMatrix(t *testing.T) {
	s := hybridStore(t)
	a := Actor{"matrix-agent", filepath.Join(t.TempDir(), "Matrix Project")}
	base := testServiceAs(t, s, a)
	h := service{store: s, adminKey: "owner", hostKey: "host", actor: a}.handler()
	// Request-scoped header values must never be able to choose identity.
	req, err := http.NewRequest("POST", base+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","method":"tools/call","params":{"name":"memory_context","arguments":{}},"id":1}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer host")
	req.Header.Set("X-Clowder-Agent-ID", "forged")
	req.Header.Set("X-Clowder-Project-Path", filepath.Join(t.TempDir(), "forged"))
	req.Header.Set("X-Clowder-Role", "admin")
	w := &responseRecorder{}
	h.ServeHTTP(w, req)
	if w.code != 200 {
		t.Fatalf("mcp auth matrix status=%d", w.code)
	}
	var want = fmt.Sprintf(`\"agent\":\"matrix-agent\"`)
	if !strings.Contains(w.body.String(), want) {
		t.Fatalf("context did not report bound actor: %s", w.body.String())
	}
}

type responseRecorder struct {
	header http.Header
	body   bytes.Buffer
	code   int
}

func (r *responseRecorder) Header() http.Header {
	if r.header == nil {
		r.header = http.Header{}
	}
	return r.header
}

func (r *responseRecorder) WriteHeader(code int) { r.code = code }
func (r *responseRecorder) Write(p []byte) (int, error) {
	if r.code == 0 {
		r.code = 200
	}
	return r.body.Write(p)
}
