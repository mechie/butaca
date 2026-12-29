package store

import (
	"slices"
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
