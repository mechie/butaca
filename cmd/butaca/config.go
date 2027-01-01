package main

import (
	"fmt"
	"log/slog"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider/registry"
)

const usage = `usage: butaca <command> [flags]

commands (butaca <command> -h tells more):
  serve        run the app (applies pending migrations first)
  migrate      apply pending migrations
  snapshot     write a verified snapshot to the backup folder and prune old ones
  sql [-json] [-db FILE] [-timeout D] QUERY
               run one read-only statement and print the rows (-timeout 30s)
  mcp [-login L] [-db FILE] [-timeout D]
               serve L's library read-only to an MCP client over stdio (-timeout 10s)
  mcp grants [-all] [-db FILE]
               list remote MCP connections (OAuth grants) of every user
  mcp revoke [-db FILE] ID
               end one grant at once (its tokens stop working)
  restore [-force] FILE
               replace the database with a snapshot (app must be stopped;
               -force if the current one is too damaged to check)
  import antennapod -plan BACKUP
               what an AntennaPod backup says: podcasts, years, status (JSON)
  import antennapod -login L [-dry-run] BACKUP
               import L's podcast history from it
  import antennapod -rollback -login L
               trash what AntennaPod imports added
  import export -login L [-dry-run] FILE
               import a Butaca export into L's empty library
  export -login L [-format json|csv] [-o FILE] [-db FILE]
               L's data as JSON, or a zip of one CSV per table
  healthcheck  exit 0 if the running app reports healthy; otherwise print what fails
  version      print the version

environment:
  BUTACA_DATA_DIR        database and covers folder, a full path (default /data)
  BUTACA_BACKUP_DIR      snapshot folder, a full path (default /backups)
  BUTACA_ADDR            listen address: unix:/path or host:port (default 127.0.0.1:8080;
                         the image's is unix:/run/butaca/butaca.sock)
  BUTACA_INSECURE_TCP    1 to allow a BUTACA_ADDR beyond loopback, which lets anyone who
                         can connect sign in as any login (default: refused)
  BUTACA_ALLOWED_LOGINS  comma-separated Tailscale logins allowed in (default: none)
  BUTACA_SNAPSHOT_TIME   local time of the nightly snapshot (default 03:30)
  BUTACA_HEALTH_BACKUP_HOURS  report unhealthy when the newest snapshot, or a cover not backed up,
                         is older (default 36; 0 = don't check)
  BUTACA_HEALTH_MIN_FREE_MB  report unhealthy when the data or backup folder's disk has less
                         free, or less than three times the database (default 256; 0 = don't check)
  BUTACA_MCP_ADDR        remote MCP's public listener, unix:/path (default: off); serves
                         only /mcp and the OAuth routes, for a Funnel sidecar
  BUTACA_MCP_URL         remote MCP's public origin (https://butaca-mcp.<tailnet>.ts.net);
                         required with BUTACA_MCP_ADDR
  BUTACA_APP_URL         the app's tailnet origin (https://butaca.<tailnet>.ts.net), where
                         users consent; required with BUTACA_MCP_ADDR, not BUTACA_MCP_URL
  BUTACA_MCP_REDIRECT_URIS  OAuth redirect URIs hosted clients may register; loopback
                         ones are always allowed
                         (default https://claude.ai/api/mcp/auth_callback)
  BUTACA_LOG_LEVEL       debug, info, warn or error (default info); debug also logs
                         successful health checks
  TZ                     time zone for the snapshot schedule, and imported dates
                         (default UTC)
  BUTACA_CONTACT         an email for provider User-Agents (raises Open Library's limit)
  TMDB_READ_ACCESS_TOKEN enables movie and show search (TMDB v4 read token)
  BUTACA_TMDB_MAX_AGE_DAYS  days TMDB data may be kept (default 180; 0 = no limit). Works
                         are re-fetched 30 days before; what couldn't be refreshed in time
                         is dropped (never your entries). TMDB's terms allow at most
                         6 months: more than ~180, or 0, breaks them.
  HARDCOVER_API_KEY      enables book search on Hardcover (Open Library and AniList need no key)
  IGDB_CLIENT_ID, IGDB_CLIENT_SECRET  enable game search (IGDB, via a Twitch app)
  COMICVINE_API_KEY      enables Western comics search (ComicVine)
  PODCASTINDEX_API_KEY, PODCASTINDEX_API_SECRET  enable podcast search
  BGG_TOKEN              enables board game search (BoardGameGeek app token)
  STEAM_API_KEY          enables the Steam sync (each user sets their Steam ID in Settings;
                         with IGDB, owned games are matched to it by app ID)
  BUTACA_STEAM_API_BASE  Steam Web API base URL (default https://api.steampowered.com; for tests)
  BUTACA_TMDB_API_BASE   TMDB API base URL (default https://api.themoviedb.org/3; for tests)
  BUTACA_ANILIST_API_BASE  AniList GraphQL endpoint (default https://graphql.anilist.co; for tests)
  BUTACA_OPENLIBRARY_API_BASE  Open Library base URL (default https://openlibrary.org; for tests)
  BUTACA_WIKIDATA_API_BASE  Wikidata SPARQL endpoint (default https://query.wikidata.org/sparql; for tests)
  BUTACA_LIST_BATCH      rows a long list loads at a time (default 50; for tests)
  BUTACA_DEMO_STORES     1 to answer for the game stores with the demo library's accounts,
                         and call none of them (for demos and tests); an http:// URL
                         instead is asked first, to hold or fail their syncs (for tests)
`

type config struct {
	DataDir, BackupDir string
	Addr               string
	AllowedLogins      []string
	SnapshotHour       int
	SnapshotMin        int
	LogLevel           slog.Level
	Contact            string
	TMDBMaxAge         time.Duration // 0: no limit
	// ProviderEnv holds the providers' variables (provider.Info's Env
	// and BaseEnv), by name.
	ProviderEnv     map[string]string
	SteamKey        string
	SteamBase       string
	MCPAddr         string // "": remote MCP off
	MCPURL, AppURL  string
	MCPRedirectURIs []string
	ListBatch       int // 0: the app's default
	DemoStores      bool
	DemoStoresAsk   string // asked before each of their syncs; "": nothing is
	// What /healthz holds against: the newest snapshot's age and free
	// disk space. 0: not checked.
	HealthBackupAge time.Duration
	HealthMinFree   uint64
}

func (c config) dbPath() string    { return filepath.Join(c.DataDir, "butaca.db") }
func (c config) coversDir() string { return filepath.Join(c.DataDir, "covers") }

// uploadDir is where serve keeps large uploads while it reads them: the
// container's /tmp is memory.
func (c config) uploadDir() string { return filepath.Join(c.DataDir, "upload-tmp") }

func loadConfig(getenv func(string) string) (config, error) {
	get := func(key, def string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return def
	}
	c := config{
		DataDir:         get("BUTACA_DATA_DIR", "/data"),
		BackupDir:       get("BUTACA_BACKUP_DIR", "/backups"),
		Addr:            get("BUTACA_ADDR", "127.0.0.1:8080"),
		Contact:         get("BUTACA_CONTACT", ""),
		ProviderEnv:     map[string]string{},
		SteamKey:        get("STEAM_API_KEY", ""),
		SteamBase:       get("BUTACA_STEAM_API_BASE", ""),
		MCPAddr:         get("BUTACA_MCP_ADDR", ""),
		MCPURL:          get("BUTACA_MCP_URL", ""),
		AppURL:          get("BUTACA_APP_URL", ""),
		MCPRedirectURIs: list(get("BUTACA_MCP_REDIRECT_URIS", "https://claude.ai/api/mcp/auth_callback")),
	}
	var err error
	if c.DataDir, err = fullPath("BUTACA_DATA_DIR", c.DataDir); err != nil {
		return c, err
	}
	if c.BackupDir, err = fullPath("BUTACA_BACKUP_DIR", c.BackupDir); err != nil {
		return c, err
	}
	for _, p := range registry.All {
		for _, name := range slices.Concat(p.Env, []string{p.BaseEnv}) {
			if v := get(name, ""); v != "" {
				c.ProviderEnv[name] = v
			}
		}
	}
	days, err := strconv.Atoi(get("BUTACA_TMDB_MAX_AGE_DAYS", "180"))
	if err != nil || days < 0 {
		return c, fmt.Errorf("BUTACA_TMDB_MAX_AGE_DAYS: want a number of days, 0 for no limit")
	}
	c.TMDBMaxAge = time.Duration(days) * 24 * time.Hour
	if v := get("BUTACA_LIST_BATCH", ""); v != "" {
		if c.ListBatch, err = strconv.Atoi(v); err != nil || c.ListBatch < 1 {
			return c, fmt.Errorf("BUTACA_LIST_BATCH: want a number of rows")
		}
	}
	hours, err := strconv.Atoi(get("BUTACA_HEALTH_BACKUP_HOURS", "36"))
	if err != nil || hours < 0 || hours > 8760 {
		return c, fmt.Errorf("BUTACA_HEALTH_BACKUP_HOURS: want a number of hours up to 8760 (a year), 0 to not check")
	}
	c.HealthBackupAge = time.Duration(hours) * time.Hour
	mb, err := strconv.ParseUint(get("BUTACA_HEALTH_MIN_FREE_MB", "256"), 10, 32)
	if err != nil {
		return c, fmt.Errorf("BUTACA_HEALTH_MIN_FREE_MB: want a number of megabytes, 0 to not check")
	}
	c.HealthMinFree = mb << 20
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
	} else if _, port, err := net.SplitHostPort(c.Addr); err != nil {
		return c, fmt.Errorf("BUTACA_ADDR: %w", err)
	} else if p, err := net.LookupPort("tcp", port); err == nil && p == 0 { // also "", or "00"
		return c, fmt.Errorf("BUTACA_ADDR %s: it needs a port, or the health check couldn't tell which it got", c.Addr)
	}
	if demo := get("BUTACA_DEMO_STORES", "false"); strings.HasPrefix(demo, "http://") {
		c.DemoStores, c.DemoStoresAsk = true, demo
	} else if c.DemoStores, err = strconv.ParseBool(demo); err != nil {
		return c, fmt.Errorf("BUTACA_DEMO_STORES: want 1, 0 or an http:// URL")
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
		if !ok || !filepath.IsAbs(path) || filepath.Clean(path) == filepath.Clean(strings.TrimPrefix(c.Addr, "unix:")) {
			return c, fmt.Errorf("BUTACA_MCP_ADDR: want unix:/absolute/path, not BUTACA_ADDR's")
		}
		if c.MCPURL == "" || c.AppURL == "" {
			return c, fmt.Errorf("BUTACA_MCP_ADDR needs BUTACA_MCP_URL and BUTACA_APP_URL")
		}
	}
	return c, nil
}

// fullPath is the folder a setting names, tidied, which has to be a full
// path. From a folder reached through a link, "../data" could be the folder
// beside the link, where SQLite used to put the library, or the one beside
// the folder itself, as the system has it: taking either would start an
// empty library for who has theirs in the other.
func fullPath(name, dir string) (string, error) {
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("%s: want a full path, starting with /, not %q", name, dir)
	}
	return filepath.Clean(dir), nil
}

func list(v string) []string {
	var out []string
	for l := range strings.SplitSeq(v, ",") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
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
