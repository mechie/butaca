package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/demostores"
	"github.com/mechie/butaca/internal/health"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/match"
	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/anilist"
	"github.com/mechie/butaca/internal/provider/battlenet"
	"github.com/mechie/butaca/internal/provider/epic"
	"github.com/mechie/butaca/internal/provider/gog"
	"github.com/mechie/butaca/internal/provider/itch"
	"github.com/mechie/butaca/internal/provider/registry"
	"github.com/mechie/butaca/internal/provider/steam"
	"github.com/mechie/butaca/internal/provider/wikidata"
	"github.com/mechie/butaca/internal/refresh"
	"github.com/mechie/butaca/internal/steamsync"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/storesync"
	"github.com/mechie/butaca/internal/web"
	"github.com/mechie/butaca/kit/oauth"
)

// useUploadDir makes dir the process's temporary folder, which is where
// mime/multipart puts large uploads, and SQLite what a query can't hold
// in memory.
func useUploadDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.Setenv("TMPDIR", dir)
}

// clearUploads deletes what a crash left in dir. Only the running app
// may: another's uploads would be in use.
func clearUploads(dir string) error {
	left, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, f := range left {
		if err := os.RemoveAll(filepath.Join(dir, f.Name())); err != nil {
			return err
		}
	}
	return nil
}

func serve(ctx context.Context, cfg config, log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return err
	}
	if err := db.MovedAside(cfg.dbPath()); err != nil {
		return err
	}
	// Only for a new library: missing later, it may be on a disk that isn't
	// mounted, which backups made elsewhere would hide. Without it the app is
	// still worth running; the health check reports it.
	if _, err := os.Stat(cfg.dbPath()); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(cfg.BackupDir, 0o700); err != nil {
			log.Error("creating the backup folder", "err", err)
		}
	}
	d, err := db.Open(ctx, cfg.dbPath())
	if err != nil {
		return err
	}
	defer d.Close()
	if _, err := migrateWithSnapshot(ctx, cfg, d, log); err != nil {
		return err
	}
	changes, err := db.WatchChanges(ctx, cfg.dbPath())
	if err != nil {
		log.Warn("not watching the database for changes; the menu's counts are counted on every page", "err", err)
	} else {
		defer changes.Close()
	}

	if exposedTCP(cfg.Addr) {
		log.Warn("BUTACA_INSECURE_TCP is set: anyone who can connect to BUTACA_ADDR can sign in as any login by sending Tailscale-User-Login",
			"addr", cfg.Addr)
	}
	if len(cfg.AllowedLogins) == 0 {
		log.Warn("BUTACA_ALLOWED_LOGINS is empty: every request will be refused; copy the login from a refused request's log line")
	}
	ids, err := pid.Load(ctx, d)
	if err != nil {
		return err
	}
	mcpRemote, err := remoteSetup(ctx, cfg, d, ids, log)
	if err != nil {
		return err
	}
	defer mcpRemote.close()
	log.Info("starting", "version", version, "addr", cfg.Addr, "allowed_logins", len(cfg.AllowedLogins))

	nightly := &jobs.Nightly{
		DB: d, Dir: cfg.BackupDir,
		Hour: cfg.SnapshotHour, Min: cfg.SnapshotMin,
		Retention: db.DefaultRetention, CoversDir: cfg.coversDir(), Log: log,
	}
	// Background work stops when ctx does; serve waits for it before the
	// database closes.
	var background sync.WaitGroup
	background.Go(func() { nightly.Run(ctx) })

	ln, err := listen(cfg.Addr)
	if err != nil {
		stop()
		background.Wait()
		return err
	}
	// Not before listen, which refuses a second start: the uploads of the
	// one running would go. One server runs on a data folder.
	if err := clearUploads(cfg.uploadDir()); err != nil {
		log.Error("clearing old uploads", "err", err)
	}
	sources := providers(cfg, d, log)
	coverStore := covers.New(cfg.coversDir(), userAgent(), log)
	queue := &jobs.Queue{DB: d}
	shared := &store.Shared{DB: d}
	refresher := &refresh.Refresher{
		Shared: shared, Queue: queue, Sources: sources, Covers: coverStore, Log: log,
		MaxAge: map[string]time.Duration{"tmdb": cfg.TMDBMaxAge}, Lead: 30 * 24 * time.Hour,
	}
	for _, s := range sources {
		if a, ok := s.(*anilist.Source); ok {
			refresher.AniList = a
		}
	}
	refresher.Wikidata = linker(cfg, d, log)
	if cfg.TMDBMaxAge > 180*24*time.Hour || cfg.TMDBMaxAge == 0 {
		log.Warn("BUTACA_TMDB_MAX_AGE_DAYS is above 180 or 0: keeping TMDB data that long breaks TMDB's terms")
	}
	handlers := refresher.Handlers()
	steamSync := steamSyncer(cfg, d, queue, sources, coverStore, log)
	if steamSync != nil {
		maps.Copy(handlers, steamSync.Handlers())
	}
	storeSync := storeSyncer(cfg, d, queue, sources, coverStore, log)
	maps.Copy(handlers, storeSync.Handlers())
	matcher := &match.Matcher{Store: &store.Store{DB: d}, Shared: shared, Queue: queue, Sources: sources, Refresh: refresher,
		Wikidata: refresher.Wikidata, Log: log}
	refresher.AnimeMoves = matcher.QueueAnimeMoves
	maps.Copy(handlers, matcher.Handlers())
	runner := &jobs.Runner{Queue: queue, Handlers: handlers, Slow: storesync.SlowKinds, Log: log}
	background.Go(func() { runner.Run(ctx) })
	background.Go(func() { maintain(ctx, d, queue, refresher, log) })
	if steamSync != nil {
		background.Go(func() { syncSteam(ctx, steamSync, log) })
	}
	background.Go(func() { syncStores(ctx, storeSync, log) })
	app := web.Config{
		DB: d, Changes: changes, AllowedLogins: cfg.AllowedLogins, Log: log, Version: version,
		Sources: sources, Wikidata: refresher.Wikidata, Covers: coverStore, Refresh: refresher, Steam: steamSync, Stores: storeSync,
		Matcher: matcher, OAuth: mcpRemote.authServer(), IDs: ids, ListBatch: cfg.ListBatch,
		Health: healthChecks(cfg, runner, log).Failing,
	}
	srv := &http.Server{
		Handler:           web.New(app),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	errc := make(chan error, 2)
	go func() { errc <- srv.Serve(ln) }()
	mcpRemote.start(errc, web.NewAssistant(app))

	var serveErr error
	select {
	case serveErr = <-errc:
		stop()
	case <-ctx.Done():
		log.Info("shutting down")
	}
	err = shutdown(10*time.Second, srv.Shutdown, mcpRemote.shutdown)
	background.Wait()
	if serveErr != nil {
		return serveErr
	}
	return err
}

// shutdown stops every server at once, giving the requests under way that
// long: one slow to finish on one server doesn't keep another taking new
// ones.
func shutdown(limit time.Duration, servers ...func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	errs := make([]error, len(servers))
	var stopping sync.WaitGroup
	for i, stop := range servers {
		stopping.Go(func() { errs[i] = stop(ctx) })
	}
	stopping.Wait()
	return errors.Join(errs...)
}

// jobsStuckAfter is how long the job runner may go without finishing a
// pass before /healthz reports it. Provider calls time out and back off
// in minutes, so a job that runs this long is stuck.
const jobsStuckAfter = time.Hour

// healthChecks are what /healthz looks at beyond the database: the
// snapshot job and the job runner only log their failures, and a full
// disk fails both.
func healthChecks(cfg config, runner *jobs.Runner, log *slog.Logger) *health.Checker {
	started := time.Now()
	c := &health.Checker{Log: log}
	if cfg.HealthBackupAge > 0 {
		c.Checks = append(c.Checks, health.Backups(cfg.BackupDir, cfg.HealthBackupAge, started),
			health.Covers(cfg.coversDir(), filepath.Join(cfg.BackupDir, "covers"), cfg.HealthBackupAge, started))
	}
	if cfg.HealthMinFree > 0 {
		c.Checks = append(c.Checks, health.Disk(cfg.dbPath(), cfg.HealthMinFree, cfg.DataDir, cfg.BackupDir))
	}
	c.Checks = append(c.Checks, health.Jobs(runner.LastPass, jobsStuckAfter, started))
	return c
}

func userAgent() string { return userAgentWith("") }

// userAgentWith names the app and, if set, a contact, as Open Library
// asks for the higher rate limit.
func userAgentWith(contact string) string {
	if contact != "" {
		return "Butaca/" + version + " (+https://github.com/mechie/butaca; " + contact + ")"
	}
	return "Butaca/" + version + " (+https://github.com/mechie/butaca)"
}

// providers builds every provider whose credentials are set, in
// registry order. All outbound metadata requests go through their
// clients.
func providers(cfg config, d *sql.DB, log *slog.Logger) []provider.Source {
	cache := &provider.Cache{DB: d}
	ua := userAgentWith(cfg.Contact)
	setup := provider.Setup{
		Contact: cfg.Contact != "",
		State:   &provider.State{DB: d},
		Client: func(name string, lim provider.Limits) *provider.Client {
			return provider.NewClient(name, ua, lim, cache, log)
		},
		Uncached: func(name string, lim provider.Limits) *provider.Client {
			return provider.NewClient(name, ua, lim, nil, log)
		},
	}
	var out []provider.Source
	var names []string
	for _, p := range registry.Sources {
		s := setup
		s.Base = cfg.ProviderEnv[p.BaseEnv]
		for _, name := range p.Env {
			s.Keys = append(s.Keys, cfg.ProviderEnv[name])
		}
		if slices.Contains(s.Keys, "") {
			continue
		}
		out = append(out, p.New(s))
		names = append(names, p.ID)
	}
	log.Info("metadata providers", "enabled", names)
	return out
}

// linker returns the Wikidata client, which links anime to TMDB and IMDb.
// Keyless, so always on.
func linker(cfg config, d *sql.DB, log *slog.Logger) *wikidata.Linker {
	l := wikidata.New(provider.NewClient("wikidata", userAgentWith(cfg.Contact), wikidata.Limits, &provider.Cache{DB: d}, log))
	if base := cfg.ProviderEnv[wikidata.Info.BaseEnv]; base != "" {
		l.Endpoint = base
	}
	return l
}

// steamSyncer returns the Steam sync, or nil without STEAM_API_KEY. It
// matches games through IGDB when IGDB is configured, and downloads their
// IGDB covers.
func steamSyncer(cfg config, d *sql.DB, queue *jobs.Queue, sources []provider.Source, cs *covers.Store, log *slog.Logger) *steamsync.Syncer {
	if cfg.SteamKey == "" {
		log.Info("steam sync off: STEAM_API_KEY isn't set")
		return nil
	}
	// No response cache: a sync wants today's playtime, and the URL
	// carries the key.
	api := steam.New(provider.NewClient("steam", userAgentWith(cfg.Contact), steam.Limits, nil, log),
		provider.NewClient("steam-icons", userAgent(), steam.IconLimits, nil, log),
		provider.NewClient("steam-replay", userAgentWith(cfg.Contact), steam.Limits, nil, log), cfg.SteamKey)
	if cfg.SteamBase != "" {
		api.Base = strings.TrimSuffix(cfg.SteamBase, "/")
		api.IconBase = api.Base
	}
	s := &steamsync.Syncer{Store: &store.Store{DB: d}, Shared: &store.Shared{DB: d}, Queue: queue, Steam: api, Covers: cs, Log: log}
	for _, src := range sources {
		if m, ok := src.(steamsync.Matcher); ok {
			s.IGDB = m
		}
	}
	log.Info("steam sync enabled", "igdb_matching", s.IGDB != nil)
	return s
}

// storeSyncer returns the sync of the stores but Steam, with those that
// can be connected or whose files can be brought. It matches games through
// IGDB when IGDB is configured.
func storeSyncer(cfg config, d *sql.DB, queue *jobs.Queue, sources []provider.Source, cs *covers.Store, log *slog.Logger) *storesync.Syncer {
	s := &storesync.Syncer{Store: &store.Store{DB: d}, Shared: &store.Shared{DB: d}, Queue: queue, Covers: cs, Log: log}
	for _, src := range sources {
		if m, ok := src.(storesync.Matcher); ok {
			s.IGDB = m
		}
	}
	if cfg.DemoStores {
		s.Accounts, s.Files = demostores.Connectors(cfg.DemoStoresAsk)
	} else {
		s.Accounts = append(s.Accounts, itch.New(provider.NewClient("itch", userAgent(), itch.Limits, nil, log)))
		s.Accounts = append(s.Accounts, gog.New(provider.NewClient("gog", userAgent(), gog.Limits, nil, log)))
		ua := userAgentWith(cfg.Contact)
		s.Accounts = append(s.Accounts, epic.New(
			provider.NewClient("epic-account", ua, epic.AuthLimits, nil, log), // no cache: it answers with tokens
			provider.NewClient("epic", ua, epic.Limits, &provider.Cache{DB: d}, log)))
		s.Files = append(s.Files, battlenet.Library{})
	}
	return s
}

// syncStores queues the accounts at stores that are due, at startup and
// every storesync.Every after.
func syncStores(ctx context.Context, s *storesync.Syncer, log *slog.Logger) {
	t := time.NewTicker(storesync.Every)
	defer t.Stop()
	for {
		if err := s.Schedule(ctx); err != nil && ctx.Err() == nil {
			log.Error("scheduling store syncs", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// maintain runs the daily chores, at startup and every day after: the
// query planner's statistics are refreshed, expired provider responses
// and old jobs go, works nearing their provider's age limit are queued
// for a refresh, and imported titles left waiting for a match are looked
// for.
func maintain(ctx context.Context, d *sql.DB, queue *jobs.Queue, r *refresh.Refresher, log *slog.Logger) {
	cache := &provider.Cache{DB: d}
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
		if err := db.Optimize(ctx, d); err != nil && ctx.Err() == nil {
			log.Warn("refreshing the query planner's statistics", "err", err)
		}
		if n, err := cache.Prune(ctx, time.Now()); err != nil && ctx.Err() == nil {
			log.Warn("pruning provider cache", "err", err)
		} else if n > 0 {
			log.Info("pruned provider cache", "entries", n)
		}
		if _, err := queue.Prune(ctx); err != nil && ctx.Err() == nil {
			log.Warn("pruning jobs", "err", err)
		}
		if err := r.Schedule(ctx); err != nil && ctx.Err() == nil {
			log.Error("scheduling refreshes", "err", err)
		}
		if err := match.QueueStuck(ctx, queue); err != nil && ctx.Err() == nil {
			log.Error("queueing a look for matches left waiting", "err", err)
		}
		if _, err := oauth.Prune(ctx, d, time.Now()); err != nil && ctx.Err() == nil {
			log.Warn("pruning OAuth codes and tokens", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// syncSteam queues Steam libraries for a sync, at startup and every
// steamsync.Every after.
func syncSteam(ctx context.Context, s *steamsync.Syncer, log *slog.Logger) {
	t := time.NewTicker(steamsync.Every)
	defer t.Stop()
	for {
		if err := s.Schedule(ctx); err != nil && ctx.Err() == nil {
			log.Error("scheduling Steam syncs", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// listen opens addr, a TCP host:port or unix:/path. A socket file left
// behind by a crash is replaced; one that something still listens on
// isn't, as that would cut it off. The socket is group-writable so a proxy in
// another container sharing its folder can connect.
func listen(addr string) (net.Listener, error) {
	path, ok := strings.CutPrefix(addr, "unix:")
	if !ok {
		return net.Listen("tcp", addr)
	}
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&fs.ModeSocket != 0 {
		conn, err := net.DialTimeout("unix", path, time.Second)
		if err == nil {
			conn.Close()
			return nil, fmt.Errorf("%s is in use: is butaca already running?", path)
		}
		if !errors.Is(err, syscall.ECONNREFUSED) {
			return nil, fmt.Errorf("can't tell whether %s is in use: %w", path, err)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o660); err != nil { // #nosec G302 -- group-writable so a proxy in another container can connect
		ln.Close()
		return nil, err
	}
	return ln, nil
}
