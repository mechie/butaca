package main

import (
	"context"
	"database/sql"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/oauth"
	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/internal/remote"
)

// remoteMCP is the remote MCP endpoint, when BUTACA_MCP_ADDR is set. Its
// methods do nothing on a nil one, so serve needn't ask whether it is on.
type remoteMCP struct {
	auth     *oauth.Server
	readOnly *sql.DB // the tools' connection, as for butaca mcp
	addr     string
	ln       net.Listener
	srv      *http.Server
	log      *slog.Logger
}

// remoteSetup opens the remote MCP endpoint's database connection and
// listener, or returns nil when it is off.
func remoteSetup(ctx context.Context, cfg config, d *sql.DB, ids *pid.Codec, log *slog.Logger) (*remoteMCP, error) {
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
	ln, err := listen(cfg.MCPAddr)
	if err != nil {
		ro.Close()
		return nil, err
	}
	return &remoteMCP{auth: auth, readOnly: ro, addr: cfg.MCPAddr, ln: ln, srv: publicServer(auth, ro, ids, log), log: log}, nil
}

// publicServer is the public listener's HTTP server: tight timeouts and small
// headers, since anyone on the internet can reach it.
func publicServer(auth *oauth.Server, ro *sql.DB, ids *pid.Codec, log *slog.Logger) *http.Server {
	return &http.Server{
		Handler:           remote.Handler(remote.Config{OAuth: auth, DB: ro, IDs: ids, Version: version, Log: log}),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      40 * time.Second, // a call may wait 15 s for a slot, then run 10 s
		IdleTimeout:       time.Minute,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
}

// authServer is nil when remote MCP is off, for web.Config.
func (r *remoteMCP) authServer() *oauth.Server {
	if r == nil {
		return nil
	}
	return r.auth
}

// start serves on the listener, sending to errc when serving stops.
func (r *remoteMCP) start(errc chan<- error) {
	if r == nil {
		return
	}
	go func() { errc <- r.srv.Serve(r.ln) }()
	r.log.Info("remote MCP listening", "addr", r.addr, "url", r.auth.Resource())
}

func (r *remoteMCP) shutdown(ctx context.Context) error {
	if r == nil {
		return nil
	}
	return r.srv.Shutdown(ctx)
}

// close releases what remoteSetup opened, whether or not it started.
func (r *remoteMCP) close() {
	if r == nil {
		return
	}
	r.ln.Close()
	r.readOnly.Close()
}
