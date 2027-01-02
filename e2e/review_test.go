package e2e

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
)

// fakeTMDB answers the searches and fetches the matching of the example
// watch lists needs, for invented works, so nothing leaves the machine. No
// posters: a cover download would go to TMDB's image host.
func fakeTMDB(t *testing.T) *httptest.Server {
	t.Helper()
	responses := map[string]string{
		"/search/movie?Northbound": `{"results":[{"id":101,"title":"Northbound","release_date":"2024-03-08"}]}`,
		// Two shows of the same name: the matcher can't choose.
		"/search/tv?Paper Moons": `{"results":[{"id":201,"name":"Paper Moons","first_air_date":"2022-04-01","overview":"Two sisters run a lighthouse."},
			{"id":202,"name":"Paper Moons","first_air_date":"1998-09-01","overview":"A puppet show."}]}`,
		"/search/tv?Iron Garden": `{"results":[]}`,
		"/movie/101":             `{"id":101,"title":"Northbound","release_date":"2024-03-08"}`,
		// A namesake, for fixing a match (rematch_test.go).
		"/search/movie?ferry": `{"results":[{"id":102,"title":"Northbound Ferry","release_date":"2019-06-01"},
			{"id":101,"title":"Northbound","release_date":"2024-03-08"}]}`,
		"/movie/102":       `{"id":102,"title":"Northbound Ferry","release_date":"2019-06-01"}`,
		"/movie/102 ca-ES": `{"id":102,"title":"Northbound Ferry","release_date":"2019-06-01"}`,
		"/tv/201": `{"id":201,"name":"Paper Moons","first_air_date":"2022-04-01","seasons":[
			{"id":3001,"season_number":1,"name":"Season 1","air_date":"2022-04-01"},
			{"id":3002,"season_number":2,"name":"Season 2","air_date":"2024-05-10"}]}`,
		// A fetch also asks for the Catalan title. The show's is the same.
		"/movie/101 ca-ES": `{"id":101,"title":"Rumb al Nord","release_date":"2024-03-08"}`,
		"/tv/201 ca-ES":    `{"id":201,"name":"Paper Moons","first_air_date":"2022-04-01"}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer e2e-tmdb-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		key := r.URL.Path
		if strings.HasPrefix(key, "/search/") {
			key += "?" + r.URL.Query().Get("query")
		} else if lang := r.URL.Query().Get("language"); lang != "en-US" {
			key += " " + lang
		}
		body, ok := responses[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// watchLists is the example history's watch lists (a movie and two
// shows), as the Keep import left them.
const watchLists = `[
	{"Type": "movie", "Title": "Northbound", "Hints": {"key": "movie:northbound"},
		"Passes": [{"Status": "done", "Finished": "2024", "Companions": ["Sam"]}]},
	{"Type": "show", "Title": "Iron Garden", "Hints": {"key": "show:iron-garden"},
		"Passes": [{"Status": "in_progress", "Ongoing": true, "Started": "2024"}]},
	{"Type": "show", "Title": "Paper Moons", "Seasons": 2, "Hints": {"key": "show:paper-moons"},
		"Passes": [{"Season": 1, "Status": "dropped", "Finished": "2024", "Notes": "gave up 2 eps in"}]}]`

// TestReviewInLibrary picks a film that's in the library for an import: the
// page that merges the two comes first, Cancel leads back to the import, and
// Merge on to the next.
func TestReviewInLibrary(t *testing.T) {
	s := start(t, withEnv("TMDB_READ_ACCESS_TOKEN=e2e-tmdb-token", "BUTACA_TMDB_API_BASE="+fakeTMDB(t).URL), withImported(`[
		{"Type": "movie", "Title": "ferry", "Hints": {"key": "movie:ferry", "uncertain": true}, "Passes": [{"Status": "done", "Finished": "2019"}]},
		{"Type": "show", "Title": "Iron Garden", "Hints": {"key": "show:iron-garden"}}]`))
	s.open("/add?type=movie&q=ferry&src=tmdb")
	s.tap(`[data-key="tmdb:102"] summary`)
	s.tapToLoad(`[data-key="tmdb:102"] button[name=then][value=none]`)
	film := "/entries/" + s.entryID()

	s.open("/review")
	s.tapToLoad(`form[action="/review/match"] button`)
	item := `main [data-hook=title][href^="/review/"]`
	s.eventually("both to wait for review", func(context.Context) bool { return s.count(item) == 2 })
	s.tapToLoad(item)
	s.wantText("h1", "ferry")
	first := s.path()
	pick := func() {
		t.Helper()
		s.tapToLoad(`form[action="` + first + `/pick"]:has(input[name=work][value="102"]) button`)
		if p := s.path(); !strings.HasPrefix(p, film+"/merge?") {
			t.Fatalf("picking went to %s", p)
		}
	}
	pick()
	s.tapToLoad(`.entry-merge a[data-leave]`)
	if p := s.path(); p != first {
		t.Fatalf("Cancel went to %s", p)
	}
	pick()
	s.tapToLoad(`.entry-merge [data-hook=confirm]`)
	s.wantText("h1", "Iron Garden")
	if toast := s.text("[data-toast]"); !strings.Contains(toast, "Northbound Ferry") {
		t.Errorf("toast %q", toast)
	}
	s.open(film)
	s.wantContains("main", "2019")
}

func TestReviewQueue(t *testing.T) {
	tmdb := fakeTMDB(t)
	s := start(t, withEnv("TMDB_READ_ACCESS_TOKEN=e2e-tmdb-token", "BUTACA_TMDB_API_BASE="+tmdb.URL), withImported(watchLists))

	s.open("/review")
	s.tapToLoad(`form[action="/review/match"] button`)

	// The jobs run in the background: Northbound is matched on its own,
	// the two shows wait for review, and the page shows them as they come.
	s.eventually("the page to say some wait", func(ctx context.Context) bool {
		return strings.Contains(s.textNow(ctx, "main p[role=status]"), "waiting to be matched")
	})
	items := `main [data-hook=title][href^="/review/"]`
	s.eventually("the shows to wait for review", func(ctx context.Context) bool {
		return s.count(items) == 2 && strings.Contains(s.textNow(ctx, "#review-status"), "1 matched")
	})
	s.open("/")
	s.tapToLoad(`main a[href="/review"]`)

	// Paper Moons: pick the 2022 show of the two candidates.
	links := step(s, "review links", chromedp.Evaluate[[][]string](
		`Array.from(document.querySelectorAll('main [data-hook=title]')).map(a => [a.textContent, a.getAttribute('href')])`))
	paper := ""
	for _, l := range links {
		if l[0] == "Paper Moons" {
			paper = l[1]
		}
	}
	if paper == "" {
		t.Fatalf("no Paper Moons to review in %v", links)
	}
	s.open(paper)
	if n := s.count(`form[action$="/pick"]`); n != 2 {
		t.Errorf("%d candidates, want 2", n)
	}
	// Searching again redraws only the results, and the address follows.
	step(s, "mark the page", chromedp.Evaluate[bool](`window.kept = true`))
	s.tap(`form[data-swap] button`)
	s.eventually("the search results", func(context.Context) bool {
		return s.count(`#search-results [data-key="tmdb:201"]`) == 1
	})
	if !step(s, "check the page", chromedp.Evaluate[bool](`window.kept === true`)) {
		t.Error("searching loaded the whole page")
	}
	if p := s.path(); !strings.HasPrefix(p, paper+"?") || !strings.Contains(p, "q=Paper+Moons") {
		t.Errorf("after searching: %s", p)
	}
	s.tapToLoad(`#search-results form[action="` + paper + `/pick"]:has(input[name=work][value="201"]) button`)

	// On to the next one, Iron Garden, which found nothing: keep it.
	if p := s.path(); p == paper || !strings.HasPrefix(p, "/review/") {
		t.Fatalf("after picking: %s", p)
	}
	if n := s.count(`form[action$="/pick"]`); n != 0 {
		t.Errorf("Iron Garden has %d candidates", n)
	}
	if v := s.value(`input[name=q]`); v != "Iron Garden" {
		t.Errorf("search again holds %q", v)
	}
	s.tap(`form[data-swap] button`)
	s.eventually("nothing found, under the search", func(ctx context.Context) bool {
		return strings.Contains(s.textNow(ctx, "#search-status"), "Nothing found")
	})
	s.tapToLoad(`form[action$="/keep"] button`)
	if p := s.path(); p != "/review" {
		t.Fatalf("after the last one: %s", p)
	}
	if n := s.count(items); n != 0 {
		t.Errorf("%d left to review", n)
	}
	if n := s.count(`main p[role=status]`); n != 0 {
		t.Error("home still asks for a review")
	}

	// Paper Moons is TMDB's show now, with its seasons, and its passes.
	s.open(paper)
	s.tapToLoad(`main a[href^="/entries/"]`)
	if n := s.count(`a[href="https://www.themoviedb.org/tv/201"]`); n != 1 {
		t.Errorf("no link to TMDB's show (%d)", n)
	}
	s.wantContains("main", "Season 2")
	s.wantContains("main", "Gave up")

	// With the UI in Catalan, Northbound shows TMDB's Catalan title, the
	// canonical one under it, and the library finds it by either.
	s.open("/settings")
	s.tapToLoad(`form[action="/settings"] input[name=locale][value=ca] + span`)
	s.open("/library?q=northbound")
	s.wantContains(`main a[href^="/entries/"]`, "Rumb al Nord")
	s.tapToLoad(`main a[href^="/entries/"]`)
	s.wantText("h1", "Rumb al Nord")
	s.wantText("[data-hook=other-titles]", "Northbound")
}
