// Package remote is the public listener for remote MCP: the MCP endpoint
// (Streamable HTTP, stateless) and the OAuth routes clients reach from the
// internet, behind a Tailscale Funnel on a node of its own. It serves
// nothing else: not the app, not /healthz. Identity headers mean nothing
// here; every MCP request is authenticated by its bearer token alone, and
// reads only that token's user's library through the task tools, or
// changes it through the write tools when the user allowed that.
//
// See docs/research/mcp.md for the design.
package remote

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/mechie/butaca/internal/mcp"
	"github.com/mechie/butaca/internal/oauth"
	"github.com/mechie/butaca/internal/pid"
)

type Limits struct {
	PerGrant        int           // MCP requests a minute per grant
	PerUser         int           // MCP requests a minute per user, all grants together
	UserConcurrency int           // MCP requests at once per user
	Concurrency     int           // MCP requests at once overall
	Wait            time.Duration // how long a request waits for a free slot
	// Run bounds a request, from its arrival: authenticating, waiting
	// for a slot (at most Wait) and a batch's calls together. What's
	// past it doesn't start, and a write in it doesn't commit. It stays
	// under the server's WriteTimeout, so no change commits after the
	// reply can't be sent. 0: no limit.
	Run        time.Duration
	Token      int // token and revocation requests a minute, overall
	Register   int // registrations an hour, overall
	FailedAuth int // refused MCP requests a minute, overall, before 429s
}

// DefaultLimits are the design's numbers.
var DefaultLimits = Limits{
	PerGrant: 60, PerUser: 120, UserConcurrency: 1, Concurrency: 2, Wait: 15 * time.Second, Run: 35 * time.Second,
	Token: 60, Register: 10, FailedAuth: 120,
}

// Config is what the public handler needs.
type Config struct {
	OAuth   *oauth.Server
	DB      *sql.DB    // read-only (db.OpenReadOnly), for the tools
	IDs     *pid.Codec // the tools' opaque IDs
	Version string
	Log     *slog.Logger
	Timeout time.Duration // per tool call; 0: 10 seconds
	// WriteTools makes the write tools for a grant the user allowed to
	// change the library (web.Assistant); nil: none are offered.
	WriteTools func(grantID, userID int64) []mcp.Tool
	Limits     Limits // zero: DefaultLimits
	Now        func() time.Time
}

// maxBody bounds an MCP request; tool arguments are small.
const maxBody = 256 << 10

type handler struct {
	Config
	perGrant, perUser *limiter
	token, register   *limiter
	failedAuth        *limiter
	slots             *slots
	origin            string
}

func Handler(cfg Config) http.Handler {
	h := newHandler(cfg)
	o := h.OAuth
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", o.HandleResourceMetadata)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", o.HandleResourceMetadata)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", o.HandleServerMetadata)
	mux.Handle("POST /oauth/register", h.limited(h.register, o.HandleRegister))
	mux.Handle("POST /oauth/token", h.limited(h.token, o.HandleToken))
	mux.Handle("POST /oauth/revoke", h.limited(h.token, o.HandleRevoke))
	mux.HandleFunc("/mcp", h.mcp)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	})
	return logRequests(h.Log, headers(mux))
}

// newHandler fills in cfg's defaults and makes the limiters.
func newHandler(cfg Config) *handler {
	if cfg.Limits == (Limits{}) {
		cfg.Limits = DefaultLimits
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 10 * time.Second
	}
	l := cfg.Limits
	return &handler{
		Config:     cfg,
		perGrant:   newLimiter(l.PerGrant, time.Minute, cfg.Now),
		perUser:    newLimiter(l.PerUser, time.Minute, cfg.Now),
		token:      newLimiter(l.Token, time.Minute, cfg.Now),
		register:   newLimiter(l.Register, time.Hour, cfg.Now),
		failedAuth: newLimiter(l.FailedAuth, time.Minute, cfg.Now),
		slots:      newSlots(l.UserConcurrency, l.Concurrency),
		origin:     cfg.OAuth.Issuer(),
	}
}

// limited runs next while the shared bucket has room, else answers 429.
func (h *handler) limited(l *limiter, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ok, retry := l.allow(""); !ok {
			tooMany(w, retry)
			return
		}
		next(w, r)
	})
}

func tooMany(w http.ResponseWriter, retry time.Duration) {
	secs := int(retry/time.Second) + 1
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	http.Error(w, "too many requests", http.StatusTooManyRequests)
}

func (h *handler) mcp(w http.ResponseWriter, r *http.Request) {
	// MCP's transport spec: refuse foreign Origins (DNS rebinding). Hosted
	// assistants and CLI agents send none.
	if o := r.Header.Get("Origin"); o != "" && o != h.origin {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	if h.Limits.Run > 0 {
		ctx, cancel := context.WithTimeout(r.Context(), h.Limits.Run)
		defer cancel()
		r = r.WithContext(ctx)
	}
	g, err := h.OAuth.Authenticate(r.Context(), r)
	if err != nil {
		if !errors.Is(err, oauth.ErrNoToken) && !errors.Is(err, oauth.ErrInvalidToken) {
			h.Log.Error("mcp authenticate", "err", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		if ok, retry := h.failedAuth.allow(""); !ok {
			tooMany(w, retry)
			return
		}
		h.OAuth.Challenge(w, err)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if ok, retry := h.perGrant.allow("g" + strconv.FormatInt(g.ID, 10)); !ok {
		tooMany(w, retry)
		return
	}
	if ok, retry := h.perUser.allow("u" + strconv.FormatInt(g.UserID, 10)); !ok {
		tooMany(w, retry)
		return
	}
	release, ok := h.slots.acquire(r.Context(), g.UserID, h.Limits.Wait)
	if !ok {
		tooMany(w, time.Second)
		return
	}
	defer release()
	lib := &mcp.Library{DB: h.DB, IDs: h.IDs, User: mcp.User{ID: g.UserID, DisplayName: g.UserName, Lang: g.Locale}}
	var writes []mcp.Tool
	if g.Write && h.WriteTools != nil {
		writes = h.WriteTools(g.ID, g.UserID)
	}
	srv := lib.NewRemoteServer(h.Version, writes)
	srv.Timeout = h.Timeout
	srv.Log = h.Log.With("user_id", g.UserID, "grant_id", g.ID)
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	srv.ServeHTTP(w, r)
}

// headers: nothing here is a page, a frame or cacheable.
func headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// logRequests logs one line per request: method, path (no query string,
// which an OAuth client might misuse for a secret) and status. No headers:
// Authorization carries the token.
func logRequests(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		log.Info("mcp request", "method", r.Method, "path", r.URL.Path, "status", rec.status,
			"ms", time.Since(start).Milliseconds())
	})
}
