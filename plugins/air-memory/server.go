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
	actor             Actor
	actorErr          error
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
	ui := http.StripPrefix("/ui", static)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
		if path == "/" || path == "/ui" {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				w.WriteHeader(405)
				return
			}
			target := "/ui/"
			if r.URL.RawQuery != "" {
				target += "?" + r.URL.RawQuery
			}
			http.Redirect(w, r, target, http.StatusFound)
			return
		}
		if strings.HasPrefix(path, "/ui/") {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				w.WriteHeader(405)
				return
			}
			h.Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; object-src 'none'")
			h.Set("X-Frame-Options", "DENY")
			ui.ServeHTTP(w, r)
			return
		}
		if path == "/mcp" {
			if r.Method != http.MethodPost {
				h.Set("Allow", http.MethodPost)
				w.WriteHeader(405)
				return
			}
			// The machine channel is not a browser surface; same-origin pages
			// must use /api/ with the admin token instead.
			if r.Header.Get("Origin") != "" {
				w.WriteHeader(403)
				return
			}
			if !authorized(r, s.hostKey) {
				w.WriteHeader(403)
				return
			}
			if s.actorErr != nil {
				w.WriteHeader(403)
				return
			}
			a, err := normalize(s.actor)
			if err != nil {
				w.WriteHeader(403)
				return
			}
			serveMCP(w, r, s.store, a)
			return
		}
		if strings.HasPrefix(path, "/api/") {
			if r.Method != http.MethodPost {
				h.Set("Allow", http.MethodPost)
				w.WriteHeader(405)
				return
			}
			if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
				w.WriteHeader(403)
				return
			}
			if !authorized(r, s.adminKey) {
				w.WriteHeader(401)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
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
		w.WriteHeader(404)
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
