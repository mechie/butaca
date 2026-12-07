package main

import (
	"fmt"
	"log/slog"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/jobs"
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
               -force after a crash)
  import antennapod -plan BACKUP
               what an AntennaPod backup says: podcasts, years, status (JSON)
  import antennapod -login L [-dry-run] BACKUP
               import L's podcast history from it
  import antennapod -rollback -login L
               trash what AntennaPod imports added
  export -login L [-format json|csv] [-o FILE] [-db FILE]
               L's data as JSON, or a zip of one CSV per table
  healthcheck  exit 0 if the running app reports healthy
  version      print the version

environment:
  BUTACA_DATA_DIR        database and covers folder (default /data)
  BUTACA_BACKUP_DIR      snapshot folder (default /backups)
  BUTACA_ADDR            listen address: unix:/path or host:port (default 127.0.0.1:8080;
                         the image's is unix:/run/butaca/butaca.sock)
  BUTACA_INSECURE_TCP    1 to allow a BUTACA_ADDR beyond loopback, which lets anyone who
                         can connect sign in as any login (default: refused)
  BUTACA_ALLOWED_LOGINS  comma-separated Tailscale logins allowed in (default: none)
  BUTACA_SNAPSHOT_TIME   local time of the nightly snapshot (default 03:30)
  BUTACA_MCP_ADDR        remote MCP's public listener, unix:/path (default: off); serves
                         only /mcp and the OAuth routes, for a Funnel sidecar
  BUTACA_MCP_URL         remote MCP's public origin (https://butaca-mcp.<tailnet>.ts.net);
                         required with BUTACA_MCP_ADDR
  BUTACA_APP_URL         the app's tailnet origin (https://butaca.<tailnet>.ts.net), where
                         users consent; required with BUTACA_MCP_ADDR, not BUTACA_MCP_URL
  BUTACA_MCP_LOGINS      comma-separated logins (also in BUTACA_ALLOWED_LOGINS) that may
                         connect remotely (default: none)
  BUTACA_MCP_REDIRECT_URIS  OAuth redirect URIs clients may register
                         (default https://claude.ai/api/mcp/auth_callback)
  BUTACA_LOG_LEVEL       debug, info, warn or error (default info); debug also logs
                         successful health checks
  TZ                     time zone for snapshot names and schedule, and imported dates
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
`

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
