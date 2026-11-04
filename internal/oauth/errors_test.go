package oauth

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db"
)

// These endpoints face the internet: a failure inside logs its cause and
// answers only OAuth's server_error, with nothing about the database.
func TestServerErrorsHideCause(t *testing.T) {
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Migrate(t.Context(), d, db.Migrations); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	s, err := New(Config{DB: d, Issuer: "https://butaca-mcp.example.ts.net", AppURL: "https://butaca.example.ts.net",
		RedirectURIs: []string{"https://claude.ai/api/mcp/auth_callback"}, Log: slog.New(slog.NewJSONHandler(&logs, nil))})
	if err != nil {
		t.Fatal(err)
	}
	d.Close()

	const form = "application/x-www-form-urlencoded"
	for _, c := range []struct {
		name, ctype, body string
		h                 http.HandlerFunc
	}{
		{"register", "application/json", `{"redirect_uris":["https://claude.ai/api/mcp/auth_callback"],"client_name":"Claude"}`, s.HandleRegister},
		{"code", form, "grant_type=authorization_code&client_id=c1&code=butaca_c_x&redirect_uri=https%3A%2F%2Fclaude.ai%2Fapi%2Fmcp%2Fauth_callback&code_verifier=" + strings.Repeat("a", 43), s.HandleToken},
		{"refresh", form, "grant_type=refresh_token&client_id=c1&refresh_token=butaca_r_x", s.HandleToken},
		{"revoke", form, "client_id=c1&token=butaca_r_x", s.HandleRevoke},
	} {
		logs.Reset()
		r := httptest.NewRequest(http.MethodPost, "https://butaca-mcp.example.ts.net/oauth/x", strings.NewReader(c.body))
		r.Header.Set("Content-Type", c.ctype)
		w := httptest.NewRecorder()
		c.h(w, r)
		if w.Code != http.StatusInternalServerError {
			t.Errorf("%s: %d %s", c.name, w.Code, w.Body)
			continue
		}
		if got := strings.TrimSpace(w.Body.String()); got != `{"error":"server_error","error_description":"internal error"}` {
			t.Errorf("%s: body %s", c.name, got)
		}
		if !strings.Contains(logs.String(), "database is closed") {
			t.Errorf("%s: the log lacks the cause: %s", c.name, logs.String())
		}
	}
}
