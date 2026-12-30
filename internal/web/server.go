// Package web serves Butaca's HTTP interface.
package web

import (
	"context"
	"crypto/rand"
	"database/sql"
	"embed"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/match"
	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/wikidata"
	"github.com/mechie/butaca/internal/refresh"
	"github.com/mechie/butaca/internal/steamsync"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/storesync"
	"github.com/mechie/butaca/kit/oauth"
	"golang.org/x/sync/semaphore"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static
var staticFS embed.FS

// StaticFS is what the app serves under /static/, for the demo site to
// ship as plain files.
func StaticFS() fs.FS {
	sub, _ := fs.Sub(staticFS, "static")
	return sub
}

func init() {
	// Go's own table lacks it, and a distroless image has no mime.types.
	mime.AddExtensionType(".woff2", "font/woff2")
}

// Config is what the web layer needs from the app.
type Config struct {
	DB            *sql.DB
	Changes       *db.Changes // keeps the menu's counts until the database changes; nil: counted on every page
	AllowedLogins []string
	Log           *slog.Logger
	Version       string
	Now           func() time.Time   // nil: time.Now
	Sources       []provider.Source  // configured metadata providers
	Wikidata      *wikidata.Linker   // links anime to TMDB; nil: no links
	Covers        *covers.Store      // nil: no cover downloads
	Refresh       *refresh.Refresher // nil: failed cover downloads aren't retried
	Steam         *steamsync.Syncer  // nil: no STEAM_API_KEY, no Steam sync
	Stores        *storesync.Syncer  // nil: no store but Steam to connect
	Matcher       *match.Matcher     // matches imported works; nil: no review queue actions
	OAuth         *oauth.Server      // remote MCP's consent page, address and tokens; nil: remote MCP off
	IDs           *pid.Codec         // the opaque IDs in URLs and forms (pid.Load)
	SearchGrace   time.Duration      // how long Add waits for slower providers once one answers; 0: 3s
	ListBatch     int                // rows a long list loads at a time; 0: listBatch
	// Health returns the names of failing checks beyond the database's
	// (backups, covers, disk, jobs), for /healthz; nil: none.
	Health func(context.Context) []string
}

// New returns the app's root handler.
//
// Every response gets the security headers. /healthz is served without
// identity (the container's healthcheck calls it directly); everything else
// requires an allowed Tailscale login and passes cross-origin protection.
// Text responses are gzipped for the app's own requests (compress), and
// static files are gzipped once and kept (staticFiles).
func New(cfg Config) http.Handler {
	s := &server{Config: cfg, store: &store.Store{DB: cfg.DB, Changes: cfg.Changes}, shared: &store.Shared{DB: cfg.DB}, thumbKey: make([]byte, 32),
		grants: oauth.NewGrants(cfg.DB, cfg.Now, cfg.Log), uploads: semaphore.NewWeighted(maxUpload)}
	rand.Read(s.thumbKey)

	app := http.NewServeMux()
	s.routes(app)
	static, _ := fs.Sub(staticFS, "static")
	app.Handle("GET /static/", cacheStatic(http.StripPrefix("/static/", staticFiles(static))))

	protected := requireIdentity(cfg.Log, cfg.AllowedLogins,
		http.NewCrossOriginProtection().Handler(compress(s.withUser(app))))

	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", s.healthz)
	root.Handle("/", protected)
	return logRequests(cfg.Log, securityHeaders(root))
}

type server struct {
	Config
	store *store.Store
	// shared is only for IDs the store gave: the signed-in login, a work
	// just added or refreshed through the user's entry.
	shared *store.Shared
	// thumbKey signs search results' picture URLs (thumbs.go); a new one
	// each start.
	thumbKey []byte
	searches searchRuns
	sent     onceForms   // forms that saved something new
	shown    shownTokens // tokens just made, until their page shows them
	grants   *oauth.Grants
	uploads  *semaphore.Weighted // see takeUpload
}

// healthz answers "ok", or 503 and the names of the failing checks.
// Anyone on the tailnet can call it, so why a check fails goes only to
// the log.
func (s *server) healthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	var failing []string
	var one int
	if err := s.DB.QueryRowContext(ctx, `SELECT 1`).Scan(&one); err != nil {
		s.Log.Error("healthz: database", "err", err)
		failing = append(failing, "database")
	}
	if s.Health != nil {
		failing = append(failing, s.Health(ctx)...)
	}
	if len(failing) > 0 {
		http.Error(w, "unhealthy: "+strings.Join(failing, ", "), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte("ok\n"))
}

// cacheStatic lets browsers keep static files for a day; they change only
// with a new version.
func cacheStatic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "private, max-age=86400")
		next.ServeHTTP(w, r)
	})
}
