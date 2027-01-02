package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/provider"
)

// pageForm is what the one form of a page that asks about seasons or a
// merge sends as it is.
func pageForm(page string) url.Values {
	f := url.Values{}
	for _, m := range regexp.MustCompile(`<input type="(?:hidden|checkbox)" name="(\w+)" value="([^"]*)"`).FindAllStringSubmatch(page, -1) {
		f.Add(m[1], m[2])
	}
	for _, m := range regexp.MustCompile(`<input type="radio" name="(\w+)" value="(\w+)" checked`).FindAllStringSubmatch(page, -1) {
		f.Add(m[1], m[2])
	}
	for _, m := range regexp.MustCompile(`(?s)<select name="(\w+)".*?<option value="(\w+)" selected`).FindAllStringSubmatch(page, -1) {
		f.Add(m[1], m[2])
	}
	return f
}

// FuzzFixMatch moves a show with a pass on one of its seasons onto a
// work whatever the provider sends: titles, translated titles and
// seasons ("number:name;…"). The same work again is a refresh. Fix
// match never fails with a 500, and afterwards the entry's page and
// the library still load, with the users' passes all there. (Slow, a
// server per input: FuzzRematch fuzzes the store underneath.)
func FuzzFixMatch(f *testing.F) {
	f.Add("Paper Moons II", "", "1:One;2:Two", false, byte(1))
	f.Add(" ", "Llunes", "1:One", false, byte(2))
	f.Add("Paper Moons", " \t", "1:;2: ;3:Three", true, byte(2))
	f.Add("Paper Moons", "", "0:Specials;1:One;1:Again;-4:", true, byte(0))
	f.Add("Harbour", "Port", "", false, byte(1))
	f.Add("Paper Moons II", "", "1:One;2:Two", false, byte(1|4|8))
	f.Add("Paper Moons II", "", "1:One;3:Three", false, byte(1|4|16))
	f.Fuzz(func(t *testing.T, title, ca, seasons string, same bool, on byte) {
		if len(seasons) > 200 {
			return
		}
		src := &fakeSource{}
		alex, robin, d := newCatalogClient(t, src)
		entry := alex.post("/add/catalog", form("source", "tmdb", "id", "201", "type", "show", "then", "none"))
		robin.post("/add/catalog", form("source", "tmdb", "id", "201", "type", "show", "then", "none"))
		ids := regexp.MustCompile(`href="`+entry+`/log\?season=(`+idRE+`)"`).FindAllStringSubmatch(alex.get(entry), -1)
		season := "" // whole show
		if int(on)%3 < len(ids) && on%3 != 2 {
			season = ids[on%3][1]
		}
		alex.post(entry+"/log", form("season", season, "status", "done", "finished_y", "2024", "score", "7"))
		passes := func() string {
			var n string
			if err := d.QueryRowContext(t.Context(), `SELECT count(*) || '/' || count(p.season_work_id)
				FROM passes p WHERE p.deleted_at IS NULL`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}
		before := passes()

		id := "301"
		if same {
			id = "201"
		}
		w := provider.Work{Candidate: provider.Candidate{Source: "tmdb", ID: id, Type: "show", Title: title},
			ExternalIDs: map[string]any{"tmdb": id}, Titles: map[string]string{"ca": ca}}
		for part := range strings.SplitSeq(seasons, ";") {
			num, name, ok := strings.Cut(part, ":")
			n, err := strconv.Atoi(num)
			if !ok || err != nil {
				continue
			}
			w.Seasons = append(w.Seasons, provider.Season{Number: n, Title: name,
				ExternalIDs: map[string]any{"tmdb": 5000 + len(w.Seasons)}})
		}
		src.works = map[string]provider.Work{id: w}
		if on&4 != 0 {
			// Alex has the work already: the Fix match merges (if it's
			// titled, else it can't be added).
			alex.req(http.MethodPost, "/add/catalog", form("source", "tmdb", "id", id, "type", "show", "then", "none"))
		}
		if on&8 != 0 {
			// Notes that only fit apart, joined by a merge.
			if _, err := d.ExecContext(t.Context(), `UPDATE library_entries SET notes = printf('%.*c', 6000, char(97 + id % 3))`); err != nil {
				t.Fatal(err)
			}
		}

		res := alex.req(http.MethodPost, entry+"/match", form("source", "tmdb", "work", id))
		switch {
		case res.Code == http.StatusSeeOther, res.Code == http.StatusBadGateway:
		default:
			t.Fatalf("Fix match: %d\n%s", res.Code, res.Body.String())
		}
		to := entry
		if res.Code == http.StatusSeeOther {
			to = res.Header().Get("Location")
		}
		if path, _, asked := strings.Cut(to, "?"); asked {
			// Which season is which, or what merging does: as the page has it.
			r := alex.req(http.MethodPost, path, pageForm(alex.get(to)))
			if r.Code != http.StatusSeeOther {
				t.Fatalf("%s: %d\n%s", to, r.Code, r.Body.String())
			}
			to = r.Header().Get("Location")
		}
		for _, path := range []string{to, "/library"} {
			if r := alex.req(http.MethodGet, path, nil); r.Code != http.StatusOK {
				t.Fatalf("%s after Fix match: %d\n%s", path, r.Code, r.Body.String())
			}
		}
		if after := passes(); after != before {
			t.Errorf("passes %s, were %s", after, before)
		}
		if on&16 != 0 && res.Code == http.StatusSeeOther {
			// The provider sends the work again, with a season more.
			w.Seasons = append(w.Seasons, provider.Season{Number: len(w.Seasons) + 1, Title: "More",
				ExternalIDs: map[string]any{"tmdb": 5000 + len(w.Seasons)}})
			src.works = map[string]provider.Work{id: w}
			again := alex.req(http.MethodPost, to+"/match", form("source", "tmdb", "work", id))
			if again.Code != http.StatusSeeOther && again.Code != http.StatusBadGateway {
				t.Fatalf("again: %d\n%s", again.Code, again.Body.String())
			}
			for _, path := range []string{to, "/library"} {
				if r := alex.req(http.MethodGet, path, nil); r.Code != http.StatusOK {
					t.Fatalf("%s after the refresh: %d\n%s", path, r.Code, r.Body.String())
				}
			}
			if after := passes(); after != before {
				t.Errorf("refreshed: passes %s, were %s", after, before)
			}
		}
	})
}
