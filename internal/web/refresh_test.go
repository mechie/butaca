package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/refresh"
	"github.com/mechie/butaca/internal/store"
)

func toastOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	return toastValues(t, w).Get("m")
}

// toastValues is the toast a response leaves: m its message, t its
// title, s its summary.
func toastValues(t *testing.T, w *httptest.ResponseRecorder) url.Values {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name != toastCookie || c.MaxAge < 0 {
			continue
		}
		raw, err := base64.RawURLEncoding.DecodeString(c.Value)
		if err != nil {
			t.Fatal(err)
		}
		v, err := url.ParseQuery(string(raw))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	return url.Values{}
}

func TestRefresh(t *testing.T) {
	t.Parallel()
	src := &fakeSource{works: map[string]provider.Work{}}
	alex, robin, _ := newCatalogClient(t, src)
	entry := alex.post("/add/catalog", form("source", "tmdb", "id", "101", "type", "movie", "then", "none"))
	contains(t, "menu", alex.get(entry), `action="`+entry+`/refresh"`, "Refresh from TMDB", "<small>Fetched ")

	refresh := func(want string) {
		t.Helper()
		w := alex.req(http.MethodPost, entry+"/refresh", url.Values{})
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != entry {
			t.Fatalf("refresh: %d %s", w.Code, w.Header().Get("Location"))
		}
		if got := toastOf(t, w); got != want {
			t.Errorf("toast %q, want %q", got, want)
		}
	}
	refresh("toast.refresh_same")

	// Less than before: the description and date stay; the title changes.
	thin := fakeWorks["101"]
	thin.Title, thin.ReleaseDate, thin.Raw = "Northbound (Director's Cut)", "", []byte(`{"id":101,"overview":""}`)
	src.works["101"] = thin
	refresh("toast.refreshed")
	contains(t, "after a thin refresh", alex.get(entry), "Northbound (Director&#39;s Cut)", "A ferry crew heads north.", "2024")

	delete(src.works, "101")
	src.err = provider.ErrNotFound
	refresh("toast.refresh_gone")
	src.err = errors.New("timeout")
	refresh("toast.refresh_failed")
	src.err = nil
	blank := fakeWorks["101"]
	blank.Title = " "
	src.works["101"] = blank
	refresh("toast.refresh_failed")
	contains(t, "after failures", alex.get(entry), "A ferry crew heads north.", "Northbound (Director&#39;s Cut)")

	// Fix match on the same work refreshes it.
	src.err = nil
	src.works["101"] = fakeWorks["101"]
	w := alex.req(http.MethodPost, entry+"/match", form("source", "tmdb", "work", "101"))
	if got := toastOf(t, w); got != "toast.refreshed" {
		t.Errorf("same match: toast %q", got)
	}

	if w := robin.req(http.MethodPost, entry+"/refresh", url.Values{}); w.Code != http.StatusNotFound {
		t.Errorf("another user's entry: %d", w.Code)
	}
	own := alex.post("/add", form("type", "movie", "title", "Home Movies", "then", "none"))
	if page := alex.get(own); strings.Contains(page, "/refresh") {
		t.Error("custom work offers a refresh")
	}
	if w := alex.req(http.MethodPost, own+"/refresh", url.Values{}); w.Code != http.StatusNotFound {
		t.Errorf("custom work: %d", w.Code)
	}
}

// withEpisodes is a TMDB source that also gives seasons' episodes.
type withEpisodes struct{ *fakeSource }

func (withEpisodes) Episodes(context.Context, string, int) (json.RawMessage, error) {
	return json.RawMessage(`{"episodes":[]}`), nil
}

// A refreshed TMDB show has its seasons' episodes fetched again too; a
// film has none.
func TestRefreshQueuesEpisodes(t *testing.T) {
	t.Parallel()
	d := dbtest.Migrated(t)
	src := withEpisodes{&fakeSource{works: map[string]provider.Work{}}}
	alex := newApp(t, d, withSources(src), func(c *Config) {
		c.Refresh = &refresh.Refresher{Shared: &store.Shared{DB: d}, Queue: &jobs.Queue{DB: d}, Sources: []provider.Source{src}, Log: slog.New(slog.DiscardHandler)}
	})
	for _, c := range []struct {
		typ, id string
		want    int
	}{{"show", "201", 1}, {"movie", "101", 0}} {
		entry := alex.post("/add/catalog", form("source", "tmdb", "id", c.id, "type", c.typ, "then", "none"))
		if _, err := d.Exec(`DELETE FROM jobs`); err != nil {
			t.Fatal(err)
		}
		alex.post(entry+"/refresh", url.Values{})
		var n int
		if err := d.QueryRow(`SELECT count(*) FROM jobs WHERE kind = ?`, refresh.KindEpisodes).Scan(&n); err != nil || n != c.want {
			t.Errorf("episodes jobs after a %s's refresh: %d, %v", c.typ, n, err)
		}
	}
}
