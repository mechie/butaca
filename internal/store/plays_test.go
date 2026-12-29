package store

import (
	"slices"
	"strings"
	"testing"
)

func TestPlayWinnersOnlyInCompetitiveGames(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	game := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "board_game", Title: "Harbor Lights"}))
	winners := func(play int64) int {
		t.Helper()
		var n int
		check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM play_players WHERE play_id = ? AND is_winner = 1`, play).Scan(&n))
		return n
	}
	coop := must[int64](t)(s.AddPlay(ctx, u, game, PlayInput{Outcome: "coop_win", Others: []string{"Sam"}, Winners: []string{"Sam"}}))
	if n := winners(coop); n != 0 {
		t.Errorf("%d winners of a cooperative game", n)
	}
	versus := must[int64](t)(s.AddPlay(ctx, u, game, PlayInput{Outcome: "competitive", Others: []string{"Sam", "Jo"}, Winners: []string{"Sam"}}))
	if n := winners(versus); n != 1 {
		t.Errorf("%d winners of a competitive game, want 1", n)
	}
}

// The play sheet's rows of known people can come back blank or padded:
// a blank one names nobody, and padding doesn't make a new person.
func TestPlayPlayerRowsAreTidied(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	game := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "board_game", Title: "Harbor Lights"}))
	play := must[int64](t)(s.AddPlay(ctx, u, game, PlayInput{Outcome: "competitive",
		Others: []string{"", "  Sam ", " ", "sam", "Jo  Lee"}, Winners: []string{"", " Sam"}}))
	var names string
	var won int
	check(t, s.DB.QueryRowContext(ctx, `SELECT group_concat(p.name, '|' ORDER BY p.name), sum(pp.is_winner) FROM play_players pp
		JOIN people p ON p.id = pp.person_id WHERE pp.play_id = ?`, play).Scan(&names, &won))
	if names != "Jo Lee|Sam" || won != 1 {
		t.Errorf("players %q, %d winners; want Jo Lee|Sam, 1", names, won)
	}
}

// Two people saved apart before their names were compared as one are still
// two in a play and in a pass, and the one who won did.
func TestPeopleNamedAlikeStayTwo(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	game := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "board_game", Title: "Harbor Lights"}))
	for _, names := range [][]string{
		{"\u00c0ngel", "A\u0300ngel"}, // À is one character, then two
		{"Àlex", "ÀLEX"},
		{"Kim", "KIM"},
	} {
		var ids []int64
		for _, name := range names {
			ids = append(ids, must[int64](t)(s.AddPerson(ctx, u, name)))
		}
		first := strings.ToLower(names[0]) // neither's spelling
		for _, others := range [][]string{names, names[:1], {first, names[1]}, {names[0], first}} {
			play := must[int64](t)(s.AddPlay(ctx, u, game, PlayInput{Outcome: "competitive", Others: others, Winners: names[1:]}))
			players := must[[]int64](t)(queryList(ctx, s.DB, scanOne[int64], `SELECT person_id FROM play_players WHERE play_id = ? ORDER BY person_id`, play))
			winners := must[[]int64](t)(queryList(ctx, s.DB, scanOne[int64], `SELECT person_id FROM play_players WHERE play_id = ? AND is_winner`, play))
			if !slices.Equal(players, ids) || !slices.Equal(winners, ids[1:]) {
				t.Errorf("%q, won by %q: players %v, winners %v; want %v, %v", others, names[1:], players, winners, ids, ids[1:])
			}
		}
		// As a form sends them.
		pass := must[int64](t)(s.AddPass(ctx, u, game, PassInput{Status: "done", Companions: SplitNames(strings.Join(names, ", "))}))
		if got := must[Pass](t)(s.Pass(ctx, u, pass)).Companions; len(got) != 2 {
			t.Errorf("a pass with %v, want both", got)
		}
	}
}

func TestCleanNames(t *testing.T) {
	t.Parallel()
	got := cleanNames([]string{" Sam ", "", "SAM", "Jo \t Lee", "   ", "Ana"})
	if want := []string{"Sam", "SAM", "Jo Lee", "Ana"}; !slices.Equal(got, want) {
		t.Errorf("cleanNames: %q, want %q", got, want)
	}
}

// A name saved untidy, before names were tidied, still names its person
// when the play sheet sends it back.
func TestPlayFindsAPersonSavedUntidy(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	game := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "board_game", Title: "Harbor Lights"}))
	var people []int64
	for _, name := range []string{" Jo  Lee", "Ana\tMar", "Sam "} {
		res, err := s.DB.ExecContext(ctx, `INSERT INTO people (user_id, name) VALUES (?, ?)`, u, name)
		check(t, err)
		people = append(people, must[int64](t)(res.LastInsertId()))
	}
	play := must[int64](t)(s.AddPlay(ctx, u, game, PlayInput{Outcome: "competitive",
		Others: []string{" Jo  Lee", "ana mar", "Sam "}, Winners: []string{"Sam "}}))
	got := must[[]int64](t)(queryList(ctx, s.DB, scanOne[int64], `SELECT person_id FROM play_players WHERE play_id = ? AND NOT is_self ORDER BY person_id`, play))
	if !slices.Equal(got, people) {
		t.Errorf("players %v, want the people saved untidy %v", got, people)
	}
	var n int
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM people WHERE user_id = ?`, u).Scan(&n))
	if n != 3 {
		t.Errorf("%d people, want 3", n)
	}
	// A name none of them tidies to is someone new.
	before := n
	must[int64](t)(s.AddPlay(ctx, u, game, PlayInput{Outcome: "competitive", Others: []string{"Jo"}}))
	check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM people WHERE user_id = ?`, u).Scan(&n))
	if n != before+1 {
		t.Errorf("%d people after a new name, want %d", n, before+1)
	}
}
