package main

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"io"
	"io/fs"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode"
)

//go:embed web
var assets embed.FS

type service struct {
	store             *Store
	adminKey, hostKey string
	peer              func(string, bool) bool
}

func authorized(r *http.Request, k string) bool {
	return k != "" && subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+k)) == 1
}

func reply(w http.ResponseWriter, code int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(data)
}

func (s service) handler() http.Handler {
	files, _ := fs.Sub(assets, "web")
	static := http.FileServerFS(files)
	peerSlots := make(chan struct{}, 8)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil || host != "127.0.0.1" {
			w.WriteHeader(403)
			return
		}
		path := r.URL.Path
		origin := r.Header.Get("Origin")
		if origin != "" && origin != "null" && origin != "http://"+r.Host {
			w.WriteHeader(403)
			return
		}
		admin := strings.HasPrefix(path, "/api/")
		machine := path == "/mcp" || strings.HasPrefix(path, "/hooks/")
		if !machine && !admin {
			h.Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors http://127.0.0.1:* http://localhost:*; object-src 'none'")
			if r.Method != http.MethodGet {
				w.WriteHeader(405)
				return
			}
			h.Set("Access-Control-Allow-Origin", "*")
			static.ServeHTTP(w, r)
			return
		}
		if admin && origin == "null" {
			// The Air frame is opaque. It still needs the owner-only token, which
			// never travels through postMessage, the URL query or a host cookie.
			h.Set("Access-Control-Allow-Origin", "null")
			h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			h.Set("Access-Control-Allow-Methods", "POST")
			if r.Method == "OPTIONS" {
				w.WriteHeader(204)
				return
			}
		}
		if r.Method != "POST" {
			w.WriteHeader(405)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		if admin {
			if !authorized(r, s.adminKey) {
				w.WriteHeader(401)
				return
			}
			b, e := io.ReadAll(r.Body)
			if e != nil {
				w.WriteHeader(413)
				return
			}
			v, e := s.store.admin(r.Context(), strings.TrimPrefix(path, "/api/"), b)
			switch e {
			case nil:
				reply(w, 200, v)
			case errDenied:
				reply(w, 403, object{"error": "没有访问权限"})
			case errInvalid:
				reply(w, 400, object{"error": "请检查输入或移除敏感信息"})
			default:
				reply(w, 409, object{"error": "数据已变化或写入失败，请刷新后重试"})
			}
			return
		}
		if origin != "" {
			w.WriteHeader(403)
			return
		}
		before := path == "/hooks/turn.before"
		if before {
			// The time budget includes host authentication and body delivery.
			ctrl := http.NewResponseController(w)
			_ = ctrl.SetReadDeadline(start.Add(65 * time.Millisecond))
			defer ctrl.SetReadDeadline(time.Time{})
		}
		if !authorized(r, s.hostKey) {
			if s.peer == nil || r.Header.Get("Authorization") != "" {
				w.WriteHeader(403)
				return
			}
			select {
			case peerSlots <- struct{}{}:
			default:
				w.WriteHeader(503)
				return
			}
			verdict := make(chan bool, 1)
			remote := r.RemoteAddr
			go func() { defer func() { <-peerSlots }(); verdict <- s.peer(remote, path == "/mcp") }()
			timeout := time.Second
			if before {
				timeout = time.Until(start.Add(50 * time.Millisecond))
			}
			select {
			case ok := <-verdict:
				if !ok {
					w.WriteHeader(403)
					return
				}
			case <-time.After(timeout):
				if before {
					reply(w, 200, object{"injectedMarkdown": ""})
				} else {
					w.WriteHeader(503)
				}
				return
			case <-r.Context().Done():
				return
			}
		}
		a := Actor{r.Header.Get("X-Clowder-Agent-ID"), r.Header.Get("X-Clowder-Project-Path")}
		if path == "/mcp" {
			if _, e := normalize(a); e != nil {
				w.WriteHeader(403)
				return
			}
			serveMCP(w, r, s.store, a)
			return
		}
		var ev Event
		if before {
			r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
		}
		b, e := io.ReadAll(r.Body)
		if e != nil && before {
			reply(w, 200, object{"injectedMarkdown": ""})
			return
		}
		if e != nil || json.Unmarshal(b, &ev) != nil {
			w.WriteHeader(400)
			return
		}
		if a.Agent != "" && ev.AgentID != "" && ev.AgentID != a.Agent {
			w.WriteHeader(403)
			return
		}
		if a.Agent == "" {
			a.Agent = ev.AgentID
		}
		if t := r.Header.Get("X-Clowder-Topic-ID"); t != "" && t != ev.TopicID {
			w.WriteHeader(403)
			return
		}
		// Only the primary project may own the turn. Never broadcast a mixed
		// transcript to each attached repository.
		if len(ev.ProjectPaths) > 0 {
			if a.Project != "" && projectKey(a.Project) != projectKey(ev.ProjectPaths[0]) {
				w.WriteHeader(403)
				return
			}
			a.Project = ev.ProjectPaths[0]
			if a.Project == "" {
				w.WriteHeader(400)
				return
			}
		}
		if a, e = normalize(a); e != nil {
			w.WriteHeader(400)
			return
		}
		kind := ""
		switch path {
		case "/hooks/turn.before":
			reply(w, 200, object{"injectedMarkdown": s.store.before(r.Context(), a, ev.UserMessage, start)})
			return
		case "/hooks/turn.after":
			kind = "extract"
		case "/hooks/topic.sealed":
			kind = "dream"
		default:
			w.WriteHeader(404)
			return
		}
		if e = s.store.accept(r.Context(), kind, a, ev); e != nil {
			if e == errDenied {
				w.WriteHeader(204)
			} else if e == errInvalid {
				w.WriteHeader(400)
			} else {
				w.WriteHeader(503)
			}
			return
		}
		w.WriteHeader(202)
	})
}

func (s *Store) before(parent context.Context, a Actor, text string, start time.Time) string {
	if strings.TrimSpace(text) == "" || time.Since(start) > 55*time.Millisecond {
		return ""
	}
	ctx, cancel := context.WithDeadline(parent, start.Add(55*time.Millisecond))
	defer cancel()
	select {
	case s.slots <- struct{}{}:
	default:
		return ""
	}
	// Interrupted SQLite calls may finish asynchronously. Bound both outstanding
	// work and the caller's wait, even during WAL recovery or database contention.
	done := make(chan string, 1)
	go func() {
		defer func() { <-s.slots }()
		q := []rune(text)
		q = q[:min(len(q), 384)]
		hits, e := s.search(ctx, a, Query{Query: string(q), Limit: 12}, 0, false, false)
		hits = recallMatches(string(q), hits)
		if e != nil || len(hits) == 0 {
			done <- ""
			return
		}
		var b strings.Builder
		b.WriteString("### 相关记忆（仅供参考）\n")
		for _, m := range hits {
			line := []rune(strings.Join(strings.FieldsFunc(m.Text, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }), " "))
			b.WriteString("- " + m.Kind + " · " + string(line[:min(180, len(line))]) + "\n")
		}
		done <- b.String()
	}()
	select {
	case <-ctx.Done():
		return ""
	case out := <-done:
		return out
	}
}
