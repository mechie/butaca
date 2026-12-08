package e2e

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// Flows that organize the library: saved views, collections, people,
// tags and recommendations.

// logDone adds a work by hand and saves the log sheet as done with a score
// (0: none) and companions (""), and returns the entry's ID.
func (s *session) logDone(typ, title string, score int, companions string) string {
	s.t.Helper()
	s.addByHand(typ, title, "done", "")
	if score > 0 {
		s.tap(scoreChip(score))
	}
	if companions != "" {
		s.typeIn(`input[name=companions]`, companions)
	}
	s.tapToLoad(saveForm)
	return s.entryID()
}

// confirmDelete taps the danger button of a confirmation page.
func (s *session) confirmDelete() {
	s.t.Helper()
	s.tapToLoad(`[data-hook=confirm]`)
}

// restore restores an item of kind with id from the Trash.
func (s *session) restore(kind, id string) {
	s.t.Helper()
	s.open("/trash")
	s.tapToLoad(`li:has(input[name=kind][value=` + kind + `]):has(input[name=id][value="` + id + `"]) button`)
}

func TestSavedViews(t *testing.T) {
	s := start(t)
	film := s.logDone("movie", "Paper Moons", 8, "")
	book := s.logDone("book", "Salt Roads", 7, "")

	// Filter the library to movies and save that as a view.
	s.open("/library")
	s.tap(`form[action="/library"] details summary`)
	s.wantText(`form[action="/library"] button[data-count]`, "Show 2 titles")
	s.tap(`form[action="/library"] label:has(input[name=type][value=movie]) span`)
	s.eventually("the filter sheet to count one title", func(context.Context) bool {
		return s.text(`form[action="/library"] button[data-count]`) == "Show 1 title"
	})
	// A typed filter counts as it's typed, before the field is left.
	s.typeIn(`form[action="/library"] input[name=score_min]`, "9")
	s.eventually("the filter sheet to count no titles", func(context.Context) bool {
		return s.text(`form[action="/library"] button[data-count]`) == "Show 0 titles"
	})
	s.set(`form[action="/library"] input[name=score_min]`, "")
	// So does Unscored only, on and off again.
	s.tap(`form[action="/library"] input[name=unscored]`)
	s.eventually("Unscored only to count no titles", func(context.Context) bool {
		return s.text(`form[action="/library"] button[data-count]`) == "Show 0 titles"
	})
	s.tap(`form[action="/library"] input[name=unscored]`)
	s.eventually("the count back after Unscored only", func(context.Context) bool {
		return s.text(`form[action="/library"] button[data-count]`) == "Show 1 title"
	})
	s.tapToLoad(`form[action="/library"] button[data-count]`)
	if s.count(row(film)) != 1 || s.count(row(book)) != 0 {
		t.Fatalf("filtering to movies on %s: movie %d, book %d rows", s.path(), s.count(row(film)), s.count(row(book)))
	}
	s.tap(`[data-hook=save-view] > summary`)
	s.typeIn(`[data-hook=save-view] input[name=name]`, "Films")
	s.tapToLoad(`[data-hook=save-view] button`)
	const view = "/library?type=movie"
	if p := s.path(); p != view {
		t.Errorf("after saving: %s, want %s", p, view)
	}
	chip := `main nav a[href="` + view + `"]`
	s.wantText(chip, "Films")
	if got := s.attr(chip, "aria-current"); got != "page" {
		t.Errorf("the saved view's chip isn't current: aria-current = %q", got)
	}
	if s.count(`[data-hook=save-view]`) != 0 {
		t.Error("a saved view offers to save it again")
	}

	// From the unfiltered library, the chip brings the view back.
	s.tapToLoad(`[data-hook=tabs] a[href="/library"]`)
	if s.count(row(book)) != 1 {
		t.Error("the unfiltered library misses the book")
	}
	if s.count(chip+`[aria-current]`) != 0 {
		t.Error("the view's chip is current on the unfiltered library")
	}
	s.tapToLoad(chip)
	if s.count(row(film)) != 1 || s.count(row(book)) != 0 {
		t.Errorf("the saved view shows movie %d, book %d rows", s.count(row(film)), s.count(row(book)))
	}

	// Deleting asks first; the Trash brings it back.
	del := `a[href^="/views/"][href$="/delete"]`
	viewID := strings.Split(s.attr(del, "href"), "/")[2]
	s.tapToLoad(del)
	s.confirmDelete()
	if p := s.path(); p != view {
		t.Errorf("after deleting the view: %s, want %s", p, view)
	}
	if s.count(chip) != 0 {
		t.Error("the deleted view still has a chip")
	}
	s.restore("view", viewID)
	s.open("/library")
	s.wantText(chip, "Films")
}

func TestCollections(t *testing.T) {
	s := start(t)
	collect := func(name string) {
		t.Helper()
		form := `form[action="/entries/` + s.entryID() + `/collections"]`
		s.tap(`details:has(` + form + `) > summary`)
		s.typeIn(form+` input[name=name]`, name)
		s.tapToLoad(form + ` button`)
	}

	// The first work names a new collection; the others find it by name,
	// whatever the case.
	s.addByHand("book", "The Lantern Road", "none", "")
	first := s.entryID()
	collect("Lantern Cycle")
	link := `[data-hook=title][href^="/collections/"]`
	s.wantText(link, "Lantern Cycle")
	s.wantText(`li:has(`+link+`) [data-hook=meta]`, "Series · 0 of 1 done")
	here := s.attr(link, "href")

	s.logDone("book", "The Ember Gate", 9, "")
	collect("lantern cycle")
	s.addByHand("book", "The Last Lamp", "backlog", "")
	third := s.entryID()
	collect("Lantern Cycle")
	s.wantText(`li:has([data-hook=title][href="`+here+`"]) [data-hook=meta]`, "Series · 1 of 3 done")

	s.tapToLoad(`[data-hook=title][href="` + here + `"]`)
	s.wantText("h1", "Lantern Cycle")
	s.wantText("[data-hook=meta]", "Series · 1 of 3 done")
	order := func(want ...string) {
		t.Helper()
		if got := s.texts(`main ol.rows [data-hook=title]`); !slices.Equal(got, want) {
			t.Errorf("collection order: %q, want %q", got, want)
		}
	}
	order("The Lantern Road", "The Ember Gate", "The Last Lamp")
	if s.count(`main ol button`) != 0 {
		t.Error("reorder buttons show outside edit mode")
	}

	// Reorder and remove in edit mode.
	s.tapToLoad(`a[href="` + here + `?edit=1"]`)
	s.tapToLoad(row(third) + ` button[name=dir][value=up]`)
	if p := s.path(); p != here+"?edit=1" {
		t.Errorf("after moving: %s, want %s?edit=1", p, here)
	}
	order("The Lantern Road", "The Last Lamp", "The Ember Gate")
	s.tapToLoad(row(first) + ` form[action$="/remove"] button`)
	order("The Last Lamp", "The Ember Gate")
	s.wantText("[data-hook=meta]", "Series · 1 of 2 done")

	// Rename and change the kind.
	s.set(`form[action="`+here+`/edit"] input[name=name]`, "Lantern Saga")
	s.set(`form[action="`+here+`/edit"] select[name=kind]`, "franchise")
	s.tapToLoad(`form[action="` + here + `/edit"] [data-hook=save]`)
	s.wantText("h1", "Lantern Saga")
	s.wantText("[data-hook=meta]", "Franchise · 1 of 2 done")

	// The removed book no longer lists it; the others do.
	s.open("/entries/" + first)
	if s.count(`[data-hook=title][href="`+here+`"]`) != 0 {
		t.Error("the removed book still lists the collection")
	}
	s.open("/collections")
	s.wantText(`[data-hook=title][href="`+here+`"]`, "Lantern Saga")
	s.wantText(`li:has([data-hook=title][href="`+here+`"]) [data-hook=meta]`, "Franchise · 1 of 2 done")

	// Delete it, then restore it from the Trash.
	s.open(here + "?edit=1")
	s.tapToLoad(`a[href="` + here + `/delete"]`)
	s.wantContains("main form p", "Lantern Saga")
	s.confirmDelete()
	if p := s.path(); p != "/collections" {
		t.Errorf("after deleting: %s, want /collections", p)
	}
	if s.count(`[data-hook=title][href="`+here+`"]`) != 0 {
		t.Error("the deleted collection is still listed")
	}
	s.restore("collection", strings.TrimPrefix(here, "/collections/"))
	s.open("/collections")
	s.wantText(`li:has([data-hook=title][href="`+here+`"]) [data-hook=meta]`, "Franchise · 1 of 2 done")

	// A collection made from its own page starts empty.
	s.tap(`header a[href="/collections/new"]`)
	s.typeIn(`form[action="/collections"] input[name=name]`, "Rainy Day Picks")
	s.set(`form[action="/collections"] select[name=kind]`, "custom")
	s.tapToLoad(`form[action="/collections"] [data-hook=save]`)
	s.wantText("h1", "Rainy Day Picks")
	s.wantText("[data-hook=meta]", "Collection · 0 of 0 done")
}

func TestPeopleMergeAndRecommendations(t *testing.T) {
	s := start(t)
	first := s.logDone("movie", "Harbor Lights", 0, "Alex")
	alex := s.attr(`article[id^=pass-] [data-hook=people] a`, "href")
	second := s.logDone("movie", "Night Ferry", 0, "Alexander")
	dupe := s.attr(`article[id^=pass-] [data-hook=people] a`, "href")
	if alex == dupe {
		t.Fatalf("Alex and Alexander are one person (%s) before the merge", alex)
	}

	// Someone added from the people page.
	s.open("/people")
	s.tap(`header a[href="/people/new"]`)
	s.typeIn(`form[action="/people"] input[name=name]`, "Sam")
	s.tapToLoad(`form[action="/people"] button`)
	s.wantText("h1", "Sam")
	sam := s.path()

	// Fold Alexander into Alex.
	s.open(alex + "?edit=1")
	s.set(`form[action="`+alex+`/merge"] select[name=from]`, strings.TrimPrefix(dupe, "/people/"))
	s.tapToLoad(`form[action="` + alex + `/merge"] button`)
	// It asks first, saying what moves.
	s.wantContains(`main form[action="`+alex+`/merge"] ul`, "1 pass together moves over")
	s.tapToLoad(`main form[action="` + alex + `/merge"] [data-hook=confirm]`)
	s.wantContains(`[data-toast]`, "Merged Alexander in · 1 pass")
	if p := s.path(); p != alex {
		t.Errorf("after merging: %s, want %s", p, alex)
	}
	s.wantContains("[data-hook=meta]", "Also Alexander")
	for _, id := range []string{first, second} {
		if s.count(row(id)) != 1 {
			t.Errorf("entry %s missing from Alex's page after the merge", id)
		}
	}
	s.open("/people")
	if got := s.texts(`main [data-hook=title]`); !slices.Equal(got, []string{"Alex", "Sam"}) {
		t.Errorf("people after the merge: %q, want Alex and Sam", got)
	}
	// The old name now finds Alex.
	s.logDone("movie", "Cold Current", 0, "Alexander")
	if got := s.attr(`article[id^=pass-] [data-hook=people] a`, "href"); got != alex {
		t.Errorf("Alexander now links to %s, want %s", got, alex)
	}

	// A recommendation from Sam shows on the item, on Sam's page and in
	// the library's filter.
	s.addByHand("book", "The Quiet Shore", "backlog", "")
	book := s.entryID()
	form := `form[action="/entries/` + book + `/recommendations"]`
	s.tap(`details:has(` + form + `) summary`)
	s.typeIn(form+` input[name=people]`, "Sam")
	s.typeIn(form+` input[name=note]`, "said it's short")
	s.tapToLoad(form + ` button`)
	if got := s.attr(`[data-hook=people] a[href^="/people/"]`, "href"); got != sam {
		t.Errorf("recommendation links to %s, want %s", got, sam)
	}
	s.open(sam)
	if s.count(row(book)) != 1 {
		t.Error("the book is missing from Sam's recommendations")
	}
	s.open("/library?recommender=" + strings.TrimPrefix(sam, "/people/"))
	if s.count(row(book)) != 1 || s.count(row(first)) != 0 {
		t.Error("the library's recommender filter doesn't pick Sam's book alone")
	}
}

func TestTags(t *testing.T) {
	s := start(t)
	tagged := s.logDone("movie", "Velvet Hours", 8, "")
	other := s.logDone("movie", "Granite Bay", 6, "")
	s.open("/entries/" + tagged)
	s.tap(`details:has(form[action$="/tags"]) > summary`)
	s.typeIn(`form[action$="/tags"] input[name=tag]`, "comfort")
	s.tapToLoad(`form[action$="/tags"] button`)
	tag := `[data-hook=tags] a[href^="/library?tag="]`
	s.wantText(tag, "comfort")

	// The tag links to the library filtered by it.
	s.tapToLoad(tag)
	if s.count(row(tagged)) != 1 || s.count(row(other)) != 0 {
		t.Errorf("the tag's library on %s: tagged %d, other %d rows", s.path(), s.count(row(tagged)), s.count(row(other)))
	}

	// Its chip removes it.
	s.open("/entries/" + tagged)
	s.tapToLoad(`form[action*="/tags/"][action$="/remove"] button`)
	if s.count(tag) != 0 {
		t.Error("the tag is still on the item")
	}
}
