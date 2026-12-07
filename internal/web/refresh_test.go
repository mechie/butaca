package web

import (
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/provider"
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
	contains(t, "after failures", alex.get(entry), "A ferry crew heads north.")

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
