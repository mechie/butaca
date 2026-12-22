package main

import (
	"context"
	"database/sql"
	"log/slog"
	"net"
	"net/http"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/mcp"
	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/internal/web"
	protocol "github.com/mechie/butaca/kit/mcp"
	"github.com/mechie/butaca/kit/oauth"
	"github.com/mechie/butaca/kit/remote"
)

// remoteMCP is the remote MCP endpoint, when BUTACA_MCP_ADDR is set. Its
// methods do nothing on a nil one, so serve needn't ask whether it is on.
type remoteMCP struct {
	auth     *oauth.Server
	readOnly *sql.DB // the read tools' connection, as for butaca mcp
	ids      *pid.Codec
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
		App: web.OAuthApp, DB: d, Issuer: cfg.MCPURL, AppURL: cfg.AppURL, RedirectURIs: cfg.MCPRedirectURIs,
		AllowedLogins: cfg.AllowedLogins, Log: log,
	})
	if err != nil {
		return nil, err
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
	return &remoteMCP{auth: auth, readOnly: ro, ids: ids, addr: cfg.MCPAddr, ln: ln, log: log}, nil
}

// publicServer is the public listener's HTTP server: tight timeouts and small
// headers, since anyone on the internet can reach it.
func publicServer(auth *oauth.Server, ro *sql.DB, ids *pid.Codec, writes *web.Assistant, log *slog.Logger) *http.Server {
	server := func(g *oauth.Grant) *protocol.Server {
		lib := &mcp.Library{DB: ro, IDs: ids, User: mcp.User{ID: g.UserID, DisplayName: g.UserName, Lang: g.Locale}}
		var tools []protocol.Tool
		if g.Write {
			tools = writes.Tools(web.Grant{ID: g.ID, UserID: g.UserID})
		}
		return lib.NewRemoteServer(version, tools)
	}
	return &http.Server{
		Handler:           remote.Handler(remote.Config{OAuth: auth, Server: server, Log: log}),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      40 * time.Second, // a request runs at most 35 s in all (remote.Limits.Run)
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

// start serves on the listener, with the write tools of writes, sending
// to errc when serving stops.
func (r *remoteMCP) start(errc chan<- error, writes *web.Assistant) {
	if r == nil {
		return
	}
	r.srv = publicServer(r.auth, r.readOnly, r.ids, writes, r.log)
	go func() { errc <- r.srv.Serve(r.ln) }()
	r.log.Info("remote MCP listening", "addr", r.addr, "url", r.auth.Resource())
}

func (r *remoteMCP) shutdown(ctx context.Context) error {
	if r == nil || r.srv == nil {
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
