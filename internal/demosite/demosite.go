// Package demosite runs the app on the demo library inside a browser:
// cmd/butaca-wasm hands it each request a service worker catches. The
// library lives in memory, opened from a snapshot that Build writes, and
// Serialize gives it back for the worker to keep.
package demosite

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
	"github.com/ncruces/go-sqlite3/ext/serdes"
	"github.com/ncruces/go-sqlite3/vfs/memdb"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/demo"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/match"
	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/anilist"
	"github.com/mechie/butaca/internal/provider/registry"
	"github.com/mechie/butaca/internal/refresh"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/web"
)

// Login is the demo user's.
const Login = "demo@example.com"

// Build writes the demo library to a new database at path, with its
// covers in coversDir, ready to ship: one file, no WAL. It returns the
// schema version, which tells a saved library from an older build.
func Build(ctx context.Context, path, coversDir string, now time.Time) (int, error) {
	d, err := db.Open(ctx, path)
	if err != nil {
		return 0, err
	}
	defer d.Close()
	if _, err := db.Migrate(ctx, d, db.Migrations); err != nil {
		return 0, err
	}
	s := &store.Store{DB: d}
	u, err := (&store.Shared{DB: d}).EnsureUser(ctx, Login, "Demo")
	if err != nil {
		return 0, err
	}
	if err := demo.Seed(ctx, s, u.ID, now, coversDir); err != nil {
		return 0, err
	}
	for _, q := range []string{`PRAGMA wal_checkpoint(TRUNCATE)`, `PRAGMA journal_mode=DELETE`, `VACUUM`} {
		if _, err := d.ExecContext(ctx, q); err != nil {
			return 0, err
		}
	}
	return db.SchemaVersion(ctx, d)
}

// Server is the app on one in-memory library.
type Server struct {
	DB     *sql.DB
	IDs    *pid.Codec
	name   string // memdb's
	app    http.Handler
	jar    *cookiejar.Jar
	runner *jobs.Runner // nil: no jobs run
	rev    atomic.Int64 // the last snapshot's revision
}

// Config is what Open runs the app with.
type Config struct {
	Version string
	Log     *slog.Logger
	// Providers turns on the providers that need no key, called from the
	// visitor's browser with its own User-Agent.
	Providers bool
	// CoversDir keeps covers and photos; "" for none.
	CoversDir string
	// Saved gets the library after a job changed it (Run), with its
	// revision (Serialize).
	Saved func(lib []byte, rev int64)
}

var opened atomic.Int64

// Open opens a library from a snapshot (Build's file, or Serialize's
// bytes) and serves the app on it.
func Open(ctx context.Context, snapshot []byte, cfg Config) (*Server, error) {
	name := "demo" + strconv.FormatInt(opened.Add(1), 10) + ".db"
	memdb.Create(name, bytes.Clone(snapshot)) // memdb writes into the bytes it's given
	d, err := driver.Open("file:/" + name + "?vfs=memdb&_pragma=foreign_keys(1)&_txlock=immediate")
	if err != nil {
		memdb.Delete(name)
		return nil, err
	}
	d.SetMaxOpenConns(1)
	fail := func(err error) (*Server, error) {
		d.Close()
		memdb.Delete(name)
		return nil, err
	}
	if _, err := db.Migrate(ctx, d, db.Migrations); err != nil {
		return fail(err)
	}
	ids, err := pid.Load(ctx, d)
	if err != nil {
		return fail(err)
	}
	wc := web.Config{DB: d, AllowedLogins: []string{Login}, Log: cfg.Log, Version: cfg.Version, IDs: ids}
	if cfg.CoversDir != "" {
		wc.Covers = covers.New(cfg.CoversDir, "", cfg.Log)
	}
	var runner *jobs.Runner
	if cfg.Providers {
		runner = withProviders(&wc)
	}
	s := newServer(d, ids, name, web.New(wc))
	if runner != nil {
		runner.Ran = func() {
			if cfg.Saved == nil {
				return
			}
			if b, rev, err := s.Serialize(ctx); err == nil {
				cfg.Saved(b, rev)
			} else {
				cfg.Log.Error("demosite: save after a job", "err", err)
			}
		}
		s.runner = runner
	}
	return s, nil
}

// withProviders adds the keyless providers to cfg, as cmd/butaca's serve
// does, and returns the runner for the jobs they queue. There is no
// Wikidata: it wants a contact in the User-Agent, which a browser can't
// send.
func withProviders(cfg *web.Config) *jobs.Runner {
	cache, state := &provider.Cache{DB: cfg.DB}, &provider.State{DB: cfg.DB}
	setup := provider.Setup{
		State: state,
		Client: func(name string, lim provider.Limits) *provider.Client {
			return provider.NewClient(name, "", lim, cache, cfg.Log)
		},
		Uncached: func(name string, lim provider.Limits) *provider.Client {
			return provider.NewClient(name, "", lim, nil, cfg.Log)
		},
	}
	for _, p := range registry.Sources {
		if len(p.Env) == 0 {
			cfg.Sources = append(cfg.Sources, p.New(setup))
		}
	}
	shared, queue := &store.Shared{DB: cfg.DB}, &jobs.Queue{DB: cfg.DB}
	refresher := &refresh.Refresher{Shared: shared, Queue: queue, Sources: cfg.Sources, Covers: cfg.Covers, Log: cfg.Log}
	for _, src := range cfg.Sources {
		if a, ok := src.(*anilist.Source); ok {
			refresher.AniList = a
		}
	}
	matcher := &match.Matcher{Store: &store.Store{DB: cfg.DB}, Shared: shared, Queue: queue, Sources: cfg.Sources,
		Refresh: refresher, Log: cfg.Log}
	handlers := refresher.Handlers()
	maps.Copy(handlers, matcher.Handlers())
	cfg.Refresh, cfg.Matcher = refresher, matcher
	return &jobs.Runner{Queue: queue, Handlers: handlers, Log: cfg.Log}
}

// Run works the job queue until ctx is done; without providers there
// are none.
func (s *Server) Run(ctx context.Context) {
	if s.runner != nil {
		s.runner.Run(ctx)
	}
}

func newServer(d *sql.DB, ids *pid.Codec, name string, app http.Handler) *Server {
	jar, _ := cookiejar.New(nil)
	return &Server{DB: d, IDs: ids, name: name, app: app, jar: jar}
}

// site is where the jar thinks the app is: https, so Secure cookies stick.
var site = &url.URL{Scheme: "https", Host: "demo.invalid", Path: "/"}

// Do serves r as the demo user. A service worker sees neither the page's
// cookies nor how it asked, so Do keeps the app's cookies itself and
// takes mode (Request.mode: navigate, cors, …) and tz (the "tz" cookie
// the page set) from the caller.
func (s *Server) Do(r *http.Request, mode, tz string) *http.Response {
	u := site.ResolveReference(&url.URL{Path: r.URL.Path, RawQuery: r.URL.RawQuery})
	r.Header.Del("Cookie")
	for _, c := range s.jar.Cookies(u) {
		if c.Name != "tz" {
			r.AddCookie(c)
		}
	}
	if tz != "" {
		r.AddCookie(&http.Cookie{Name: "tz", Value: tz}) // #nosec G124 -- a request's cookie: only its name and value are sent
	}
	if mode != "" {
		r.Header.Set("Sec-Fetch-Mode", mode)
	}
	r.Header.Set("Tailscale-User-Login", Login)
	r.Header.Set("Tailscale-User-Name", "Demo")
	rec := httptest.NewRecorder()
	s.app.ServeHTTP(rec, r)
	res := rec.Result()
	s.jar.SetCookies(u, res.Cookies())
	res.Header.Del("Set-Cookie")
	return res
}

// Serialize copies the library out, for the worker to keep, with its
// revision: a later snapshot has a higher one, whatever order they reach
// the worker in. The library has one connection, so snapshots and writes
// take turns.
func (s *Server) Serialize(ctx context.Context) ([]byte, int64, error) {
	c, err := s.DB.Conn(ctx)
	if err != nil {
		return nil, 0, err
	}
	defer c.Close()
	var out []byte
	var rev int64
	err = c.Raw(func(dc any) error {
		raw, ok := dc.(interface{ Raw() *sqlite3.Conn })
		if !ok {
			return fmt.Errorf("demosite: %T isn't a SQLite connection", dc)
		}
		out, err = serdes.Serialize(raw.Raw(), "main")
		rev = s.rev.Add(1)
		return err
	})
	return out, rev, err
}

// Close closes the library and frees its memory.
func (s *Server) Close() error {
	err := s.DB.Close()
	memdb.Delete(s.name)
	return err
}
