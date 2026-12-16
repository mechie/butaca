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
	if want := []string{"Sam", "Jo Lee", "Ana"}; !slices.Equal(got, want) {
		t.Errorf("cleanNames: %q, want %q", got, want)
	}
}
