// Package httpadmin serves the admin web UI and the /api/v1 API on the admin
// port (design §5, §17, §18). Web routes authenticate with a session cookie
// plus Origin and CSRF checks; API routes accept only Bearer tokens and never
// read cookies.
package httpadmin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"pagehub/internal/auth"
	"pagehub/internal/service"
	"pagehub/internal/web"
)

// Deps are the admin handler's dependencies.
type Deps struct {
	Svc    *service.Service
	Logger *slog.Logger
	// AllowedHost reports whether a request Host (without port) may be used
	// to reach the admin port (§17.1: detected IP, loopback, hostname,
	// public-host). Others are refused to blunt DNS rebinding.
	AllowedHost func(host string) bool
	// AdminURL / ViewURL are the shareable base URLs ("http://ip:port/").
	AdminURL func() string
	ViewURL  func() string
	Version  string
	Now      func() time.Time
}

type server struct {
	Deps
	mux        *http.ServeMux
	loginLimit *auth.Limiter
	apiLimit   *auth.Limiter
	apiIPLimit *auth.Limiter // before authentication (Codex M2 P2)
	secrets    oneTime
}

// New returns the admin handler.
func New(d Deps) http.Handler {
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.AllowedHost == nil {
		d.AllowedHost = func(string) bool { return true }
	}
	s := &server{
		Deps:       d,
		mux:        http.NewServeMux(),
		loginLimit: auth.NewLimiter(30, time.Minute, d.Now),
		apiLimit:   auth.NewLimiter(120, time.Minute, d.Now),
		apiIPLimit: auth.NewLimiter(300, time.Minute, d.Now),
	}
	s.routes()
	return s.requestID(s.securityHeaders(s.hostCheck(s.mux)))
}

func (s *server) routes() {
	m := s.mux
	m.Handle("GET /_static/", web.Static())
	m.HandleFunc("GET /favicon.ico", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
	m.HandleFunc("GET /login", s.loginPage)
	m.HandleFunc("POST /login", s.loginSubmit)
	m.Handle("POST /logout", s.web(s.logout, mutation|allowMustChange))
	m.Handle("GET /password", s.web(s.passwordPage, allowMustChange))
	m.Handle("POST /password", s.web(s.passwordSubmit, mutation|allowMustChange))
	m.Handle("GET /{$}", s.web(s.minePage, 0))
	m.Handle("POST /pages/{id}/delete", s.web(s.deletePage, mutation))
	m.Handle("/api/", s.api())
	s.routesM3()
	m.HandleFunc("/", s.notFound)
}

type ctxKey int

const requestIDKey ctxKey = 1

func (s *server) requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, 8)
		rand.Read(b)
		id := hex.EncodeToString(b)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestIDKey, id)))
	})
}

func reqID(r *http.Request) string {
	id, _ := r.Context().Value(requestIDKey).(string)
	return id
}

// Inline style attributes are allowed (static layout tweaks in templates);
// scripts stay 'self' only.
const csp = "default-src 'self'; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'; img-src 'self' data:; object-src 'none'"

func (s *server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		// Not "no-referrer": with it browsers send "Origin: null" on form
		// POSTs, which the same-origin check must reject. "same-origin"
		// still sends nothing to the view port (another origin).
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-store")
		h.Set("Content-Security-Policy", csp)
		next.ServeHTTP(w, r)
	})
}

func hostOnly(hostport string) string {
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		return strings.ToLower(h)
	}
	return strings.ToLower(strings.Trim(hostport, "[]"))
}

func (s *server) hostCheck(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.AllowedHost(hostOnly(r.Host)) {
			http.Error(w, "misdirected request: unknown host", http.StatusMisdirectedRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *server) page(r *http.Request, title, nav string) web.Page {
	p := web.Page{Title: title, Nav: nav, Version: s.Version}
	if u, ok := userFrom(r); ok {
		p.User = &web.User{Name: u.acc.DisplayName, IsAdmin: u.acc.Role == "admin", MustChange: u.acc.MustChange}
		p.CSRF = u.sess.CSRF
	}
	return p
}

func (s *server) render(w http.ResponseWriter, r *http.Request, status int, name string, p web.Page) {
	if err := web.Render(w, status, name, p); err != nil {
		s.Logger.Error("render failed", "template", name, "err", err, "request_id", reqID(r))
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}

func (s *server) errorPage(w http.ResponseWriter, r *http.Request, status int, heading, msg string) {
	p := s.page(r, heading, "")
	p.Data = map[string]string{"Heading": heading, "Message": msg}
	s.render(w, r, status, "error", p)
}

func (s *server) notFound(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeJSONError(w, r, apiErr(404, "not_found", "找不到這個 API。"))
		return
	}
	s.errorPage(w, r, http.StatusNotFound, "找不到這個頁面", "網址可能打錯了。")
}

func clientIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}
