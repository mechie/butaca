package store

import (
	"reflect"
	"testing"
)

func TestPeopleChoices(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	other := user(t, s, "sam@example.com")
	ids := map[string]int64{}
	for _, n := range []string{"Riley", "Morgan", "Jordan", "Casey", "Quinn"} {
		ids[n] = must[int64](t)(s.AddPerson(ctx, u, n))
	}
	check(t, s.UpdatePerson(ctx, u, ids["Riley"], "Riley", "", []string{"the twins"}))
	check(t, s.UpdatePerson(ctx, u, ids["Morgan"], "Morgan", "", []string{"the twins", "Mo"}))
	check(t, s.UpdatePerson(ctx, u, ids["Jordan"], "Jordan", "", []string{"crew"}))
	check(t, s.UpdatePerson(ctx, u, ids["Casey"], "Casey", "", []string{"crew"}))
	check(t, s.TrashPerson(ctx, u, ids["Quinn"]))
	must[int64](t)(s.AddPerson(ctx, other, "Someone Else"))

	movie := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	with := func(names ...string) {
		t.Helper()
		must[int64](t)(s.AddPass(ctx, u, movie, PassInput{Status: "done", Companions: names}))
	}
	// The twins come along together four times (and Riley once alone);
	// the crew only once, so Jordan and Casey count one by one.
	with("the twins")
	with("the twins")
	with("the twins", "Jordan")
	with("Riley", "Morgan")
	with("Riley")
	with("crew")
	with("Jordan")
	game := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "board_game", Title: "Harbour Masters"}))
	must[int64](t)(s.AddPlay(ctx, u, game, PlayInput{Outcome: "coop_win", Played: true, Others: []string{"Casey"}}))
	check(t, s.AddRecommendation(ctx, u, movie, "Mo", "", "", ""))

	c := must[PeopleChoices](t)(s.PeopleChoices(ctx, u))
	if want := []string{"Casey", "Jordan", "Morgan", "Riley"}; !reflect.DeepEqual(c.Names, want) {
		t.Errorf("names %v, want %v (no one trashed, no one else's)", c.Names, want)
	}
	wantAliases := []Alias{
		{"crew", []string{"Casey", "Jordan"}},
		{"Mo", []string{"Morgan"}},
		{"the twins", []string{"Morgan", "Riley"}},
	}
	if !reflect.DeepEqual(c.Aliases, wantAliases) {
		t.Errorf("aliases %v, want %v", c.Aliases, wantAliases)
	}
	wantUsual := map[string][]string{
		"with":        {"the twins", "Jordan", "Casey", "Riley"},
		"played":      {"Casey"},
		"recommended": {"Morgan"},
	}
	if !reflect.DeepEqual(c.Usual, wantUsual) {
		t.Errorf("usual %v, want %v", c.Usual, wantUsual)
	}
}
