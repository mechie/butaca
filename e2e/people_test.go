package e2e

import (
	"slices"
	"strings"
	"testing"
)

// People fields become chips: who'd be new shows before saving, an alias
// for a group becomes a chip for each, and the empty field offers who
// usually comes along. A person's page lists their titles and takes
// aliases; a duplicate merges in, its name becoming an alias; and a
// recommendation leads to who made it.
func TestPeople(t *testing.T) {
	s := start(t)
	const field, chips, fresh = `input[name=companions]`, `[data-hook$=person-chip]`, `[data-hook=new-person-chip]`
	usual := `[role=listbox] [role=option]`
	with := `article[id^=pass-] [data-hook=people]`

	s.addByHand("movie", "Harbor Lights", "done", "")
	harbor := s.entryID()
	s.typeIn(field, "Riley")
	if s.count(`[data-hook=make][data-value="Riley"]`) != 1 {
		t.Error("no offer to add Riley as someone new")
	}
	s.typeIn(field, ",Morgan\r")
	if n := s.count(fresh); n != 2 {
		t.Errorf("%d chips marked new, want Riley and Morgan", n)
	}
	s.tapToLoad(saveForm)
	s.wantText(with, "With Morgan Riley")

	// Both become "the twins", from their own pages.
	twins := s.attrs(with+` a`, "href")
	if len(twins) != 2 {
		t.Fatalf("pass links to %q, want Morgan and Riley", twins)
	}
	s.tapToLoad(with + ` a[href="` + twins[0] + `"]`)
	s.wantText("h1", "Morgan")
	s.wantText(`section:has(h2) `+row(harbor)+` [data-hook=title]`, "Harbor Lights")
	s.tapToLoad(`a[href="` + twins[0] + `?edit=1"]`)
	s.typeIn(`input[name=aliases]`, "the twins, Άρης ﬆ")
	s.tapToLoad(`form[action="` + twins[0] + `/edit"] [data-hook=save]`)
	s.wantContains("[data-hook=meta]", "Also the twins")
	s.open(twins[1] + "?edit=1")
	s.typeIn(`input[name=aliases]`, "the twins")
	s.tapToLoad(`form[action="` + twins[1] + `/edit"] [data-hook=save]`)

	s.addByHand("movie", "Night Ferry", "done", "")
	s.tap(field)
	if n := s.count(usual); n != 2 {
		t.Errorf("the empty field offers %d people, want Morgan and Riley", n)
	}
	s.typeIn(field, "the tw")
	s.wantContains(`[role=listbox] [data-value="the twins"]`, "Morgan + Riley")
	s.typeIn(field, "\r")
	if n, m := s.count(chips), s.count(fresh); n != 2 || m != 0 {
		t.Errorf("the alias made %d chips (%d new), want two people already known", n, m)
	}
	// Someone new, then Backspace takes them off again.
	s.typeIn(field, "Casey\r")
	if n := s.count(fresh); n != 1 {
		t.Errorf("%d chips marked new after Casey", n)
	}
	s.typeIn(field, "\b")
	if n := s.count(chips); n != 2 {
		t.Errorf("%d chips after Backspace, want 2", n)
	}
	s.tapToLoad(saveForm)
	s.wantText(with, "With Morgan Riley")

	// Together twice now, the twins are the usual pick: one tap for both.
	s.addByHand("movie", "Glass Orchard", "done", "")
	s.tap(field)
	if got := s.attr(usual, "data-value"); got != "the twins" {
		t.Errorf("first usual pick %q, want the twins", got)
	}
	s.tap(usual + `[data-value="the twins"]`)
	if n := s.count(chips); n != 2 {
		t.Errorf("%d chips from the usual pick, want 2", n)
	}
	s.tapToLoad(saveForm)
	s.wantText(with, "With Morgan Riley")

	// In other capitals, as the server reads it: a Greek word ends in
	// another σ.
	s.addByHand("movie", "Paper Moons", "done", "")
	s.typeIn(field, "ΆΡΗσ ﬅ\r")
	if n, m := s.count(chips), s.count(fresh); n != 1 || m != 0 {
		t.Errorf("%d chips (%d new) for an alias in other capitals, want one known", n, m)
	}
	s.tapToLoad(saveForm)
	s.wantText(with, "With Morgan")

	// Typed without picking, "and" separates two people.
	first := s.logDone("movie", "Amber Coast", 0, "Alex and Jordan")
	s.wantText(with, "With Alex Jordan")
	alex := s.attr(with+` a`, "href")
	second := s.logDone("movie", "Velvet Hours", 0, "Alexander")
	dupe := s.attr(with+` a`, "href")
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
	if got, want := s.texts(`main [data-hook=title]`), []string{"Alex", "Jordan", "Morgan", "Riley", "Sam"}; !slices.Equal(got, want) {
		t.Errorf("people after the merge: %q, want %q (aliases aren't people)", got, want)
	}
	// The old name now finds Alex.
	s.logDone("movie", "Cold Current", 0, "Alexander")
	if got := s.attr(with+` a`, "href"); got != alex {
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

	// Of two saved apart as Sam and sam, the one typed comes first.
	s.open("/people")
	s.tap(`header a[href="/people/new"]`)
	s.typeIn(`form[action="/people"] input[name=name]`, "sam")
	s.tapToLoad(`form[action="/people"] button`)
	s.addByHand("movie", "Glass Harbor", "done", "")
	s.typeIn(field, "sam")
	if got := s.attr(usual, "data-value"); got != "sam" {
		t.Errorf("sam offers %q first", got)
	}
}

// A person's back link goes to the list the person was opened from, and
// an entry opened from the person goes back to them: back from it, the
// person still goes back to that list.
func TestPersonBackLink(t *testing.T) {
	s := start(t)
	id := s.logDone("movie", "Cold Current", 0, "Alex")
	s.open("/library?type=movie")
	s.tapToLoad(entryLink(id))
	s.tapToLoad(`article[id^=pass-] [data-hook=people] a[href^="/people/"]`)
	alex := s.path()
	s.wantContains(`a[data-back][href="/library?type=movie"]`, "Library")
	s.tapToLoad(entryLink(id))
	s.wantContains(`a[data-back][href="`+alex+`"]`, "Alex")
	s.tapToLoad(`a[data-back]`)
	if p := s.path(); p != alex {
		t.Fatalf("back from the entry to %s, want %s", p, alex)
	}
	s.wantContains(`a[data-back][href="/library?type=movie"]`, "Library")
	s.open(alex)
	s.wantContains(`a[data-back][href="/library?type=movie"]`, "Library")
	// Their own edit form isn't where they were opened from: saving it
	// keeps the back link.
	s.tapToLoad(`a[href="` + alex + `?edit=1"]`)
	s.tapToLoad(`form[action="` + alex + `/edit"] [data-hook=save]`)
	if p := s.path(); p != alex {
		t.Fatalf("after saving: %s, want %s", p, alex)
	}
	s.wantContains(`a[data-back][href="/library?type=movie"]`, "Library")
}

// Two people whose names differ only in capitals stay two chips, and both
// are saved.
func TestPeopleNamedAlike(t *testing.T) {
	s := start(t)
	names := []string{"Àngel", "àngel"}
	for _, name := range names {
		s.open("/people/new")
		s.typeIn(`form[action="/people"] input[name=name]`, name)
		s.tapToLoad(`form[action="/people"] button`)
		s.wantText("h1", name)
	}
	s.addByHand("movie", "Harbor Lights", "done", "")
	const field, chips = `input[name=companions]`, `[data-hook$=person-chip]`
	for _, end := range []string{"\r", ","} {
		for i, typed := range []string{"àngel", "àngel", "Àngel", "ÀNGEL"} { // the last is the first
			s.typeIn(field, typed+end)
			if n, want := s.count(chips), 1+i/2; n != want {
				t.Errorf("%d chips after typing %s%q, want %d", n, typed, end, want)
			}
			if i == 0 {
				s.wantContains(chips, "àngel")
			}
		}
		if n := s.count(`[data-hook=new-person-chip]`); n != 0 {
			t.Errorf("%d chips for someone new", n)
		}
		if end == "\r" {
			s.typeIn(field, "\b\b")
		}
	}
	s.tapToLoad(saveForm)
	s.wantText(`article[id^=pass-] [data-hook=people]`, "With Àngel àngel")
}
