package store

import (
	"maps"
	"slices"
	"testing"
)

func TestAddTagReusesTheTagOfThatName(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	a := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	b := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Paper Moons"}))
	check(t, s.AddTag(ctx, u, a, "Rainy  day"))
	check(t, s.AddTag(ctx, u, b, "rainy day"))
	if tags := must[[]Tag](t)(s.Tags(ctx, u)); len(tags) != 1 || tags[0].Name != "Rainy day" {
		t.Errorf("tags %+v", tags)
	}
	for _, e := range []int64{a, b} {
		if got := must[[]Tag](t)(s.EntryTags(ctx, u, e)); len(got) != 1 || got[0].Name != "Rainy day" {
			t.Errorf("entry %d tags %+v", e, got)
		}
	}
}

// SQLite's NOCASE only knows A to Z, and names have other capitals too:
// one person, tag and collection however they're typed. An accent still
// tells two apart.
func TestNamesInAnyAlphabetsCapitals(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u, other := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	theirs := must[int64](t)(s.AddEntry(ctx, other, NewEntry{Type: "movie", Title: "Northbound"}))
	check(t, s.AddTag(ctx, other, theirs, "CATALÀ"))
	must[int64](t)(s.AddPass(ctx, other, theirs, PassInput{Status: "done", Companions: []string{"ÀNGEL"}}))

	with := func(names ...string) []string {
		t.Helper()
		p := must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done", Companions: names}))
		return personNames(must[Pass](t)(s.Pass(ctx, u, p)).Companions)
	}
	with("Àngel", "Νίκος")
	// "Àngel" again, its accent a mark of its own, and "Νίκος" in capitals,
	// where its last letter is another σ.
	if got := with("àngel", "A\u0300NGEL", "ΝΊΚΟΣ"); !slices.Equal(got, []string{"Àngel", "Νίκος"}) {
		t.Errorf("with %q", got)
	}
	if !SameName("Ma\u03b0", "MA\u03ab\u0301") {
		t.Error("a letter whose capital is two characters makes another name")
	}
	if !SameName("Sam  Lee ", "sam lee") {
		t.Error("spaces make another name")
	}
	if got := with("Angel"); !slices.Equal(got, []string{"Angel"}) {
		t.Errorf("Angel is %q", got)
	}
	// An alias names its people first, both of them.
	people := map[string]int64{}
	for _, p := range must[[]PersonSummary](t)(s.People(ctx, u)) {
		people[p.Name] = p.ID
	}
	check(t, s.UpdatePerson(ctx, u, people["Àngel"], "Àngel", "", []string{"Família"}))
	check(t, s.UpdatePerson(ctx, u, people["Νίκος"], "Νίκος", "", []string{"família"}))
	check(t, s.UpdatePerson(ctx, u, people["Νίκος"], "Νίκος", "", []string{" FAMÍLIA ", "Ñu", "ñu"}))
	if p := must[Person](t)(s.Person(ctx, u, people["Νίκος"])); !slices.Equal(p.Aliases, []string{"família", "Ñu"}) {
		t.Errorf("an alias saved again in capitals, and one twice: %q", p.Aliases)
	}
	// One saved twice before names were compared so counts once.
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO person_aliases (user_id, alias, person_id) VALUES (?, 'FAMÍLIA', ?)`, u, people["Νίκος"]); err != nil {
		t.Fatal(err)
	}
	if c := must[PeopleChoices](t)(s.PeopleChoices(ctx, u)); len(c.Aliases) != 2 || !slices.Equal(c.Aliases[0].People, []string{"Νίκος", "Àngel"}) {
		t.Errorf("the aliases a field offers: %q", c.Aliases)
	}
	for _, alias := range []string{"FAMÍLIA", "família"} {
		if got := with(alias); !slices.Equal(got, []string{"Àngel", "Νίκος"}) {
			t.Errorf("%s is %q", alias, got)
		}
	}
	if n := len(must[[]PersonSummary](t)(s.People(ctx, u))); n != 3 {
		t.Errorf("%d people, want 3", n)
	}

	// One saved apart before is still found by the very name, and merging
	// it adds no alias it doesn't need.
	apart := must[int64](t)(s.AddPerson(ctx, u, "àngel"))
	check(t, s.UpdatePerson(ctx, u, apart, "àngel", "", []string{"FAMÍLIA"}))
	if got := with("àngel"); !slices.Equal(got, []string{"àngel"}) {
		t.Errorf("àngel is %q", got)
	}
	if got := with("Àngel", "àngel", "ÀNGEL"); !slices.Equal(got, []string{"Àngel", "àngel"}) {
		t.Errorf("both of them are %q", got)
	}
	for _, n := range []string{"Sam", "sam"} {
		must[int64](t)(s.AddPerson(ctx, u, n))
	}
	if got := with("sam"); !slices.Equal(got, []string{"sam"}) {
		t.Errorf("sam, saved apart from Sam, is %q", got)
	}
	game := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "board_game", Title: "Harbor Lights"}))
	must[int64](t)(s.AddPlay(ctx, u, game, PlayInput{Outcome: "competitive", Others: []string{"Àngel"}, Winners: []string{"àngel"}}))
	won := map[int64]bool{}
	for _, p := range must[[]Play](t)(s.Plays(ctx, u, game))[0].Players {
		won[p.PersonID] = p.Winner
	}
	if want := map[int64]bool{people["Àngel"]: false, apart: true}; !maps.Equal(won, want) {
		t.Errorf("who won: %v, want %v", won, want)
	}
	if m := must[MergeMoves](t)(s.MergePreview(ctx, u, people["Àngel"], apart)); m.NameAlias {
		t.Error("the merge says the name becomes an alias")
	}
	check(t, s.MergePeople(ctx, u, people["Àngel"], apart))
	if p := must[Person](t)(s.Person(ctx, u, people["Àngel"])); !slices.Equal(p.Aliases, []string{"Família"}) {
		t.Errorf("aliases after the merge: %q", p.Aliases)
	}

	for _, name := range []string{"Català", "CATALÀ", "català", "Catala"} {
		check(t, s.AddTag(ctx, u, e, name))
		check(t, s.CollectEntry(ctx, u, e, name, "custom"))
	}
	var tags []string
	for _, tag := range must[[]Tag](t)(s.EntryTags(ctx, u, e)) {
		tags = append(tags, tag.Name)
	}
	if want := []string{"Catala", "Català"}; !slices.Equal(tags, want) {
		t.Errorf("tags %q, want %q", tags, want)
	}
	if got := must[[]string](t)(s.CollectionNames(ctx, u)); !slices.Equal(got, []string{"Catala", "Català"}) {
		t.Errorf("collections %q", got)
	}
	sea := must[int64](t)(s.CollectionByName(ctx, u, "By the sea", "custom"))
	check(t, s.UpdateCollection(ctx, u, sea, "catala", "custom", ""))
	if c := must[Collection](t)(s.CollectionNamed(ctx, u, "catala")); c.ID != sea {
		t.Errorf("catala, saved apart from Catala, is %q", c.Name)
	}
}
