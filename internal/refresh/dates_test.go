package refresh

import (
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/wikidata"
	"github.com/mechie/butaca/internal/store"
)

// datedWikidata knows days for films 1 to 3 and shows 1 and 2, and
// answers with an error while *down.
func datedWikidata(t *testing.T, down *bool) (*wikidata.Linker, *[]string) {
	t.Helper()
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if *down {
			http.Error(w, "down", http.StatusBadRequest)
			return
		}
		queries = append(queries, r.FormValue("query"))
		var rows []string
		for _, d := range []struct{ kind, id, date string }{
			{"movie", "1", "2016-01-01"}, {"movie", "1", "2016-09-22"},
			{"movie", "2", "1974-10-10"}, {"movie", "2", "1975-06-18"}, {"movie", "2", "1975-10-10"},
			{"movie", "3", "1970-01-05"},
			{"tv", "1", "1985-04-12"}, {"tv", "2", "2022-01-01"},
		} {
			rows = append(rows, fmt.Sprintf(`{%q: {"value": %q}, "date": {"value": "%sT00:00:00Z"}}`, d.kind, d.id, d.date))
		}
		w.Write([]byte(`{"results": {"bindings": [` + strings.Join(rows, ",") + `]}}`))
	}))
	t.Cleanup(srv.Close)
	l := wikidata.New(provider.NewClient("wikidata", "test", provider.Limits{}, nil, slog.New(slog.DiscardHandler)))
	l.Endpoint = srv.URL
	return l, &queries
}

func TestDates(t *testing.T) {
	t.Parallel()
	r, st, d, now := setup(t, nil)
	down := true
	linker, queries := datedWikidata(t, &down)
	r.Wikidata = linker
	ctx := t.Context()
	u, err := (&store.Shared{DB: st.DB}).EnsureUser(ctx, "alex@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	works := []struct {
		typ      string
		tmdb     int
		sent     string // by TMDB
		stored   string
		settled  string
		whenDown string
	}{
		{"movie", 1, "2016-01-01", "2016-01-01", "2016-01-01", "2016-01-01"},
		{"movie", 2, "1975-01-01", "1975", "1975-06-18", "1975"},
		{"movie", 3, "1968-01-01", "1968-01-01", "1968", "1968-01-01"},
		{"movie", 4, "1931-01-01", "1931-01-01", "1931", "1931-01-01"},
		{"movie", 5, "2016-03-04", "2016-03-04", "2016-03-04", "2016-03-04"},
		{"show", 1, "1985-01-01", "1985", "1985-04-12", "1985"},
		{"show", 2, "2022-01-01", "2022", "2022-01-01", "2022"},
		{"show", 3, "1999-01-01", "1999", "1999", "1999"},
	}
	ids := make([]int64, len(works))
	for i, w := range works {
		key := "release_date"
		if w.typ == "show" {
			key = "first_air_date"
		}
		a, err := st.AddFromCatalog(ctx, u.ID, store.CatalogWork{Type: w.typ, Title: fmt.Sprint(w.typ, w.tmdb), Source: "tmdb",
			ReleaseDate: provider.Date(w.stored), ExternalIDs: map[string]any{"tmdb": w.tmdb},
			Metadata: fmt.Appendf(nil, `{%q: %q}`, key, w.sent)}, false)
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = a.WorkID
	}
	date := func(id int64) string {
		t.Helper()
		var s string
		if err := d.QueryRow(`SELECT release_date FROM works WHERE id = ?`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}

	if s := jobState(t, r, KindDates, datesKey, struct{}{}); s.Failed || !s.Pending {
		t.Errorf("Wikidata down: %+v, want it tried again", s)
	}
	for i, w := range works {
		if got := date(ids[i]); got != w.whenDown {
			t.Errorf("Wikidata down: %s %d dated %s, want %s", w.typ, w.tmdb, got, w.whenDown)
		}
	}

	down = false
	*now = now.Add(24 * time.Hour)
	if err := r.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	runJobs(t, r)
	if len(*queries) != 1 || !strings.Contains((*queries)[0], `VALUES ?movie { "1" "2" "3" "4" }`) ||
		!strings.Contains((*queries)[0], `VALUES ?tv { "1" "2" "3" }`) {
		t.Fatalf("queries: %q", *queries)
	}
	for i, w := range works {
		if got := date(ids[i]); got != w.settled {
			t.Errorf("%s %d dated %s, want %s", w.typ, w.tmdb, got, w.settled)
		}
	}
}

// More works than fit in a query are asked about in several.
func TestDatesInBatches(t *testing.T) {
	t.Parallel()
	r, _, d, _ := setup(t, nil)
	down := false
	linker, queries := datedWikidata(t, &down)
	r.Wikidata = linker
	if _, err := d.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i <= ?)
		INSERT INTO works (type, title, external_ids, metadata, is_custom)
		SELECT 'movie', 'Film ' || i, json_object('tmdb', 1000 + i), '{"release_date":"1968-01-01"}', 0 FROM n`, wikidata.MaxBatch); err != nil {
		t.Fatal(err)
	}
	if runJob(t, r, KindDates, datesKey, struct{}{}) {
		t.Fatal("the job gave up")
	}
	if len(*queries) != 2 {
		t.Errorf("%d queries, want 2", len(*queries))
	}
}

func TestDatesQueued(t *testing.T) {
	t.Parallel()
	r, _, d, now := setup(t, nil)
	ctx := t.Context()
	at := func() string {
		got, _ := queryJobs(d, KindDates)
		return got[datesKey]
	}
	if err := r.AfterAdd(ctx, "tmdb", "movie", 1); err != nil || at() != "" {
		t.Fatalf("queued with no Wikidata at %q (%v)", at(), err)
	}
	down := false
	r.Wikidata, _ = datedWikidata(t, &down)
	if err := r.AfterAdd(ctx, "anilist", "movie", 1); err != nil || at() != "" {
		t.Errorf("an AniList film queued it at %q (%v)", at(), err)
	}
	if err := r.AfterAdd(ctx, "tmdb", "movie", 1); err != nil || at() != now.Add(linksAfterAdd).Format(tsFormat) {
		t.Errorf("a TMDB film queued it at %q (%v)", at(), err)
	}
	if _, err := d.Exec(`DELETE FROM jobs`); err != nil {
		t.Fatal(err)
	}
	if err := r.Schedule(ctx); err != nil || at() != now.Format(tsFormat) {
		t.Errorf("the daily run queued it at %q (%v)", at(), err)
	}
}
