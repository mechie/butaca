package web

import (
	"bytes"
	"image"
	"image/png"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/store"
)

func TestCoverOnlyForItsEntries(t *testing.T) {
	ctx := t.Context()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(ctx, d, db.Migrations); err != nil {
		t.Fatal(err)
	}
	cs := covers.New(t.TempDir(), "", slog.New(slog.DiscardHandler))
	h := New(Config{DB: d, AllowedLogins: []string{alex, "robin@example.com"}, Log: slog.New(slog.DiscardHandler),
		Version: "test", Covers: cs, IDs: testIDs(t, d)})

	st := &store.Store{DB: d}
	u, err := st.EnsureUser(ctx, alex, "")
	if err != nil {
		t.Fatal(err)
	}
	added, err := st.AddFromCatalog(ctx, u.ID, store.CatalogWork{
		Type: "movie", Title: "Northbound", Source: "tmdb", ExternalIDs: map[string]any{"tmdb": 101},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	const name = "abcdefghijklmnopqrstuvwxyz.jpg"
	if err := os.WriteFile(filepath.Join(cs.Dir, name), []byte("\xff\xd8\xff"), 0o600); err != nil {
		t.Fatal(err)
	}
	thumb := covers.Thumb(name)
	if err := os.WriteFile(filepath.Join(cs.Dir, thumb), []byte("\xff\xd8\xff"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetCover(ctx, added.WorkID, name); err != nil {
		t.Fatal(err)
	}

	c := &client{t: t, h: h, login: alex, ids: testIDs(t, d)}
	// The entry page gives the cover's size when it can read it (this
	// file is only a JPEG's first bytes, so it can't), and the page still
	// renders.
	if body := c.get("/entries/" + c.id(added.EntryID)); !strings.Contains(body, `src="/covers/`+name+`" alt=""`) {
		t.Error("cover without a readable size isn't shown plainly")
	}
	w := c.req(http.MethodGet, "/covers/"+name, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("alex's cover: %d", w.Code)
	}
	if got := w.Header().Get("Cross-Origin-Resource-Policy"); got != "same-origin" {
		t.Errorf("CORP %q", got)
	}
	if got := c.req(http.MethodGet, "/covers/"+thumb, nil).Code; got != http.StatusOK {
		t.Errorf("alex's thumbnail: %d", got)
	}
	for _, f := range []string{name, thumb} {
		if got := c.as("robin@example.com").req(http.MethodGet, "/covers/"+f, nil).Code; got != http.StatusNotFound {
			t.Errorf("robin, without the work: %s %d", f, got)
		}
	}
	// Trashed, the entry no longer shows its cover.
	if err := st.TrashEntry(ctx, u.ID, added.EntryID); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{name, thumb} {
		if got := c.req(http.MethodGet, "/covers/"+f, nil).Code; got != http.StatusNotFound {
			t.Errorf("alex, entry trashed: %s %d", f, got)
		}
	}
}

// A cover's width and height go on its img, so the page doesn't shift
// when it loads.
func TestCoverSizeOnEntry(t *testing.T) {
	ctx := t.Context()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if _, err := db.Migrate(ctx, d, db.Migrations); err != nil {
		t.Fatal(err)
	}
	cs := covers.New(t.TempDir(), "", slog.New(slog.DiscardHandler))
	h := New(Config{DB: d, AllowedLogins: []string{alex}, Log: slog.New(slog.DiscardHandler), Version: "test", Covers: cs, IDs: testIDs(t, d)})
	st := &store.Store{DB: d}
	u, err := st.EnsureUser(ctx, alex, "")
	if err != nil {
		t.Fatal(err)
	}
	added, err := st.AddFromCatalog(ctx, u.ID, store.CatalogWork{Type: "board_game", Title: "Harbour Masters", Source: "bgg", ExternalIDs: map[string]any{"bgg": 7}}, false)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	png.Encode(&buf, image.NewNRGBA(image.Rect(0, 0, 700, 500)))
	name, err := covers.Save(cs.Dir, buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetCover(ctx, added.WorkID, name); err != nil {
		t.Fatal(err)
	}
	c := &client{t: t, h: h, login: alex, ids: testIDs(t, d)}
	if body := c.get("/entries/" + c.id(added.EntryID)); !strings.Contains(body, `src="/covers/`+name+`" width="400" height="285"`) {
		t.Error("entry page without the cover's size")
	}
}
