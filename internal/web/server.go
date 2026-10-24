// Package web serves Butaca's HTTP interface.
package web

import (
	"context"
	"database/sql"
	"embed"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"time"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

var templates = template.Must(template.ParseFS(templateFS, "templates/*.html"))

// Config is what the web layer needs from the app.
type Config struct {
	DB            *sql.DB
	AllowedLogins []string
	Log           *slog.Logger
	Version       string
}

// New returns the app's root handler.
//
// Every response gets the security headers. /healthz is served without
// identity (the container's healthcheck calls it directly); everything else
// requires an allowed Tailscale login and passes cross-origin protection.
func New(cfg Config) http.Handler {
	s := &server{Config: cfg}

	app := http.NewServeMux()
	app.HandleFunc("GET /{$}", s.index)
	static, _ := fs.Sub(staticFS, "static")
	app.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))

	protected := requireIdentity(cfg.Log, cfg.AllowedLogins,
		http.NewCrossOriginProtection().Handler(app))

	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", s.healthz)
	root.Handle("/", protected)
	return logRequests(cfg.Log, securityHeaders(root))
}

type server struct {
	Config
}

func (s *server) healthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	var one int
	if err := s.DB.QueryRowContext(ctx, `SELECT 1`).Scan(&one); err != nil {
		s.Log.Error("healthz: database", "err", err)
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte("ok\n"))
}

func (s *server) index(w http.ResponseWriter, r *http.Request) {
	s.render(w, "index.html", map[string]any{
		"Identity": IdentityFrom(r.Context()),
		"Version":  s.Version,
	})
}

func (s *server) render(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := templates.ExecuteTemplate(w, name, data); err != nil {
		s.Log.Error("render", "template", name, "err", err)
	}
}
