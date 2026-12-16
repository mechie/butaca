package web

import (
	"context"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"time"
)

type Identity struct {
	Login string // e.g. alex@example.com or alex@github
	Name  string // display name; may be empty
}

type identityKey struct{}

// IdentityFrom returns the identity requireIdentity stored in ctx.
func IdentityFrom(ctx context.Context) Identity {
	id, _ := ctx.Value(identityKey{}).(Identity)
	return id
}

// Headers set by Tailscale Serve, which removes any copies the client sent.
// They can be trusted only because nothing but Serve can reach the app; see
// the sidecar decision in docs/decisions.md.
const (
	loginHeader = "Tailscale-User-Login"
	nameHeader  = "Tailscale-User-Name"
)

// requireIdentity refuses requests without a Tailscale login, or whose login
// isn't in allowed (compared case-insensitively). An empty allow-list
// refuses everyone. A refused login is logged so it can be copied into the
// allow-list on first setup.
func requireIdentity(log *slog.Logger, allowed []string, next http.Handler) http.Handler {
	ok := map[string]bool{}
	for _, l := range allowed {
		if l = strings.ToLower(strings.TrimSpace(l)); l != "" {
			ok[l] = true
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		login := strings.TrimSpace(r.Header.Get(loginHeader))
		if login == "" {
			log.Warn("refused request without identity", "path", r.URL.Path)
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if !ok[strings.ToLower(login)] {
			log.Warn("refused login not in BUTACA_ALLOWED_LOGINS", "login", login, "path", r.URL.Path)
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		id := Identity{Login: login, Name: decodeHeader(r.Header.Get(nameHeader))}
		if rl, ok := w.(*statusRecorder); ok {
			rl.login = login
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), identityKey{}, id)))
	})
}

// decodeHeader undoes the RFC 2047 encoding Tailscale applies to non-ASCII
// header values.
func decodeHeader(v string) string {
	d, err := new(mime.WordDecoder).DecodeHeader(v)
	if err != nil {
		return v
	}
	return d
}

// contentSecurityPolicy allows only same-origin resources: no inline
// scripts or styles, no framing either way, forms post back to the app
// only. Trusted Types keep HTML text out of the DOM: the scripts build
// elements, and the one policy, "butaca" (app.js), passes on the pages
// the server sends.
const contentSecurityPolicy = "default-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'; frame-src 'none'; object-src 'none'; " +
	"require-trusted-types-for 'script'; trusted-types butaca"

// cspFormAction is contentSecurityPolicy with forms also allowed to end
// up at origin.
func cspFormAction(origin string) string {
	return strings.Replace(contentSecurityPolicy, "form-action 'self'", "form-action 'self' "+origin, 1)
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		// Other sites can't load anything from here, not even an image:
		// an <img> that loads or fails would tell them what's in the
		// catalog, and that the visitor is on this tailnet.
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
	login  string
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

// logRequests logs one line per request. It logs the login but no other
// header, and the path without the query string.
func logRequests(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		level := slog.LevelInfo
		if r.URL.Path == "/healthz" && rec.status == http.StatusOK {
			level = slog.LevelDebug
		}
		attrs := []any{
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"ms", time.Since(start).Milliseconds(),
		}
		if rec.login != "" {
			attrs = append(attrs, "login", rec.login)
		}
		log.Log(r.Context(), level, "request", attrs...)
	})
}
