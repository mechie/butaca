package e2e

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// Flows particular to one type of work: shows' seasons, live events'
// details, board game plays.

func TestShowSeasons(t *testing.T) {
	s := start(t)
	s.addByHand("show", "Tidewater", "none", "")
	id := s.entryID()
	seasons := `section:has(form[action$="/seasons"]) li[data-hook=season]`
	s.tapToLoad(`form[action="/entries/` + id + `/seasons"] button`)
	s.tapToLoad(`form[action="/entries/` + id + `/seasons"] button`)
	if n := s.count(seasons); n != 2 {
		t.Fatalf("%d seasons, want 2", n)
	}

	// Log the first season as done; the second stays unstarted.
	log := seasons + `:nth-child(1) a[href^="/entries/` + id + `/log?season="]`
	season := strings.TrimPrefix(s.attr(log, "href"), "/entries/"+id+"/log?season=")
	s.tapToLoad(log)
	if got := s.value(`select[name=season]`); got != season {
		t.Errorf("log sheet season = %q, want %q", got, season)
	}
	s.tap(`label:has(input[name=status][value=done]) span`)
	s.tap(scoreChip(7))
	s.tapToLoad(saveForm)

	s.wantContains("#seasons", "1 of 2 done")
	s.wantContains(seasons+`:nth-child(1) [data-hook=meta]`, "Done")
	s.wantText(seasons+`:nth-child(1) [data-hook=score]`, "7")
	s.wantText(seasons+`:nth-child(2) [data-hook=meta]`, "Not started")
	if got := s.texts("article[id^=pass-] [data-hook=card-head]"); len(got) != 1 || !strings.Contains(got[0], "· ") {
		t.Errorf("passes %q, want one naming its season", got)
	}
	// A finished season's row leads to its pass, and offers no Log.
	if n := s.count(seasons + `:nth-child(1) a[href*="/log?season="]`); n != 0 {
		t.Errorf("the finished season still ends in Log (%d)", n)
	}
	if target := strings.TrimPrefix(s.attr(seasons+`:nth-child(1) a[href^="#pass-"]`, "href"), "#"); s.count(`article[id^=pass-][id="`+target+`"]`) != 1 {
		t.Errorf("the finished season's row points at %q, which is no pass card", target)
	}
	s.open("/library")
	s.wantContains(row(id)+" [data-hook=meta]", "1/2 seasons")

	// Start the second season: its row ends in a tick that opens the done
	// sheet, where a score finishes it.
	s.open("/entries/" + id)
	s.tapToLoad(seasons + `:nth-child(2) a[href^="/entries/` + id + `/log?season="]`)
	s.tap(`label:has(input[name=status][value=in_progress]) span`)
	s.tapToLoad(saveForm)
	s.tap(seasons + `:nth-child(2) a[href^="/passes/"][href*="/finish"]`)
	s.tapToLoad(`[role=dialog] button[name=score][value="9"]`)
	if p := s.path(); p != "/entries/"+id {
		t.Errorf("after the season's tick: %s, want the show's page", p)
	}
	s.wantContains("#seasons", "2 of 2 done")
	s.wantText(seasons+`:nth-child(2) [data-hook=score]`, "9")
}

func TestSplitWholeShowPass(t *testing.T) {
	s := start(t)
	s.addByHand("show", "Tidewater", "none", "")
	id := s.entryID()
	here := "/entries/" + id
	s.tapToLoad(`form[action="` + here + `/seasons"] button`)
	s.tapToLoad(`form[action="` + here + `/seasons"] button`)
	seasons := `section:has(form[action$="/seasons"]) li[data-hook=season]`
	seasonID := func(n int) string {
		href := s.attr(fmt.Sprintf(`%s:nth-child(%d) a[href^="%s/log?season="]`, seasons, n, here), "href")
		return strings.TrimPrefix(href, here+"/log?season=")
	}
	first, second := seasonID(1), seasonID(2)

	// An old record: the whole show, watched once.
	s.open(here + "/log?status=done")
	s.set(`select[name=season]`, "")
	s.tap(scoreChip(8))
	s.tapToLoad(saveForm)
	if got := s.text("#seasons"); strings.Contains(got, "of 2") {
		t.Errorf("seasons head %q counts the seasons as not done", got)
	}
	s.wantContains(`a[href="#watches"] [data-hook=meta]`, "Watched once")
	s.wantText(`a[href="#watches"] [data-hook=score]`, "8")
	if n := s.count(`article[id^=pass-]`); n != 1 {
		t.Errorf("%d pass cards, want the whole-show pass once", n)
	}

	// Split it: it covered both seasons.
	s.tapToLoad(`#watches a[href^="/passes/"][href$="/split"]`)
	split := `form[action$="/split"]`
	s.tapToLoad(split + ` button`)
	if n := s.count(`[role=alert]`); n != 1 {
		t.Errorf("splitting into no seasons: %d alerts, want 1", n)
	}
	s.takeProblems() // its 422
	s.tap(split + ` input[name=season][value="` + first + `"]`)
	s.tap(split + ` input[name=season][value="` + second + `"]`)
	s.tapToLoad(split + ` button`)
	if p := s.path(); p != here {
		t.Errorf("after splitting: %s, want %s", p, here)
	}
	if n := s.count(`a[href="#watches"]`); n != 0 {
		t.Errorf("%d whole-show rows after splitting its only pass", n)
	}
	s.wantContains("#seasons", "2 of 2 done")
	s.wantText(seasons+`:nth-child(1) [data-hook=score]`, "8")
	s.wantText(seasons+`:nth-child(2) [data-hook=score]`, "8")

	// Undo puts the whole-show pass back; split it again.
	s.tapToLoad(`[data-toast] form[action$="/undo"] button`)
	if n := s.count(`a[href="#watches"]`); n != 1 {
		t.Errorf("%d whole-show rows after undoing the split, want 1", n)
	}
	s.tapToLoad(`#watches a[href^="/passes/"][href$="/split"]`)
	s.tap(split + ` input[name=season][value="` + first + `"]`)
	s.tapToLoad(split + ` button`)
	s.wantContains("#seasons", "1 of 2 done")

	// The whole-show pass waits in the Trash.
	s.open("/trash")
	if n := s.count(`a[href="` + here + `"]`); n == 0 {
		t.Error("the whole-show pass isn't in the Trash")
	}
}

func TestLiveEventDetails(t *testing.T) {
	s := start(t)
	event := func(title, venue, city, performers string) string {
		t.Helper()
		s.addByHand("live_event", title, "done", "")
		s.setDate("main", "finished", "2025", "4", "12")
		s.extra("venue")
		s.typeIn(`input[name=venue]`, venue)
		s.extra("city")
		s.typeIn(`input[name=city]`, city)
		s.extra("performers")
		s.typeIn(`input[name=performers]`, performers)
		s.tapToLoad(saveForm)
		return s.entryID()
	}
	first := event("Midnight Brass", "The Old Mill", "Riverton", "The Brass Owls")
	if got, want := s.texts("article[id^=pass-] p[data-hook=facts] span"), []string{"The Old Mill", "Riverton", "The Brass Owls"}; !slices.Equal(got, want) {
		t.Errorf("event details: %q, want %q", got, want)
	}
	// Its edit page shows them open, without jumping into one.
	s.tapToLoad(`article[id^=pass-] a[href^="/passes/"][href$="/edit"]`)
	if f := s.focused(); f != "" {
		t.Errorf("the edit page focuses %q on load", f)
	}

	// The next event's log sheet suggests cities already used.
	s.addByHand("live_event", "Dawn Chorus", "done", "")
	if s.count(`datalist#cities option[value="Riverton"]`) != 1 {
		t.Error("the city field doesn't suggest Riverton")
	}
	s.extra("city")
	s.typeIn(`input[name=city]`, "Lakeport")
	s.tapToLoad(saveForm)
	second := s.entryID()

	// The library filters by city.
	s.open("/library")
	s.tap(`form[action="/library"] details summary`)
	s.set(`form[action="/library"] select[name=city]`, "Riverton")
	s.tapToLoad(`form[action="/library"] button[data-count]`)
	if s.count(row(first)) != 1 || s.count(row(second)) != 0 {
		t.Errorf("city filter on %s: Riverton %d, Lakeport %d rows", s.path(), s.count(row(first)), s.count(row(second)))
	}
}

func TestYearView(t *testing.T) {
	s := start(t)
	finished := func(typ, title, y, m string) string {
		t.Helper()
		s.addByHand(typ, title, "done", "")
		s.setDate("main", "finished", y, m, "")
		s.tapToLoad(saveForm)
		return s.entryID()
	}
	movie := finished("movie", "Amber Coast", "2023", "6")
	book := finished("book", "The Hollow Bell", "2024", "2")
	game := finished("game", "Starlit Forge", "2024", "11")

	// The year in review leads to everything from that year in the
	// Library, by type.
	s.open("/stats/2024")
	s.wantText(`[data-hook=year-pick] > summary`, "2024")
	s.tapToLoad(`#by-type a[href^="/library?year_from="]`)
	if p := s.path(); p != "/library?year_from=2024&year_to=2024&sort=type" {
		t.Errorf("everything from 2024 went to %s", p)
	}
	if got := s.texts("[data-hook=group]"); !slices.Equal(got, []string{"Books · 1", "Games · 1"}) {
		t.Errorf("2024's groups: %q", got)
	}
	for _, id := range []string{book, game} {
		if s.count(row(id)) != 1 {
			t.Errorf("entry %s missing from 2024", id)
		}
	}
	if s.count(row(movie)) != 0 {
		t.Error("the 2023 movie shows in 2024")
	}

	// The year picker leads to the other years, and a type's bar to its
	// titles that year.
	s.open("/stats/2024")
	s.tap(`[data-hook=year-pick] > summary`)
	s.tapToLoad(`[data-hook=year-pick] a[href="/stats/2023"]`)
	s.wantText(`[data-hook=year-pick] > summary`, "2023")
	s.tapToLoad(`#by-type a[href^="/library?type=movie"]`)
	if s.count(row(movie)) != 1 || s.count(row(book)) != 0 {
		t.Errorf("2023's movies on %s", s.path())
	}
}

// Fields that don't fit the types picked step aside: the library's
// type-only filters, and Add's seasons, which only shows have. The
// library's "Unscored only" turns its score range off.
func TestFieldsFitTypes(t *testing.T) {
	s := start(t)
	s.open("/library")
	s.tap(`form[action="/library"] summary`)
	visible := func(sel string) int { return s.count(sel + `:not([hidden])`) }
	hours := `form[action="/library"] label:has(input[name=hours_min])`
	if visible(hours) != 1 {
		t.Fatal("hours filter hidden with no type picked")
	}
	s.tap(`form[action="/library"] label:has(input[name=type][value=book]) span`)
	if visible(hours) != 0 || s.count(`input[name=hours_min]:disabled`) != 1 {
		t.Error("games' hours filter still there with books picked")
	}
	s.tap(`form[action="/library"] label:has(input[name=type][value=game]) span`)
	if visible(hours) != 1 || s.count(`input[name=hours_min]:disabled`) != 0 {
		t.Error("hours filter gone with games picked")
	}
	s.tap(`form[action="/library"] label:has(input[name=unscored])`)
	if n := s.count(`input[name=score_min]:disabled, input[name=score_max]:disabled`); n != 2 {
		t.Errorf("%d score boxes off with unscored ticked, want 2", n)
	}

	s.open("/add")
	seasons := `label:has(input[name=seasons])`
	s.tap(`main > details summary`)
	s.tap(`main > details form label:has(input[name=type][value=movie]) span`)
	if visible(seasons) != 0 {
		t.Error("seasons asked of a movie")
	}
	s.tap(`main > details form label:has(input[name=type][value=show]) span`)
	if visible(seasons) != 1 {
		t.Error("seasons not asked of a show")
	}
}
