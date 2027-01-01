package e2e

import (
	"context"
	"strings"
	"testing"

	"github.com/chromedp/chromedp"
)

// TestFixMatch moves an entry onto another provider work from its menu,
// then takes it back with the toast's Undo.
func TestFixMatch(t *testing.T) {
	tmdb := fakeTMDB(t)
	s := start(t, withEnv("TMDB_READ_ACCESS_TOKEN=e2e-tmdb-token", "BUTACA_TMDB_API_BASE="+tmdb.URL))
	s.open("/add?type=movie&q=Northbound&src=tmdb")
	s.tap(`[data-key="tmdb:101"] summary`)
	s.tapToLoad(`[data-key="tmdb:101"] button[name=then][value=none]`)
	id := s.entryID()
	here := "/entries/" + id

	s.tap(`[data-hook=item-menu] > summary`)
	s.tapToLoad(`[data-hook=item-menu] a[href="` + here + `/match"]`)
	if v := s.value(`input[name=q]`); v != "Northbound" {
		t.Errorf("the search starts with %q", v)
	}
	s.wantContains(`#search-results [data-key="tmdb:101"]`, "Matched now") // searched as it opened
	// Searching redraws only the results; the current work, which has no
	// cover, offers only to get one.
	step(s, "mark the page", chromedp.Evaluate[bool](`window.kept = true`))
	s.set(`input[name=q]`, "ferry")
	s.tap(`form[data-swap] button`)
	s.eventually("the search results", func(context.Context) bool {
		return s.count(`#search-results [data-key="tmdb:102"]`) == 1
	})
	if !step(s, "check the page", chromedp.Evaluate[bool](`window.kept === true`)) {
		t.Error("searching loaded the whole page")
	}
	if n := s.count(`[data-key="tmdb:101"] form input[name=work][value="101"]`); n != 1 {
		t.Errorf("the current work has %d forms to get its cover", n)
	}
	s.wantContains(`[data-key="tmdb:101"]`, "Matched now")

	s.tap(`[data-key="tmdb:102"] summary`)
	s.tapToLoad(`[data-key="tmdb:102"] form[action="` + here + `/match"] button`)
	if p := s.path(); p != here {
		t.Fatalf("after picking: %s", p)
	}
	s.wantText("h1", "Northbound Ferry")
	if !strings.Contains(s.text("[data-toast]"), "Northbound Ferry") {
		t.Errorf("toast %q", s.text("[data-toast]"))
	}

	s.tapToLoad(`[data-toast] form[action="` + here + `/undo"] button`)
	s.wantText("h1", "Northbound")
	if href := s.attr(`a[target=_blank][href*="themoviedb.org"]`, "href"); !strings.HasSuffix(href, "/movie/101") {
		t.Errorf("after Undo, its TMDB link is %s", href)
	}
}
