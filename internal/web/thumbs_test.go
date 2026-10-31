package web

import (
	"context"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/provider"
)

// manySource finds seven games for any query, each with a picture.
type manySource struct{}

func (manySource) ID() string      { return "igdb" }
func (manySource) Types() []string { return []string{"game"} }
func (manySource) Search(ctx context.Context, typ, query string) ([]provider.Candidate, error) {
	var out []provider.Candidate
	for i := 1; i <= 7; i++ {
		out = append(out, provider.Candidate{Source: "igdb", ID: fmt.Sprint(i), Type: "game", Title: fmt.Sprintf("Game %d", i),
			CoverURL: fmt.Sprintf("https://images.igdb.com/igdb/image/upload/t_cover_big/%d.jpg", i)})
	}
	return out, nil
}
func (manySource) Fetch(ctx context.Context, typ, id string) (*provider.Work, error) {
	return nil, provider.ErrNotFound
}

func TestSearchPagesAndPictures(t *testing.T) {
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(t.Context(), d, db.Migrations); err != nil {
		t.Fatal(err)
	}
	h := New(Config{DB: d, IDs: testIDs(t, d), AllowedLogins: []string{alex}, Version: "test", Log: slog.New(slog.DiscardHandler),
		Sources: []provider.Source{manySource{}}, Covers: covers.New(t.TempDir(), "", slog.New(slog.DiscardHandler))})
	c := &client{t: t, h: h, login: alex, ids: testIDs(t, d)}

	first := c.get("/add?type=game&q=game")
	contains(t, "first page", first, "Game 1", "Game 5", `href="/add?page=2&amp;q=game&amp;src=igdb&amp;type=game" rel="next"`)
	lacks(t, "first page", first, "Game 6", `rel="prev"`)
	second := c.get("/add?type=game&q=game&page=2")
	contains(t, "second page", second, "Game 6", "Game 7", `rel="prev"`)
	lacks(t, "second page", second, "Game 5", `rel="next"`)

	// Each result's picture comes through Butaca, signed.
	m := regexp.MustCompile(`<img class="thumb" src="([^"]+)"`).FindStringSubmatch(first)
	if m == nil || !strings.HasPrefix(m[1], "/add/thumb?") {
		t.Fatalf("no picture link in %s", first)
	}
	link := html.UnescapeString(m[1])
	tampered := strings.Replace(link, "1.jpg", "2.jpg", 1)
	if w := c.req(http.MethodGet, tampered, nil); w.Code != http.StatusNotFound {
		t.Errorf("tampered link: %d", w.Code)
	}
}
