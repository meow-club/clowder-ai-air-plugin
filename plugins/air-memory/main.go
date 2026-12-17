package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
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

func runMain(ctx context.Context, args []string) error {
	mode := "serve"
	if len(args) > 0 {
		mode = args[0]
	}
	if mode != "serve" && mode != "stdio" {
		return errors.New("usage: air-memory [serve|stdio]")
	}
	dir := os.Getenv("CLOWDER_PLUGIN_DATA_DIR")
	if dir == "" {
		dir = os.Getenv("DATA_DIR")
	}
	if dir == "" {
		root, e := os.UserConfigDir()
		if e != nil {
			return e
		}
		dir = filepath.Join(root, "clowder", "plugins-data", "air-memory")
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
	if mode == "stdio" {
		a, e := normalize(Actor{os.Getenv("CLOWDER_AGENT_ID"), os.Getenv("CLOWDER_PROJECT_PATH")})
		if e != nil {
			return e
		}
		return serveStdio(ctx, s, a, os.Stdin, os.Stdout)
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
	if svc.adminKey, e = token(s.dir, "admin"); e != nil {
		return e
	}
	if svc.hostKey, e = token(s.dir, "host"); e != nil {
		return e
	}
	if os.Getenv("CLOWDER_PLUGIN_ID") == "air-memory" {
		svc.peer = parentVerifier(ln.Addr().(*net.TCPAddr).Port)
	}
	srv := http.Server{Handler: svc.handler(), ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16384}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() { s.work(ctx); close(done) }()
	go func() { <-ctx.Done(); _ = srv.Close() }()
	fmt.Fprintln(os.Stderr, "Air Memory http://"+ln.Addr().String()+"/")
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
