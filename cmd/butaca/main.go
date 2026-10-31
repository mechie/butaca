// Command butaca is a self-hosted tracker for what you watch, read, play
// and listen to.
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata" // TZ works in images without zoneinfo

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

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `usage: butaca <command> [flags]

commands:
  serve        run the app (applies pending migrations first)
  migrate      apply pending migrations
  snapshot     write a verified snapshot to the backup folder and prune old ones
  sql QUERY    run one read-only query and print the result
  mcp          serve the library read-only to an MCP client over stdio
  mcp grants   list remote MCP connections (OAuth grants); mcp revoke ID ends one
  restore FILE replace the database with a snapshot (app must be stopped)
  import keep ...        the Keep migration: -lines, -check, -plan, -commit, -reconcile,
                         -rollback, -match (butaca import -h)
  import antennapod ...  podcast history from an AntennaPod backup (butaca import antennapod -h)
  export -login L [-format json|csv] [-o FILE]  write one user's data as JSON or a zip of CSVs
  healthcheck  exit 0 if the running app reports healthy
  version      print the version

environment:
  BUTACA_DATA_DIR        database folder (default /data)
  BUTACA_BACKUP_DIR      snapshot folder (default /backups)
  BUTACA_ADDR            listen address: unix:/path or host:port (default 127.0.0.1:8080;
                         the image's is unix:/run/butaca/butaca.sock)
  BUTACA_INSECURE_TCP    1 to allow a BUTACA_ADDR beyond loopback, which lets anyone who
                         can connect sign in as any login (default: refused)
  BUTACA_ALLOWED_LOGINS  comma-separated Tailscale logins allowed in
  BUTACA_SNAPSHOT_TIME   local time of the nightly snapshot (default 03:30)
  BUTACA_MCP_ADDR        remote MCP's public listener, unix:/path (default: off); serves
                         only /mcp and the OAuth routes, for a Funnel sidecar
  BUTACA_MCP_URL         remote MCP's public origin (https://butaca-mcp.<tailnet>.ts.net)
  BUTACA_APP_URL         the app's tailnet origin (https://butaca.<tailnet>.ts.net), for consent
  BUTACA_MCP_LOGINS      comma-separated logins (also in BUTACA_ALLOWED_LOGINS) that may
                         connect remotely (default: none)
  BUTACA_MCP_REDIRECT_URIS  OAuth redirect URIs clients may register
                         (default https://claude.ai/api/mcp/auth_callback)
  BUTACA_LOG_LEVEL       debug, info, warn or error (default info)
  TZ                     time zone for snapshot names and schedule, and imported dates
  BUTACA_CONTACT         an email for provider User-Agents (raises Open Library's limit)
  TMDB_READ_ACCESS_TOKEN enables movie and show search (TMDB)
  BUTACA_TMDB_MAX_AGE_DAYS  days TMDB data may be kept before it must be refreshed
                         or dropped (default 180; 0 = no limit). TMDB's terms allow
                         at most 6 months: more than ~180, or 0, breaks them.
  HARDCOVER_API_KEY      enables book search on Hardcover (Open Library and AniList need no key)
  IGDB_CLIENT_ID, IGDB_CLIENT_SECRET  enable game search (IGDB, via Twitch)
  COMICVINE_API_KEY      enables Western comics search (ComicVine)
  PODCASTINDEX_API_KEY, PODCASTINDEX_API_SECRET  enable podcast search
  BGG_TOKEN              enables board game search (BoardGameGeek app token)
  STEAM_API_KEY          enables the Steam sync (each user sets their Steam ID in Settings)
  BUTACA_STEAM_API_BASE  Steam Web API base URL (default https://api.steampowered.com; for tests)
  BUTACA_TMDB_API_BASE   TMDB API base URL (default https://api.themoviedb.org/3; for tests)
  BUTACA_ANILIST_API_BASE  AniList GraphQL endpoint (default https://graphql.anilist.co; for tests)
  BUTACA_OPENLIBRARY_API_BASE  Open Library base URL (default https://openlibrary.org; for tests)
  BUTACA_WIKIDATA_API_BASE  Wikidata SPARQL endpoint (default https://query.wikidata.org/sparql; for tests)
`

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		fmt.Fprintln(stderr, "butaca:", err)
		return 2
	}
	cmd, rest := args[0], args[1:]
	// The server logs to stdout (the container log); other commands keep
	// stdout for their output.
	logOut := stderr
	if cmd == "serve" {
		logOut = stdout
	}
	log := slog.New(slog.NewJSONHandler(logOut, &slog.HandlerOptions{Level: cfg.LogLevel}))

	switch cmd {
	case "serve":
		err = serve(ctx, cfg, log)
	case "migrate":
		err = migrate(ctx, cfg, log, stdout)
	case "snapshot":
		err = snapshot(ctx, cfg, stdout)
	case "sql":
		err = sqlCmd(ctx, cfg, rest, stdout, stderr)
	case "mcp":
		err = mcpCmd(ctx, cfg, log, rest, os.Stdin, stdout, stderr)
	case "restore":
		err = restore(ctx, cfg, rest, stdout, stderr)
	case "import":
		err = importCmd(ctx, cfg, rest, stdout, stderr)
	case "export":
		err = exportCmd(ctx, cfg, rest, stdout, stderr)
	case "healthcheck":
		err = healthcheck(ctx, cfg)
	case "version":
		fmt.Fprintln(stdout, version)
	case "help", "-h", "-help", "--help":
		fmt.Fprint(stdout, usage)
	default:
		fmt.Fprintf(stderr, "butaca: unknown command %q\n\n%s", cmd, usage)
		return 2
	}
	if errors.Is(err, flag.ErrHelp) {
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, "butaca:", err)
		return 1
	}
	return 0
}

type config struct {
	DataDir, BackupDir string
	Addr               string
	AllowedLogins      []string
	SnapshotHour       int
	SnapshotMin        int
	LogLevel           slog.Level
	Contact            string
	TMDBToken          string
	TMDBMaxAge         time.Duration // 0: no limit
	HardcoverToken     string
	IGDBClientID       string
	IGDBClientSecret   string
	ComicVineKey       string
	PodcastIndexKey    string
	PodcastIndexSecret string
	BGGToken           string
	SteamKey           string
	SteamBase          string
	TMDBBase           string
	AniListBase        string
	OpenLibraryBase    string
	WikidataBase       string
	MCPAddr            string // "": remote MCP off
	MCPURL, AppURL     string
	MCPLogins          []string
	MCPRedirectURIs    []string
}

func (c config) dbPath() string    { return filepath.Join(c.DataDir, "butaca.db") }
func (c config) coversDir() string { return filepath.Join(c.DataDir, "covers") }

func loadConfig(getenv func(string) string) (config, error) {
	get := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}
	c := config{
		DataDir:            get("BUTACA_DATA_DIR", "/data"),
		BackupDir:          get("BUTACA_BACKUP_DIR", "/backups"),
		Addr:               get("BUTACA_ADDR", "127.0.0.1:8080"),
		Contact:            get("BUTACA_CONTACT", ""),
		TMDBToken:          get("TMDB_READ_ACCESS_TOKEN", ""),
		HardcoverToken:     get("HARDCOVER_API_KEY", ""),
		IGDBClientID:       get("IGDB_CLIENT_ID", ""),
		IGDBClientSecret:   get("IGDB_CLIENT_SECRET", ""),
		ComicVineKey:       get("COMICVINE_API_KEY", ""),
		PodcastIndexKey:    get("PODCASTINDEX_API_KEY", ""),
		PodcastIndexSecret: get("PODCASTINDEX_API_SECRET", ""),
		BGGToken:           get("BGG_TOKEN", ""),
		SteamKey:           get("STEAM_API_KEY", ""),
		SteamBase:          get("BUTACA_STEAM_API_BASE", ""),
		TMDBBase:           get("BUTACA_TMDB_API_BASE", ""),
		AniListBase:        get("BUTACA_ANILIST_API_BASE", ""),
		OpenLibraryBase:    get("BUTACA_OPENLIBRARY_API_BASE", ""),
		WikidataBase:       get("BUTACA_WIKIDATA_API_BASE", ""),
		MCPAddr:            get("BUTACA_MCP_ADDR", ""),
		MCPURL:             get("BUTACA_MCP_URL", ""),
		AppURL:             get("BUTACA_APP_URL", ""),
		MCPLogins:          list(getenv("BUTACA_MCP_LOGINS")),
		MCPRedirectURIs:    list(get("BUTACA_MCP_REDIRECT_URIS", "https://claude.ai/api/mcp/auth_callback")),
	}
	days, err := strconv.Atoi(get("BUTACA_TMDB_MAX_AGE_DAYS", "180"))
	if err != nil || days < 0 {
		return c, fmt.Errorf("BUTACA_TMDB_MAX_AGE_DAYS: want a number of days, 0 for no limit")
	}
	c.TMDBMaxAge = time.Duration(days) * 24 * time.Hour
	c.AllowedLogins = list(getenv("BUTACA_ALLOWED_LOGINS"))
	if c.SnapshotHour, c.SnapshotMin, err = jobs.ParseClock(get("BUTACA_SNAPSHOT_TIME", "03:30")); err != nil {
		return c, fmt.Errorf("BUTACA_SNAPSHOT_TIME: %w", err)
	}
	if err := c.LogLevel.UnmarshalText([]byte(get("BUTACA_LOG_LEVEL", "info"))); err != nil {
		return c, fmt.Errorf("BUTACA_LOG_LEVEL: %w", err)
	}
	if path, ok := strings.CutPrefix(c.Addr, "unix:"); ok {
		if !filepath.IsAbs(path) {
			return c, fmt.Errorf("BUTACA_ADDR: socket path %q must be absolute", path)
		}
	} else if _, _, err := net.SplitHostPort(c.Addr); err != nil {
		return c, fmt.Errorf("BUTACA_ADDR: %w", err)
	}
	insecure, err := strconv.ParseBool(get("BUTACA_INSECURE_TCP", "false"))
	if err != nil {
		return c, fmt.Errorf("BUTACA_INSECURE_TCP: want 1 or 0")
	}
	if exposedTCP(c.Addr) && !insecure {
		return c, fmt.Errorf("BUTACA_ADDR %s: other machines or containers could connect and sign in as any login; "+
			"use unix:/path (the socket Serve proxies to) or a loopback address, or set BUTACA_INSECURE_TCP=1", c.Addr)
	}
	if c.MCPAddr != "" {
		// A socket only: the public listener is reached through its own
		// sidecar, never through a port.
		path, ok := strings.CutPrefix(c.MCPAddr, "unix:")
		if !ok || !filepath.IsAbs(path) || c.MCPAddr == c.Addr {
			return c, fmt.Errorf("BUTACA_MCP_ADDR: want unix:/absolute/path, not BUTACA_ADDR's")
		}
		if c.MCPURL == "" || c.AppURL == "" {
			return c, fmt.Errorf("BUTACA_MCP_ADDR needs BUTACA_MCP_URL and BUTACA_APP_URL")
		}
	}
	return c, nil
}

// list splits a comma-separated setting.
func list(v string) []string {
	var out []string
	for l := range strings.SplitSeq(v, ",") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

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
	refresher := &refresh.Refresher{
		Store: &store.Store{DB: d}, Queue: queue, Sources: sources, Covers: coverStore, Log: log,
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
	matcher := &match.Matcher{Store: &store.Store{DB: d}, Queue: queue, Sources: sources, Refresh: refresher,
		Wikidata: refresher.Wikidata, Log: log}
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
	s := &steamsync.Syncer{Store: &store.Store{DB: d}, Queue: queue, Steam: api, Log: log}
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

// migrateWithSnapshot applies pending migrations, first taking a snapshot
// unless the database is new. If the snapshot fails, nothing is migrated.
func migrateWithSnapshot(ctx context.Context, cfg config, d *sql.DB, log *slog.Logger) ([]db.Migration, error) {
	pending, err := db.Pending(ctx, d, db.Migrations)
	if err != nil || len(pending) == 0 {
		return nil, err
	}
	current, err := db.SchemaVersion(ctx, d)
	if err != nil {
		return nil, err
	}
	if current > 0 {
		path, err := db.Snapshot(ctx, d, cfg.BackupDir, time.Now())
		if err != nil {
			return nil, fmt.Errorf("snapshot before migrating: %w", err)
		}
		log.Info("snapshot before migrating", "path", path)
	}
	applied, err := db.Migrate(ctx, d, db.Migrations)
	for _, m := range applied {
		log.Info("migration applied", "name", m.Name)
	}
	return applied, err
}

func migrate(ctx context.Context, cfg config, log *slog.Logger, stdout io.Writer) error {
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return err
	}
	d, err := db.Open(ctx, cfg.dbPath())
	if err != nil {
		return err
	}
	defer d.Close()
	applied, err := migrateWithSnapshot(ctx, cfg, d, log)
	for _, m := range applied {
		fmt.Fprintln(stdout, "applied", m.Name)
	}
	if err == nil && len(applied) == 0 {
		fmt.Fprintln(stdout, "up to date")
	}
	return err
}

func snapshot(ctx context.Context, cfg config, stdout io.Writer) error {
	// Open would create a missing database; a snapshot of nothing is a
	// mistake (wrong BUTACA_DATA_DIR), not a backup.
	if _, err := os.Stat(cfg.dbPath()); err != nil {
		return err
	}
	d, err := db.Open(ctx, cfg.dbPath())
	if err != nil {
		return err
	}
	defer d.Close()
	now := time.Now()
	path, err := db.Snapshot(ctx, d, cfg.BackupDir, now)
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, path)
	removed, err := db.Prune(cfg.BackupDir, db.DefaultRetention, now)
	for _, p := range removed {
		fmt.Fprintln(stdout, "pruned", p)
	}
	return err
}

func restore(ctx context.Context, cfg config, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), `usage: butaca restore [-force] SNAPSHOT

Verifies SNAPSHOT (a path, or a file name in the backup folder) and makes it
the live database. The current database and its -wal/-shm files are moved
into a replaced-<time> folder in the data folder, not deleted. Stop the app
first; -force skips the check for -wal/-shm files left by a crash.
`)
	}
	force := fs.Bool("force", false, "restore even if -wal/-shm files exist")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return flag.ErrHelp
	}
	snap := fs.Arg(0)
	if !strings.ContainsRune(snap, filepath.Separator) {
		snap = filepath.Join(cfg.BackupDir, snap)
	}
	aside, err := db.Restore(ctx, snap, cfg.dbPath(), *force, time.Now())
	if aside != "" {
		fmt.Fprintln(stdout, "previous database moved to", aside)
	}
	if err != nil {
		return err
	}
	fmt.Fprintln(stdout, "restored", snap, "to", cfg.dbPath())
	// Covers aren't in the snapshot; bring back the backed-up ones.
	copied, _, err := jobs.MirrorCovers(filepath.Join(cfg.BackupDir, "covers"), cfg.coversDir(), false)
	if err != nil {
		return fmt.Errorf("restoring covers: %w", err)
	}
	if copied > 0 {
		fmt.Fprintln(stdout, "restored", copied, "covers")
	}
	return nil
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

// exposedTCP reports whether addr is a TCP address other machines or
// containers may reach: any host but a loopback one (an empty host is
// every interface). The app trusts Tailscale-User-Login, so only Serve
// may connect to it.
func exposedTCP(addr string) bool {
	if strings.HasPrefix(addr, "unix:") {
		return false
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return true
	}
	if host == "localhost" {
		return false
	}
	ip := net.ParseIP(host)
	return ip == nil || !ip.IsLoopback()
}

func healthcheck(ctx context.Context, cfg config) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	client := http.DefaultClient
	host := "127.0.0.1"
	if path, ok := strings.CutPrefix(cfg.Addr, "unix:"); ok {
		client = &http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return new(net.Dialer).DialContext(ctx, "unix", path)
			},
		}}
		host = "butaca"
	} else {
		_, port, _ := net.SplitHostPort(cfg.Addr)
		host = net.JoinHostPort(host, port)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+host+"/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz: %s", resp.Status)
	}
	return nil
}
