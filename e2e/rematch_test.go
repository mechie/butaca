package e2e

import (
	"context"
	"strings"
	"sync/atomic"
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

// TestFixMatchInLibrary picks a film that's in the library too: the page that
// merges the two comes first, and Cancel leaves both as they were.
func TestFixMatchInLibrary(t *testing.T) {
	s := start(t, withEnv("TMDB_READ_ACCESS_TOKEN=e2e-tmdb-token", "BUTACA_TMDB_API_BASE="+fakeTMDB(t).URL))
	add := func(id string) string {
		t.Helper()
		s.open("/add?type=movie&q=ferry&src=tmdb")
		s.tap(`[data-key="tmdb:` + id + `"] summary`)
		s.tapToLoad(`[data-key="tmdb:` + id + `"] button[name=then][value=none]`)
		return "/entries/" + s.entryID()
	}
	film, ferry := add("101"), add("102")
	pick := func() {
		t.Helper()
		s.open(film + "/match?q=ferry&src=tmdb")
		s.tap(`[data-key="tmdb:102"] summary`)
		s.tapToLoad(`[data-key="tmdb:102"] form[action="` + film + `/match"] button`)
		if p := s.path(); !strings.HasPrefix(p, ferry+"/merge?") {
			t.Fatalf("picking went to %s", p)
		}
	}
	pick()
	s.tapToLoad(`.entry-merge a[data-leave]`)
	if p := s.path(); p != film+"/match" {
		t.Errorf("Cancel went to %s", p)
	}
	s.open(film)
	s.wantText("h1", "Northbound")

	pick()
	s.tapToLoad(`.entry-merge [data-hook=confirm]`)
	if p := s.path(); p != ferry {
		t.Fatalf("merging went to %s", p)
	}
	s.wantText("h1", "Northbound Ferry")
	if toast := s.text("[data-toast]"); !strings.Contains(toast, "Northbound Ferry") {
		t.Errorf("toast %q", toast)
	}
	s.open("/library?type=movie")
	if s.count(`main a[href="`+ferry+`"]`) == 0 || s.count(`main a[href="`+film+`"]`) != 0 {
		t.Error("the library doesn't have just the one kept")
	}
}

// TestFixMatchSeasons moves a show from TMDB to AniList, which finds its
// seasons, then asks which one the season watched is: the one it aired in
// is picked.
func TestFixMatchSeasons(t *testing.T) {
	var requests atomic.Int32
	s := start(t, withEnv("TMDB_READ_ACCESS_TOKEN=e2e-tmdb-token", "BUTACA_TMDB_API_BASE="+fakeTMDB(t).URL, "BUTACA_ANILIST_API_BASE="+fakeAniList(t, &requests).URL))
	s.open("/add?type=show&q=Paper+Moons&src=tmdb")
	s.tap(`[data-key="tmdb:201"] summary`)
	s.tapToLoad(`[data-key="tmdb:201"] button[name=then][value=none]`)
	entry := "/entries/" + s.entryID()
	s.open(entry + "/finish")
	s.set(`main select[name=season]`, s.value(`main select[name=season] option:nth-of-type(3)`))
	s.tapToLoad(`button[name=score][value="7"]:not([hidden])`)

	s.open(entry + "/match?q=Long+River&src=anilist")
	s.tap(`[data-key="anilist:9301"] summary`)
	s.tapToLoad(`[data-key="anilist:9301"] form[action="` + entry + `/match"] button`)
	if p := s.path(); !strings.HasPrefix(p, entry+"/match/seasons?") {
		t.Fatalf("picking a show went to %s", p)
	}
	pick := `.season-picks select`
	s.eventually("AniList's seasons", func(context.Context) bool { return s.count(pick+` option`) == 3 })
	first := s.value(pick + ` option:nth-of-type(1)`)
	if v := s.value(pick); s.count(pick) != 1 || v == first || v == "0" {
		t.Errorf("%d seasons to place, on %s, want AniList's second", s.count(pick), v)
	}
	s.set(pick, first)
	s.tapToLoad(`[data-hook=confirm]`)
	if p := s.path(); p != entry {
		t.Fatalf("after matching: %s", p)
	}
	s.wantText("h1", "Long River")
	s.open(s.attr(`#watches a[href$="/edit"]`, "href"))
	if v := s.value(`main select[name=season]`); v != first {
		t.Errorf("the watch is on %s, want the first season", v)
	}
}
