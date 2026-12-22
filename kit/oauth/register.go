package oauth

import (
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

// HandleRegister is Dynamic Client Registration (RFC 7591). Clients are
// public (no secret) and may register only redirect URIs on the allowed
// list or loopback ones; at most maxClients exist at once.
func (s *Server) HandleRegister(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		writeJSON(w, http.StatusBadRequest, oauthErr("invalid_client_metadata", "want Content-Type: application/json"))
		return
	}
	var m struct {
		RedirectURIs  []string `json:"redirect_uris"`
		ClientName    string   `json:"client_name"`
		GrantTypes    []string `json:"grant_types"`
		ResponseTypes []string `json:"response_types"`
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxForm))
	if err != nil || json.Unmarshal(body, &m) != nil {
		writeJSON(w, http.StatusBadRequest, oauthErr("invalid_client_metadata", "unreadable JSON body"))
		return
	}
	if len(m.RedirectURIs) == 0 || len(m.RedirectURIs) > 5 {
		writeJSON(w, http.StatusBadRequest, oauthErr("invalid_redirect_uri", "redirect_uris: one to five"))
		return
	}
	for _, u := range m.RedirectURIs {
		if !s.allowedRedirect(u) {
			s.log.Info("oauth register: redirect URI not allowed", "client", cleanName(m.ClientName), "redirect_uri", u[:min(len(u), 200)])
			writeJSON(w, http.StatusBadRequest, oauthErr("invalid_redirect_uri", "this server accepts only known clients' redirect URIs"))
			return
		}
	}
	for _, g := range m.GrantTypes {
		if g != "authorization_code" && g != "refresh_token" {
			writeJSON(w, http.StatusBadRequest, oauthErr("invalid_client_metadata", "grant_types: authorization_code and refresh_token only"))
			return
		}
	}
	for _, t := range m.ResponseTypes {
		if t != "code" {
			writeJSON(w, http.StatusBadRequest, oauthErr("invalid_client_metadata", "response_types: code only"))
			return
		}
	}
	name := cleanName(m.ClientName)
	ctx := r.Context()
	now := s.now()
	if _, err := s.Prune(ctx); err != nil {
		s.serverError(w, "oauth register: prune", err)
		return
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM oauth_clients`).Scan(&n); err != nil {
		s.serverError(w, "oauth register", err)
		return
	}
	if n >= maxClients {
		s.log.Warn("oauth register refused: too many clients", "clients", n)
		writeJSON(w, http.StatusServiceUnavailable, oauthErr("temporarily_unavailable", "too many registered clients"))
		return
	}
	id, _ := s.newSecret(kindClient)
	id = id[:len(s.app.Prefix+kindClient)+22] // 132 bits: an identifier, not a secret
	uris, _ := json.Marshal(m.RedirectURIs)
	if _, err := s.db.ExecContext(ctx, `INSERT INTO oauth_clients (id, name, redirect_uris, created_at) VALUES (?, ?, ?, ?)`,
		id, name, string(uris), ts(now)); err != nil {
		s.serverError(w, "oauth register", err)
		return
	}
	s.log.Info("oauth client registered", "client_id", id, "name", name)
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  id,
		"client_id_issued_at":        now.Unix(),
		"client_name":                name,
		"redirect_uris":              m.RedirectURIs,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
		"scope":                      s.app.Scopes(),
	})
}

// cleanName keeps a client's name printable and short; it is shown on
// the consent page (escaped there like any text).
func cleanName(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if r := []rune(s); len(r) > 80 { //nomutant:conditionals-boundary cutting 80 runes to 80 changes nothing
		s = string(r[:80])
	}
	if s == "" {
		s = "MCP client"
	}
	return s
}
