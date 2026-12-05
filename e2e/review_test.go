package e2e

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
)

// fakeTMDB answers the searches and fetches the matching of the example
// Keep lists needs, for invented works, so nothing leaves the machine. No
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

// importWatchLists commits the example Keep export's watch lists (a
// movie and two shows) into the app's database with the CLI, as the
// owner would.
func (s *session) importWatchLists() {
	s.t.Helper()
	in, err := os.Open("../internal/keep/testdata/export.extracted.jsonl")
	if err != nil {
		s.t.Fatal(err)
	}
	defer in.Close()
	var watch []string
	for sc := bufio.NewScanner(in); sc.Scan(); {
		if strings.Contains(sc.Text(), `"ref":"keep:watch:`) {
			watch = append(watch, sc.Text())
		}
	}
	extracted := filepath.Join(s.t.TempDir(), "watch.jsonl")
	if err := os.WriteFile(extracted, []byte(strings.Join(watch, "\n")+"\n"), 0o644); err != nil {
		s.t.Fatal(err)
	}
	cmd := exec.Command(appBinary, "import", "keep", "-commit", "-kind", "watch", "-login", login,
		"../internal/keep/testdata/export.json", extracted)
	// Its own snapshot folder: the app's startup snapshot may have this
	// second's name.
	cmd.Env = append(append([]string(nil), s.env...), "BUTACA_BACKUP_DIR="+s.t.TempDir())
	if out, err := cmd.CombinedOutput(); err != nil {
		s.t.Fatalf("import: %v\n%s", err, out)
	}
}

func TestReviewQueue(t *testing.T) {
	tmdb := fakeTMDB(t)
	s := start(t, withEnv("TMDB_READ_ACCESS_TOKEN=e2e-tmdb-token", "BUTACA_TMDB_API_BASE="+tmdb.URL))
	s.importWatchLists()

	s.open("/review")
	s.tapToLoad(`form[action="/review/match"] button`)

	// The jobs run in the background: Northbound is matched on its own,
	// the two shows wait for review, and the page shows them as they come.
	s.wantContains("main p.notice", "waiting to be matched")
	items := `main ul.rows a.title[href^="/review/"]`
	s.eventually("the shows to wait for review", func(context.Context) bool {
		return s.count(items) == 2 && strings.Contains(s.text("#review-status"), "Matched: 1")
	})
	s.open("/")
	s.tapToLoad(`main .nudge a[href="/review"]`)

	// Paper Moons: pick the 2022 show of the two candidates.
	links := step(s, "review links", chromedp.Evaluate[[][]string](
		`Array.from(document.querySelectorAll('main ul.rows a.title')).map(a => [a.textContent, a.getAttribute('href')])`))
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
	s.tap(`form[data-swap] button.primary`)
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
	s.tap(`form[data-swap] button.primary`)
	s.eventually("nothing found, under the search", func(context.Context) bool {
		return strings.Contains(s.text("#search-status"), "Nothing found")
	})
	s.tapToLoad(`form[action$="/keep"] button`)
	if p := s.path(); p != "/review" {
		t.Fatalf("after the last one: %s", p)
	}
	if n := s.count(items); n != 0 {
		t.Errorf("%d left to review", n)
	}
	if n := s.count(`main p.notice`); n != 0 {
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
	s.wantContains(`main a.title[href^="/entries/"]`, "Rumb al Nord")
	s.tapToLoad(`main a.title[href^="/entries/"]`)
	s.wantText("header.item h1", "Rumb al Nord")
	s.wantText("header.item p.other-titles", "Northbound")
}
