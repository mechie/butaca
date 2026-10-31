package main

import (
	"context"
	"database/sql"
	"log/slog"
	"net/http"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/oauth"
	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/internal/remote"
)

// remoteMCP is the remote MCP endpoint's setup, when BUTACA_MCP_ADDR is set.
type remoteMCP struct {
	auth     *oauth.Server
	readOnly *sql.DB // the tools' connection, as for butaca mcp
}

// remoteSetup returns the remote MCP setup, or nil when it is off.
func remoteSetup(ctx context.Context, cfg config, d *sql.DB, log *slog.Logger) (*remoteMCP, error) {
	if cfg.MCPAddr == "" {
		return nil, nil
	}
	auth, err := oauth.New(oauth.Config{
		DB: d, Issuer: cfg.MCPURL, AppURL: cfg.AppURL, RedirectURIs: cfg.MCPRedirectURIs,
		AllowedLogins: cfg.AllowedLogins, MCPLogins: cfg.MCPLogins, Log: log,
	})
	if err != nil {
		return nil, err
	}
	if !auth.AnyAccess() {
		log.Warn("remote MCP is on but no login in BUTACA_MCP_LOGINS is also in BUTACA_ALLOWED_LOGINS: nobody can connect")
	}
	ro, err := db.OpenReadOnly(ctx, cfg.dbPath())
	if err != nil {
		return nil, err
	}
	return &remoteMCP{auth: auth, readOnly: ro}, nil
}

// authServer is nil when remote MCP is off, for web.Config.
func (r *remoteMCP) authServer() *oauth.Server {
	if r == nil {
		return nil
	}
	return r.auth
}

// server is the public listener's HTTP server: tight timeouts and small
// headers, since anyone on the internet can reach it.
func (r *remoteMCP) server(log *slog.Logger, ids *pid.Codec) *http.Server {
	return &http.Server{
		Handler:           remote.Handler(remote.Config{OAuth: r.auth, DB: r.readOnly, IDs: ids, Version: version, Log: log}),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      40 * time.Second, // a call may wait 15 s for a slot, then run 10 s
		IdleTimeout:       time.Minute,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
}
