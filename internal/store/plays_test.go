package store

import "testing"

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
