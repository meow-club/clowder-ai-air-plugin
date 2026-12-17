package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func token(dir, name string) (string, error) {
	path := filepath.Join(dir, name+".token")
	b, e := os.ReadFile(path)
	if e == nil {
		key := strings.TrimSpace(string(b))
		if len(key) != 64 {
			return "", errInvalid
		}
		return key, nil
	}
	if !os.IsNotExist(e) {
		return "", e
	}
	raw := make([]byte, 32)
	if _, e = rand.Read(raw); e != nil {
		return "", e
	}
	key := hex.EncodeToString(raw)
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return "", e
	}
	_, e = f.WriteString(key)
	if closeErr := f.Close(); closeErr != nil {
		return "", closeErr
	}
	return key, e
}

func loadModel(dir string) (*Model, error) {
	var m Model
	// Air launches with a minimal environment. A local operator may provide a
	// private model.json. No API secrets in SQLite, CLI config, logs or the UI.
	path := filepath.Join(dir, "model.json")
	b, e := os.ReadFile(path)
	if e == nil {
		if json.Unmarshal(b, &m) != nil {
			return nil, errors.New("invalid model.json")
		}
	} else if !os.IsNotExist(e) {
		return nil, e
	}
	if url := os.Getenv("AIR_MEMORY_BASE_URL"); url != "" {
		m.BaseURL = url
		m.APIKey = os.Getenv("AIR_MEMORY_API_KEY")
	}
	if url := os.Getenv("AIR_MEMORY_EMBEDDING_URL"); url != "" {
		m.EmbeddingURL = url
		m.EmbeddingKey = os.Getenv("AIR_MEMORY_EMBEDDING_KEY")
		m.EmbeddingModel = os.Getenv("AIR_MEMORY_EMBEDDING_MODEL")
	}
	if validateModel(&m) != nil {
		return nil, errInvalid
	}
	return &m, nil
}

// resolveDataDir prefers the standalone memory directory and keeps the old
// host-provided variables as compatibility fallbacks.
func resolveDataDir() (string, error) {
	for _, key := range []string{"AIR_MEMORY_DATA_DIR", "CLOWDER_PLUGIN_DATA_DIR", "DATA_DIR"} {
		if v := os.Getenv(key); strings.TrimSpace(v) != "" {
			return v, nil
		}
	}
	root, e := os.UserConfigDir()
	if e != nil {
		return "", e
	}
	return filepath.Join(root, "clowder", "plugins-data", "air-memory"), nil
}

// resolveAirPath returns the Air library database path, or empty when the
// optional read-only integration is disabled with AIR_MEMORY_AIR_DB=off.
func resolveAirPath() string {
	raw := strings.TrimSpace(os.Getenv("AIR_MEMORY_AIR_DB"))
	if strings.EqualFold(raw, "off") {
		return ""
	}
	if raw != "" {
		return raw
	}
	if v := strings.TrimSpace(os.Getenv("CLOWDER_DATA_PATH")); v != "" {
		return v
	}
	home, e := os.UserHomeDir()
	if e != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".clowder-l", "clowder.db")
}

func airReadOnlyDSN(path string) (string, error) {
	abs, e := filepath.Abs(path)
	if e != nil {
		return "", e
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

// lookupTopicProject reads the primary project for a topic from the Air
// library database. It never creates or mutates the database.
func lookupTopicProject(ctx context.Context, airPath, topicID string) (string, error) {
	if strings.TrimSpace(airPath) == "" || strings.TrimSpace(topicID) == "" {
		return "", nil
	}
	dsn, e := airReadOnlyDSN(airPath)
	if e != nil {
		return "", e
	}
	db, e := sql.Open("sqlite", dsn)
	if e != nil {
		return "", e
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var project string
	e = db.QueryRowContext(ctx, `SELECT p.path FROM topic_projects tp
JOIN projects p ON p.id=tp.project_id WHERE tp.topic_id=?
ORDER BY tp.position, tp.added_at, p.id LIMIT 1`, topicID).Scan(&project)
	if e == sql.ErrNoRows {
		return "", nil
	}
	if e != nil {
		return "", e
	}
	return project, nil
}

// configuredActor binds the host/MCP channel to process configuration. It never
// trusts request headers. Only an empty project may use the Air topic fallback.
func configuredActor(ctx context.Context, s *Store) (Actor, error) {
	a := Actor{Agent: os.Getenv("CLOWDER_AGENT_ID"), Project: os.Getenv("CLOWDER_PROJECT_PATH")}
	if a.Project == "" {
		if topic := os.Getenv("CLOWDER_TOPIC_ID"); topic != "" && s != nil && s.airPath != "" {
			if p, e := lookupTopicProject(ctx, s.airPath, topic); e == nil && p != "" {
				if normalized, err := normalize(Actor{Agent: a.Agent, Project: p}); err == nil {
					a.Project = normalized.Project
				}
			}
		}
	}
	return normalize(a)
}

func runStdio(ctx context.Context, s *Store, a Actor, r io.Reader, w io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() {
		s.work(ctx)
		close(done)
	}()
	err := serveStdio(ctx, s, a, r, w)
	cancel()
	<-done
	return err
}

func runMain(ctx context.Context, args []string) error {
	return runMainIO(ctx, args, os.Stdin, os.Stdout, os.Stderr)
}

func runMainIO(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	mode := "serve"
	if len(args) > 0 {
		mode = args[0]
	}
	if mode == "print-mcp-config" {
		format := "air"
		if len(args) > 1 {
			format = args[1]
		}
		if len(args) > 2 || !validConfigFormat(format) {
			return errors.New("usage: air-memory print-mcp-config [air|claude|codex|antigravity]")
		}
		dir, e := resolveDataDir()
		if e != nil {
			return e
		}
		return printMCPConfig(format, actorFromEnv(), dir, stdout)
	}
	if mode != "serve" && mode != "serve-ui" && mode != "stdio" {
		return errors.New("usage: air-memory [serve|serve-ui|stdio|print-mcp-config [air|claude|codex|antigravity]]")
	}
	dir, e := resolveDataDir()
	if e != nil {
		return e
	}
	model, e := loadModel(dir)
	if e != nil {
		return e
	}
	s, e := openStore(dir, model)
	if e != nil {
		return e
	}
	defer s.db.Close()
	s.airPath = resolveAirPath()
	if mode == "stdio" {
		a, e := configuredActor(ctx, s)
		if e != nil {
			return e
		}
		return runStdio(ctx, s, a, stdin, stdout)
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "47863"
	}
	n, e := strconv.Atoi(port)
	if e != nil || n < 0 || n > 65535 {
		return errInvalid
	}
	ln, e := net.Listen("tcp4", "127.0.0.1:"+port)
	if e != nil {
		return e
	}
	defer ln.Close()
	svc := service{store: s}
	svc.actor, svc.actorErr = configuredActor(ctx, s)
	if svc.adminKey, e = token(s.dir, "admin"); e != nil {
		return e
	}
	if svc.hostKey, e = token(s.dir, "host"); e != nil {
		return e
	}
	srv := http.Server{Handler: svc.handler(), ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16384}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() {
		s.work(ctx)
		close(done)
	}()
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	fmt.Fprintln(stderr, "Air Memory http://"+ln.Addr().String()+"/ui/")
	e = srv.Serve(ln)
	cancel()
	<-done
	if e == http.ErrServerClosed {
		return nil
	}
	return e
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if e := runMain(ctx, os.Args[1:]); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
