package main

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/match"
	"github.com/mechie/butaca/internal/oauth"
	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/anilist"
	"github.com/mechie/butaca/internal/provider/bgg"
	"github.com/mechie/butaca/internal/provider/comicvine"
	"github.com/mechie/butaca/internal/provider/hardcover"
	"github.com/mechie/butaca/internal/provider/igdb"
	"github.com/mechie/butaca/internal/provider/openlibrary"
	"github.com/mechie/butaca/internal/provider/podcastindex"
	"github.com/mechie/butaca/internal/provider/steam"
	"github.com/mechie/butaca/internal/provider/tmdb"
	"github.com/mechie/butaca/internal/provider/wikidata"
	"github.com/mechie/butaca/internal/refresh"
	"github.com/mechie/butaca/internal/steamsync"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/web"
)

func serve(ctx context.Context, cfg config, log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return err
	}
	d, err := db.Open(ctx, cfg.dbPath())
	if err != nil {
		return err
	}
	defer d.Close()
	if _, err := migrateWithSnapshot(ctx, cfg, d, log); err != nil {
		return err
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
	remoteMCP, err := remoteSetup(ctx, cfg, d, log)
	if err != nil {
		return err
	}
	if remoteMCP != nil {
		defer remoteMCP.readOnly.Close()
	}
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
	var mcpLn net.Listener
	if remoteMCP != nil {
		if mcpLn, err = listen(cfg.MCPAddr); err != nil {
			ln.Close()
			stop()
			background.Wait()
			return err
		}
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
	steamSync := steamSyncer(cfg, d, queue, sources, log)
	if steamSync != nil {
		maps.Copy(handlers, steamSync.Handlers())
	}
	matcher := &match.Matcher{Store: &store.Store{DB: d}, Shared: shared, Queue: queue, Sources: sources, Refresh: refresher,
		Wikidata: refresher.Wikidata, Log: log}
	refresher.AnimeMoves = matcher.QueueAnimeMoves
	maps.Copy(handlers, matcher.Handlers())
	runner := &jobs.Runner{Queue: queue, Handlers: handlers, Log: log}
	background.Go(func() { runner.Run(ctx) })
	background.Go(func() { maintain(ctx, d, queue, refresher, steamSync, log) })
	srv := &http.Server{
		Handler: web.New(web.Config{
			DB: d, AllowedLogins: cfg.AllowedLogins, Log: log, Version: version,
			Sources: sources, Wikidata: refresher.Wikidata, Covers: coverStore, Refresh: refresher, Steam: steamSync,
			Matcher: matcher, OAuth: remoteMCP.authServer(), IDs: ids,
		}),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	errc := make(chan error, 2)
	go func() { errc <- srv.Serve(ln) }()
	var mcpSrv *http.Server
	if remoteMCP != nil {
		mcpSrv = remoteMCP.server(log, ids)
		go func() { errc <- mcpSrv.Serve(mcpLn) }()
		log.Info("remote MCP listening", "addr", cfg.MCPAddr, "url", remoteMCP.auth.Resource())
	}

	var serveErr error
	select {
	case serveErr = <-errc:
		stop()
	case <-ctx.Done():
		log.Info("shutting down")
	}
	shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err = srv.Shutdown(shutCtx)
	if mcpSrv != nil {
		err = errors.Join(err, mcpSrv.Shutdown(shutCtx))
	}
	background.Wait()
	if serveErr != nil {
		return serveErr
	}
	return err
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

// providers builds a client for every provider with credentials. All
// outbound metadata requests go through these.
func providers(cfg config, d *sql.DB, log *slog.Logger) []provider.Source {
	cache := &provider.Cache{DB: d}
	ua := userAgentWith(cfg.Contact)
	client := func(name string, lim provider.Limits) *provider.Client {
		return provider.NewClient(name, ua, lim, cache, log)
	}
	var out []provider.Source
	if cfg.TMDBToken != "" {
		t := tmdb.New(client("tmdb", tmdb.Limits), cfg.TMDBToken)
		if cfg.TMDBBase != "" {
			t.Base = strings.TrimSuffix(cfg.TMDBBase, "/")
		}
		out = append(out, t)
	}
	if cfg.HardcoverToken != "" {
		out = append(out, hardcover.New(client("hardcover", hardcover.Limits), cfg.HardcoverToken))
	}
	ol := openlibrary.New(client("openlibrary", openlibrary.Limits(cfg.Contact != "")))
	if cfg.OpenLibraryBase != "" {
		ol.Base = strings.TrimSuffix(cfg.OpenLibraryBase, "/")
	}
	out = append(out, ol)
	a := anilist.New(client("anilist", anilist.Limits))
	if cfg.AniListBase != "" {
		a.Endpoint = cfg.AniListBase
	}
	out = append(out, a)
	if cfg.ComicVineKey != "" {
		// One client per API resource, each with its own budget. The key
		// is in the URL; the cache keys leave it out.
		out = append(out, comicvine.New(func(name string) *provider.Client {
			return client(name, comicvine.Limits)
		}, cfg.ComicVineKey))
	}
	if cfg.PodcastIndexKey != "" && cfg.PodcastIndexSecret != "" {
		out = append(out, podcastindex.New(client("podcastindex", podcastindex.Limits), cfg.PodcastIndexKey, cfg.PodcastIndexSecret))
	}
	if cfg.BGGToken != "" {
		out = append(out, bgg.New(client("bgg", bgg.Limits), cfg.BGGToken))
	}
	if cfg.IGDBClientID != "" && cfg.IGDBClientSecret != "" {
		// The token client has no cache: its URL carries the secret.
		tokens := provider.NewClient("twitch", ua, igdb.TokenLimits, nil, log)
		out = append(out, igdb.New(client("igdb", igdb.Limits), tokens, &provider.State{DB: d}, cfg.IGDBClientID, cfg.IGDBClientSecret))
	}
	names := make([]string, len(out))
	for i, s := range out {
		names[i] = s.ID()
	}
	log.Info("metadata providers", "enabled", names)
	return out
}

// linker returns the Wikidata client, which links anime to TMDB and IMDb.
// Keyless, so always on.
func linker(cfg config, d *sql.DB, log *slog.Logger) *wikidata.Linker {
	l := wikidata.New(provider.NewClient("wikidata", userAgentWith(cfg.Contact), wikidata.Limits, &provider.Cache{DB: d}, log))
	if cfg.WikidataBase != "" {
		l.Endpoint = cfg.WikidataBase
	}
	return l
}

// steamSyncer returns the Steam sync, or nil without STEAM_API_KEY. It
// matches games through IGDB when IGDB is configured.
func steamSyncer(cfg config, d *sql.DB, queue *jobs.Queue, sources []provider.Source, log *slog.Logger) *steamsync.Syncer {
	if cfg.SteamKey == "" {
		return nil
	}
	// No response cache: a sync wants today's playtime, and the URL
	// carries the key.
	api := steam.New(provider.NewClient("steam", userAgentWith(cfg.Contact), steam.Limits, nil, log), cfg.SteamKey)
	if cfg.SteamBase != "" {
		api.Base = strings.TrimSuffix(cfg.SteamBase, "/")
	}
	s := &steamsync.Syncer{Store: &store.Store{DB: d}, Shared: &store.Shared{DB: d}, Queue: queue, Steam: api, Log: log}
	for _, src := range sources {
		if m, ok := src.(steamsync.Matcher); ok {
			s.IGDB = m
		}
	}
	log.Info("steam sync enabled", "igdb_matching", s.IGDB != nil)
	return s
}

// maintain runs the daily chores, at startup and every day after:
// expired provider responses and old jobs go, works nearing their
// provider's age limit are queued for a refresh, and Steam libraries are
// queued for a sync.
func maintain(ctx context.Context, d *sql.DB, queue *jobs.Queue, r *refresh.Refresher, steamSync *steamsync.Syncer, log *slog.Logger) {
	cache := &provider.Cache{DB: d}
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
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
		if _, err := oauth.Prune(ctx, d, time.Now()); err != nil && ctx.Err() == nil {
			log.Warn("pruning OAuth codes and tokens", "err", err)
		}
		if steamSync != nil {
			if err := steamSync.Schedule(ctx); err != nil && ctx.Err() == nil {
				log.Error("scheduling Steam syncs", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// listen opens addr, a TCP host:port or unix:/path. A socket file left
// behind by a crash is replaced. The socket is group-writable so a proxy in
// another container sharing its folder can connect.
func listen(addr string) (net.Listener, error) {
	path, ok := strings.CutPrefix(addr, "unix:")
	if !ok {
		return net.Listen("tcp", addr)
	}
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&fs.ModeSocket != 0 {
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o660); err != nil { // #nosec G302 -- group-writable on purpose
		ln.Close()
		return nil, err
	}
	return ln, nil
}
