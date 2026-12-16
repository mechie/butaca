package store

import (
	"reflect"
	"slices"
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

func TestMergePreviewPhoto(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	for _, c := range []struct {
		name       string
		into, from string
		want       bool
	}{
		{"neither has one", "", "", false},
		{"only the merged one has one", "", "from.jpg", true},
		{"both have one", "into.jpg", "from.jpg", false},
		{"only the kept one has one", "into.jpg", "", false},
	} {
		into := must[int64](t)(s.AddPerson(ctx, u, "Into "+c.name))
		from := must[int64](t)(s.AddPerson(ctx, u, "From "+c.name))
		for id, file := range map[int64]string{into: c.into, from: c.from} {
			if file != "" {
				must[string](t)(s.SetPersonPhoto(ctx, u, id, file))
			}
		}
		if m := must[MergeMoves](t)(s.MergePreview(ctx, u, into, from)); m.Photo != c.want {
			t.Errorf("%s: photo moves = %v, want %v", c.name, m.Photo, c.want)
		}
	}
}

func TestUsualGroupsNeedTwoRecords(t *testing.T) {
	t.Parallel()
	names := map[int64]string{1: "Alex", 2: "Sam", 3: "Kit"}
	groups := []group{{alias: "Alex and Sam", ids: []int64{1, 2}}}
	if got := usual([][]int64{{1, 2}, {1, 2}, {3}}, groups, names); !slices.Equal(got, []string{"Alex and Sam", "Kit"}) {
		t.Errorf("a group seen twice: %v", got)
	}
	if got := usual([][]int64{{1, 2}, {3}}, groups, names); !slices.Equal(got, []string{"Alex", "Kit", "Sam"}) {
		t.Errorf("a group seen once: %v", got)
	}
}
