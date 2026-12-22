package main

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/internal/web"
	"github.com/mechie/butaca/kit/oauth"
)

// TestPublicServerTools: a token gets the write tools only when its user
// allowed changes. The endpoint itself is tested in kit/remote.
func TestPublicServerTools(t *testing.T) {
	t.Parallel()
	rw, path := dbtest.MigratedFile(t)
	if _, err := rw.Exec(`INSERT INTO users (id, display_name, auth_subject) VALUES (1, 'Alex', 'alex@example.com')`); err != nil {
		t.Fatal(err)
	}
	ro, err := db.OpenReadOnly(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	ids, err := pid.Load(t.Context(), rw)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := oauth.New(oauth.Config{App: web.OAuthApp, DB: rw, Issuer: "https://butaca-mcp.example.ts.net", AppURL: "https://butaca.example.ts.net",
		RedirectURIs: []string{"https://claude.ai/api/mcp/auth_callback"}, AllowedLogins: []string{"alex@example.com"}})
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	h := publicServer(auth, ro, ids, web.NewAssistant(web.Config{DB: rw, IDs: ids, Log: log}), log).Handler
	for _, write := range []bool{false, true} {
		token, _, err := auth.NewToken(t.Context(), 1, "Agent", oauth.Year, write)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		var got struct {
			Result struct{ Tools []struct{ Name string } }
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatalf("%d %s: %v", w.Code, w.Body, err)
		}
		var names []string
		for _, tool := range got.Result.Tools {
			names = append(names, tool.Name)
		}
		if !slices.Contains(names, "backlog") || slices.Contains(names, "add_work") != write {
			t.Errorf("write %v: tools %v", write, names)
		}
	}
}
