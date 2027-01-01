package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
)

// table says who is on a play, the score and a trophy by those who have
// one: "me 41, Alex, Sam 12 won".
func table(t *testing.T, s *Store, play int64) string {
	t.Helper()
	return strings.Join(must[[]string](t)(queryList(t.Context(), s.DB, scanOne[string], `
		SELECT coalesce(pe.name, 'me') || iif(pp.score IS NULL, '', ' ' || pp.score) || iif(pp.is_winner, ' won', '')
		FROM play_players pp LEFT JOIN people pe ON pe.id = pp.person_id WHERE pp.play_id = ? ORDER BY pe.name`, play)), ", ")
}

// told is a play's changes as the history tells them, newest first, with
// "undo" on those it offers to undo.
func told(t *testing.T, s *Store, u, entry int64) []string {
	t.Helper()
	var out []string
	for _, c := range must[[]Change](t)(s.History(t.Context(), u, entry)) {
		if c.Table != "plays" {
			continue
		}
		line := strings.TrimSpace(c.Op + " " + c.Label)
		for _, f := range c.Fields {
			line += fmt.Sprintf("; %s %s > %s", f.Field, f.Before, f.After)
		}
		if c.Undoable && !c.Superseded {
			line += "; undo"
		}
		out = append(out, line)
	}
	return out
}

func wantTold(t *testing.T, s *Store, u, entry int64, want ...string) {
	t.Helper()
	if got := told(t, s, u, entry); !slices.Equal(got, want) {
		t.Errorf("history:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func named(t *testing.T, s *Store, name string) (id int64) {
	t.Helper()
	check(t, s.DB.QueryRowContext(t.Context(), `SELECT id FROM people WHERE name = ?`, name).Scan(&id))
	return id
}

func loggedPlay(t *testing.T) (s *Store, u, game, play int64) {
	t.Helper()
	s = newStore(t)
	u = user(t, s, "alex@example.com")
	game = must[int64](t)(s.AddEntry(t.Context(), u, NewEntry{Type: "board_game", Title: "Harbor Lights"}))
	play = must[int64](t)(s.AddPlay(t.Context(), u, game, PlayInput{Date: "2026-11-13", Outcome: "competitive", Played: true, MyScore: 41,
		Others: []string{"Alex", "Jordan"}, Winners: []string{"Jordan"}, Notes: "Close."}))
	return s, u, game, play
}

func TestUpdatePlay(t *testing.T) {
	t.Parallel()
	s, u, game, play := loggedPlay(t)
	ctx := t.Context()
	// An imported play can have everyone's score.
	_, err := s.DB.ExecContext(ctx, `UPDATE play_players SET score = 30 WHERE person_id = (SELECT id FROM people WHERE name = 'Alex')`)
	check(t, err)
	alex, sam := named(t, s, "Alex"), must[int64](t)(s.AddPerson(ctx, u, "Sam"))

	check(t, s.UpdatePlay(ctx, u, play, PlayInput{Date: "2026-11", Outcome: "competitive", Played: true, IWon: true, MyScore: 43,
		People: []int64{alex}, PeopleWon: []int64{sam}, Others: []string{"Robin"}}))
	if got, want := table(t, s, play), "me 43 won, Alex 30, Robin, Sam won"; got != want {
		t.Errorf("players %q, want %q", got, want)
	}
	p := must[Play](t)(s.Play(ctx, u, play))
	if p.Date != "2026-11" || p.Outcome != "competitive" || p.Notes != "" || p.EntryID != game || len(p.Players) != 4 {
		t.Errorf("play %+v", p)
	}

	// Nobody wins a co-op play, someone in the Trash included, who stays.
	check(t, s.TrashPerson(ctx, u, sam))
	check(t, s.UpdatePlay(ctx, u, play, PlayInput{Outcome: "coop_win", IWon: true, People: []int64{alex}, PeopleWon: []int64{alex}}))
	if got, want := table(t, s, play), "Alex 30, Sam"; got != want {
		t.Errorf("a co-op play's players %q, want %q", got, want)
	}
	// Picked before they went to the Trash, they're on it once.
	check(t, s.UpdatePlay(ctx, u, play, PlayInput{Outcome: "competitive", People: []int64{sam}, PeopleWon: []int64{sam}}))
	if got, want := table(t, s, play), "Sam won"; got != want {
		t.Errorf("players %q, want %q", got, want)
	}
}

// A form left open names people by ID: one merged meanwhile is who they
// were merged into, once.
func TestUpdatePlayFollowsMerges(t *testing.T) {
	t.Parallel()
	s, u, _, play := loggedPlay(t)
	ctx := t.Context()
	alex, jordan := named(t, s, "Alex"), named(t, s, "Jordan")
	jo, jj := must[int64](t)(s.AddPerson(ctx, u, "Jo")), must[int64](t)(s.AddPerson(ctx, u, "JJ"))
	check(t, s.MergePeople(ctx, u, jo, jordan))
	check(t, s.MergePeople(ctx, u, jj, jo))
	check(t, s.UpdatePlay(ctx, u, play, PlayInput{Outcome: "competitive", People: []int64{alex, jordan, jj}, PeopleWon: []int64{jo}}))
	if got, want := table(t, s, play), "Alex, JJ won"; got != want {
		t.Errorf("players %q, want %q", got, want)
	}
}

func TestUpdatePlayScore(t *testing.T) {
	t.Parallel()
	s, u, _, play := loggedPlay(t)
	for score, want := range []string{"me", "me 1", "me 2"} {
		check(t, s.UpdatePlay(t.Context(), u, play, PlayInput{Outcome: "competitive", Played: true, MyScore: score}))
		if got := table(t, s, play); got != want {
			t.Errorf("score %d: players %q, want %q", score, got, want)
		}
	}
}

// Someone merged by mistake and brought back is themselves again, on the
// plays logged since: an edit keeps them, and one that takes them off is
// undone.
func TestUpdatePlayBackFromMerge(t *testing.T) {
	t.Parallel()
	s, u, game, _ := loggedPlay(t)
	ctx := t.Context()
	jordan, alex := named(t, s, "Jordan"), named(t, s, "Alex")
	check(t, s.MergePeople(ctx, u, alex, jordan))
	check(t, s.Restore(ctx, u, "person", jordan))
	in := PlayInput{Date: "2026-11-20", Outcome: "competitive", People: []int64{jordan}, PeopleWon: []int64{jordan}}
	play := must[int64](t)(s.AddPlay(ctx, u, game, in))
	in.Notes = "Close."
	check(t, s.UpdatePlay(ctx, u, play, in))
	if got, want := table(t, s, play), "Jordan won"; got != want {
		t.Fatalf("players %q, want %q", got, want)
	}
	in.Notes, in.People, in.PeopleWon = "Far.", []int64{alex}, nil
	check(t, s.UpdatePlay(ctx, u, play, in))
	undo := func() {
		t.Helper()
		off := must[[]Change](t)(s.History(ctx, u, game))[0]
		if off.Superseded {
			t.Errorf("Undo not offered: %+v", off)
		}
		check(t, s.UndoChange(ctx, u, game, off.ID))
		if got, want := table(t, s, play), "Jordan won"; got != want {
			t.Errorf("undone to %q, want %q", got, want)
		}
	}
	undo()
	check(t, s.UpdatePlay(ctx, u, play, in))
	check(t, s.TrashPerson(ctx, u, jordan))
	undo()

	// Merged the other way round after all.
	check(t, s.Restore(ctx, u, "person", jordan))
	check(t, s.MergePeople(ctx, u, alex, jordan))
	check(t, s.Restore(ctx, u, "person", jordan))
	check(t, s.MergePeople(ctx, u, jordan, alex))
	in.People = []int64{alex, jordan}
	check(t, s.UpdatePlay(ctx, u, play, in))
	if got, want := table(t, s, play), "Jordan"; got != want {
		t.Errorf("players %q, want %q", got, want)
	}
	// As trashing Jordan left them when it kept who they were merged into.
	must[sql.Result](t)(s.DB.ExecContext(ctx, `UPDATE people SET merged_into = ?, deleted_at = '2026-11-21T00:00:00Z' WHERE id = ?`, alex, jordan))
	if now := must[[]PersonRef](t)(s.PeopleNow(ctx, u, []int64{jordan})); len(now) != 1 {
		t.Errorf("merged into each other: %+v", now)
	}
}

func TestUpdatePlayRefuses(t *testing.T) {
	t.Parallel()
	s, u, game, play := loggedPlay(t)
	ctx := t.Context()
	other := user(t, s, "robin@example.com")
	theirs := must[int64](t)(s.AddPerson(ctx, other, "Kai"))
	ok := PlayInput{Outcome: "competitive", Played: true}
	crowd := make([]int64, MaxPeople)
	before := table(t, s, play)
	for name, tc := range map[string]struct {
		user  int64
		in    PlayInput
		field string // "" for not found
	}{
		"another user's play":   {other, ok, ""},
		"another user's person": {u, PlayInput{Outcome: "competitive", People: []int64{theirs}}, ""},
		"another user's winner": {u, PlayInput{Outcome: "competitive", PeopleWon: []int64{theirs}}, ""},
		"nobody":                {u, PlayInput{Outcome: "competitive", People: []int64{0}}, ""},
		"a full table":          {u, PlayInput{Outcome: "competitive", People: crowd}, ""},
		"as many winners":       {u, PlayInput{Outcome: "competitive", PeopleWon: crowd}, ""},
		"no outcome":            {u, PlayInput{}, "outcome"},
		"long notes":            {u, PlayInput{Outcome: "competitive", Notes: strings.Repeat("a", MaxNotes+1)}, "notes"},
		"a crowd":               {u, PlayInput{Outcome: "competitive", People: crowd, Others: []string{"Sam"}}, "players"},
		"a crowd that won":      {u, PlayInput{Outcome: "competitive", PeopleWon: crowd, Winners: []string{"Sam"}}, "players"},
	} {
		err := s.UpdatePlay(ctx, tc.user, play, tc.in)
		if tc.field == "" && !errors.Is(err, ErrNotFound) || tc.field != "" && !isInvalid(err, tc.field) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := s.Play(ctx, other, play); !errors.Is(err, ErrNotFound) {
		t.Errorf("another user reads it: %v", err)
	}
	if got := table(t, s, play); got != before {
		t.Errorf("a refused edit left %q, was %q", got, before)
	}
	must[int64](t)(s.TrashPlay(ctx, u, play))
	if err := s.UpdatePlay(ctx, u, play, ok); !errors.Is(err, ErrNotFound) {
		t.Errorf("a play in the Trash: %v", err)
	}
	check(t, s.Restore(ctx, u, "play", play))
	check(t, s.TrashEntry(ctx, u, game))
	if err := s.UpdatePlay(ctx, u, play, ok); !errors.Is(err, ErrNotFound) {
		t.Errorf("a play of a game in the Trash: %v", err)
	}
	if _, err := s.Play(ctx, u, play); !errors.Is(err, ErrNotFound) {
		t.Errorf("a play of a game in the Trash is read: %v", err)
	}
}

// A save that changes nothing logs nothing, a score of 0 included, which
// an import can have and no page shows.
func TestUpdatePlayUnchanged(t *testing.T) {
	t.Parallel()
	s, u, game, play := loggedPlay(t)
	ctx := t.Context()
	_, err := s.DB.ExecContext(ctx, `UPDATE play_players SET score = 0`)
	check(t, err)
	last := must[int64](t)(s.LastChange(ctx, u, game))
	alex, jordan := named(t, s, "Alex"), named(t, s, "Jordan")
	check(t, s.UpdatePlay(ctx, u, play, PlayInput{Date: "2026-11-13", Outcome: "competitive", Played: true,
		People: []int64{alex, jordan}, PeopleWon: []int64{jordan}, Notes: "Close."}))
	if now := must[int64](t)(s.LastChange(ctx, u, game)); now != last {
		t.Errorf("logged changes %d to %d", last+1, now)
	}
}

// The history tells a save as one change, whatever it touched, and undoes
// it as one.
func TestPlayEditHistory(t *testing.T) {
	t.Parallel()
	s, u, game, play := loggedPlay(t)
	ctx := t.Context()
	logged := `insert; date  > 2026-11-13; notes  > Close.; outcome  > competitive; players  > ["","Alex","Jordan"]; winners  > ["Jordan"]; my_score  > 41; undo`
	wantTold(t, s, u, game, logged)

	alex := named(t, s, "Alex")
	was := table(t, s, play)
	check(t, s.UpdatePlay(ctx, u, play, PlayInput{Date: "2026-11-14", Outcome: "competitive", Played: true, MyScore: 43,
		People: []int64{alex}, Others: []string{"Sam"}, Winners: []string{"Sam"}, Notes: "Close."}))
	edited := table(t, s, play)
	edit := `update 2026-11-14; date 2026-11-13 > 2026-11-14; players ["","Alex","Jordan"] > ["","Alex","Sam"]; winners ["Jordan"] > ["Sam"]; my_score 41 > 43; undo`
	wantTold(t, s, u, game, edit, logged)

	// Undone, and the undo undone.
	newest := func() int64 { return must[[]Change](t)(s.History(ctx, u, game))[0].ID }
	check(t, s.UndoChange(ctx, u, game, newest()))
	if got := table(t, s, play); got != was {
		t.Errorf("undone: %q, was %q", got, was)
	}
	wantTold(t, s, u, game,
		`update 2026-11-13; date 2026-11-14 > 2026-11-13; players ["","Alex","Sam"] > ["","Alex","Jordan"]; winners ["Sam"] > ["Jordan"]; my_score 43 > 41; undo`,
		strings.TrimSuffix(edit, "; undo"), logged)
	check(t, s.UndoChange(ctx, u, game, newest()))
	if got := table(t, s, play); got != edited {
		t.Errorf("redone: %q, was %q", got, edited)
	}

	// Only who won: told by the day it's on, and the older edit of the same
	// people can't be undone under it.
	before := newest()
	check(t, s.UpdatePlay(ctx, u, play, PlayInput{Date: "2026-11-14", Outcome: "competitive", Played: true, MyScore: 43,
		People: []int64{alex}, Others: []string{"Sam"}, PeopleWon: []int64{alex}, Notes: "Close."}))
	if got, want := told(t, s, u, game)[0], `update 2026-11-14; winners ["Sam"] > ["Alex"]; undo`; got != want {
		t.Errorf("told %q, want %q", got, want)
	}
	if err := s.UndoChange(ctx, u, game, before); !isInvalid(err, "undo") {
		t.Errorf("undoing under a later edit: %v", err)
	}
	// Only the history's own lines can be undone, not a part of one.
	var part int64
	check(t, s.DB.QueryRowContext(ctx, `SELECT min(id) FROM change_log WHERE table_name = 'play_players' AND op = 'delete'`).Scan(&part))
	if err := s.UndoChange(ctx, u, game, part); !errors.Is(err, ErrNotFound) {
		t.Errorf("undoing part of a save: %v", err)
	}
}

// Someone added half a minute after a play was logged is an edit.
func TestPlayHistoryQuickEdit(t *testing.T) {
	t.Parallel()
	s, u, game, play := loggedPlay(t)
	ctx := t.Context()
	logged := told(t, s, u, game)
	must[sql.Result](t)(s.DB.ExecContext(ctx, `UPDATE change_log SET at = '2026-11-20T10:00:00Z', after = json_replace(after, '$.created_at', '2026-11-20T10:00:00Z')`))
	last := must[int64](t)(s.LastChange(ctx, u, game))
	check(t, s.UpdatePlay(ctx, u, play, PlayInput{Date: "2026-11-13", Outcome: "competitive", Played: true, MyScore: 41,
		Others: []string{"Alex", "Jordan", "Sam"}, Winners: []string{"Jordan"}, Notes: "Close."}))
	must[sql.Result](t)(s.DB.ExecContext(ctx, `UPDATE change_log SET at = '2026-11-20T10:00:30Z' WHERE id > ?`, last))
	wantTold(t, s, u, game, append([]string{`update 2026-11-13; players ["","Alex","Jordan"] > ["","Alex","Jordan","Sam"]; undo`}, logged...)...)
}

// Undoing a play just logged puts it in the Trash with its players, which
// restoring brings back.
func TestUndoLoggedPlayKeepsPlayers(t *testing.T) {
	t.Parallel()
	s, u, game, play := loggedPlay(t)
	ctx := t.Context()
	was := table(t, s, play)
	check(t, s.UndoChanges(ctx, u, game, 1, must[int64](t)(s.LastChange(ctx, u, game))))
	if plays := must[[]Play](t)(s.Plays(ctx, u, game)); len(plays) != 0 {
		t.Fatalf("still there: %+v", plays)
	}
	if got := told(t, s, u, game); len(got) != 2 || !strings.HasPrefix(got[0], "delete") {
		t.Errorf("history: %q", got)
	}
	check(t, s.Restore(ctx, u, "play", play))
	if got := table(t, s, play); got != was {
		t.Errorf("restored with %q, was %q", got, was)
	}
}

// Undone together, a play's logging and a later edit of its players leave
// the play in the Trash as it was logged.
func TestUndoLoggedAndEditedPlay(t *testing.T) {
	t.Parallel()
	for name, people := range map[string]struct{ on, won []string }{
		"someone swapped": {[]string{"Alex", "Sam"}, nil},
		"winner swapped":  {[]string{"Alex", "Jordan"}, []string{"Alex"}},
		"someone added":   {[]string{"Alex", "Jordan", "Sam"}, []string{"Jordan"}},
	} {
		s, u, game, play := loggedPlay(t)
		ctx := t.Context()
		before := table(t, s, play)
		must[sql.Result](t)(s.DB.ExecContext(ctx, `UPDATE change_log SET at = strftime('%Y-%m-%dT%H:%M:%SZ', at, '-1 minute')`))
		check(t, s.UpdatePlay(ctx, u, play, PlayInput{Date: "2026-11-13", Outcome: "competitive", Played: true, MyScore: 41, Others: people.on, Winners: people.won, Notes: "Close."}))
		if table(t, s, play) == before {
			t.Fatalf("%s: not edited", name)
		}
		check(t, s.UndoChanges(ctx, u, game, 1, must[int64](t)(s.LastChange(ctx, u, game))))
		check(t, s.Restore(ctx, u, "play", play))
		if got := table(t, s, play); got != before {
			t.Errorf("%s: undone to %q, want %q", name, got, before)
		}
	}
}

// Merging two people shows on the plays they were on, without Undo, and
// an older edit that would bring back the one merged away is refused.
func TestPlayHistoryAfterMerge(t *testing.T) {
	t.Parallel()
	s, u, game, play := loggedPlay(t)
	ctx := t.Context()
	alex, jordan := named(t, s, "Alex"), named(t, s, "Jordan")
	check(t, s.UpdatePlay(ctx, u, play, PlayInput{Date: "2026-11-13", Outcome: "competitive", Played: true, MyScore: 41, People: []int64{alex}, Notes: "Close."}))
	dropped := must[[]Change](t)(s.History(ctx, u, game))[0].ID
	sam := must[int64](t)(s.AddPerson(ctx, u, "Sam"))
	check(t, s.MergePeople(ctx, u, sam, jordan))
	if err := s.UndoChange(ctx, u, game, dropped); !isInvalid(err, "undo") {
		t.Errorf("bringing back someone merged away: %v", err)
	}
	drop := `update 2026-11-13; players ["","Alex","Jordan"] > ["","Alex"]; winners ["Jordan"] > `
	if got := told(t, s, u, game)[0]; got != drop {
		t.Errorf("told as %q, want %q: Undo would be refused", got, drop)
	}
	check(t, s.MergePeople(ctx, u, sam, alex))
	if got, want := told(t, s, u, game)[0], `update 2026-11-13; players ["","Alex"] > ["","Sam"]`; got != want {
		t.Errorf("a merge told as %q, want %q", got, want)
	}

	// Of two on the same plays, one line for each play.
	for _, date := range []string{"2026-11-20", "2026-11-21"} {
		must[int64](t)(s.AddPlay(ctx, u, game, PlayInput{Date: fuzzy.Date(date), Outcome: "competitive", Others: []string{"Sam", "Kai"}, Winners: []string{"Kai"}}))
	}
	check(t, s.MergePeople(ctx, u, sam, named(t, s, "Kai")))
	want := []string{`update 2026-11-20; players ["Kai","Sam"] > ["Sam"]; winners ["Kai"] > ["Sam"]`, `update 2026-11-21; players ["Kai","Sam"] > ["Sam"]; winners ["Kai"] > ["Sam"]`}
	got := told(t, s, u, game)[:2]
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("a merge of two on the same plays: %q, want %q", got, want)
	}

	// One replaced by another of the same name changed nothing to tell.
	want = told(t, s, u, game)
	sam = named(t, s, "Sam")
	check(t, s.TrashPerson(ctx, u, sam))
	again := must[int64](t)(s.AddPerson(ctx, u, "Sam"))
	check(t, s.Restore(ctx, u, "person", sam))
	check(t, s.MergePeople(ctx, u, again, sam))
	if got := told(t, s, u, game); !slices.Equal(got, want) {
		t.Errorf("Sam merged into another Sam told as %q, want %q", got, want)
	}
}

// An import writes every play, then every player, over a while in a large
// library: they're told as the plays logged with them. What's changed on
// one right after is its own.
func TestPlayHistoryImported(t *testing.T) {
	t.Parallel()
	add := func(name string) func(*PlayInput) { return func(in *PlayInput) { in.Others = append(in.Others, name) } }
	for name, tc := range map[string]struct {
		after int // seconds from the import's last change
		// before is logged between the import and the edit.
		before string
		edit   func(*PlayInput)
		told   string
	}{
		"someone added":            {2, "", add("Sam"), `players ["","Alex","Jordan"] > ["","Alex","Jordan","Sam"]`},
		"added after a play's row": {1, "UPDATE plays SET notes = 'Again.' WHERE date = '2026-11-14'", add("Sam"), `players ["","Alex","Jordan"] > ["","Alex","Jordan","Sam"]`},
		"added after a tag":        {1, "INSERT INTO tags (user_id, name) SELECT id, 'cozy' FROM users", add("Sam"), `players ["","Alex","Jordan"] > ["","Alex","Jordan","Sam"]`},
		"the winner":               {1, "", func(in *PlayInput) { in.Winners = []string{"Alex"} }, `winners ["Jordan"] > ["Alex"]`},
		"the score":                {1, "", func(in *PlayInput) { in.MyScore = 42 }, `my_score 41 > 42`},
		"the notes":                {1, "", func(in *PlayInput) { in.Notes = "Far." }, `notes Close. > Far.`},
		"the outcome":              {1, "", func(in *PlayInput) { in.Outcome, in.Winners = "unfinished", nil }, `outcome competitive > unfinished; winners ["Jordan"] > `},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, u, game, play := loggedPlay(t)
			ctx := t.Context()
			must[int64](t)(s.AddPlay(ctx, u, game, PlayInput{Date: "2026-11-14", Outcome: "coop_win", Others: []string{"Alex", "Sam"}}))
			run := func(q string, args ...any) { t.Helper(); must[sql.Result](t)(s.DB.ExecContext(ctx, q, args...)) }
			run(`UPDATE change_log SET id = id + iif(table_name = 'plays', 1000, 2000) WHERE table_name IN ('plays', 'play_players')`)
			run(`UPDATE change_log SET after = json_set(after, '$.created_at', '2026-11-13T22:00:00Z') WHERE table_name = 'plays'`)
			// A second for each.
			run(`UPDATE change_log SET at = strftime('%Y-%m-%dT%H:%M:%SZ', '2026-11-20T10:00:00Z', '+' ||
				(SELECT count(*) FROM change_log b WHERE b.id < change_log.id) || ' seconds')`)
			logged := []string{
				`insert; date  > 2026-11-14; outcome  > coop_win; players  > ["Alex","Sam"]; undo`,
				`insert; date  > 2026-11-13; notes  > Close.; outcome  > competitive; players  > ["","Alex","Jordan"]; winners  > ["Jordan"]; my_score  > 41; undo`,
			}
			wantTold(t, s, u, game, logged...)
			before := table(t, s, play)

			var last int64
			check(t, s.DB.QueryRowContext(ctx, `SELECT max(id) FROM change_log`).Scan(&last))
			if tc.before != "" {
				run(tc.before)
			}
			in := PlayInput{Date: "2026-11-13", Outcome: "competitive", Played: true, MyScore: 41, Others: []string{"Alex", "Jordan"}, Winners: []string{"Jordan"}, Notes: "Close."}
			tc.edit(&in)
			check(t, s.UpdatePlay(ctx, u, play, in))
			run(`UPDATE change_log SET at = (SELECT strftime('%Y-%m-%dT%H:%M:%SZ', at, '+' || ?1 || ' seconds') FROM change_log WHERE id = ?2) WHERE id > ?2`, tc.after, last)
			got := told(t, s, u, game)
			if want := "update 2026-11-13; " + tc.told + "; undo"; got[0] != want || !slices.Equal(got[len(got)-2:], logged) {
				t.Fatalf("told as\n%s\nwant first\n%s", strings.Join(got, "\n"), want)
			}
			check(t, s.UndoChange(ctx, u, game, must[[]Change](t)(s.History(ctx, u, game))[0].ID))
			if got := table(t, s, play); got != before {
				t.Errorf("undone to %q, was %q", got, before)
			}
		})
	}
}

// What two people's merge changed on the plays is put play by play, up to
// the last change there is.
func TestByPlay(t *testing.T) {
	t.Parallel()
	const at, next = "2026-11-20T10:00:00Z", "2026-11-20T10:00:01Z"
	change := func(id, play int64, at string) Change {
		return Change{ID: id, playID: play, At: at, Table: "play_players", Op: "update"}
	}
	var got []int64
	for _, c := range byPlay([]Change{change(4, 2, next), change(3, 1, next), change(2, 2, at), change(1, 1, at)}) {
		got = append(got, c.ID)
	}
	if want := []int64{4, 2, 3, 1}; !slices.Equal(got, want) {
		t.Errorf("put in order %v, want %v", got, want)
	}
	if got := secondsApart("", at); !math.IsInf(got, 1) {
		t.Errorf("%v seconds since no time at all", got)
	}
}

// A merge of people is told play by play, though it ran over a second's
// end, and one merge after another.
func TestPlayHistoryMergesByTime(t *testing.T) {
	t.Parallel()
	s, u, game, _ := loggedPlay(t)
	ctx := t.Context()
	must[int64](t)(s.AddPlay(ctx, u, game, PlayInput{Date: "2026-11-14", Outcome: "coop_win", Others: []string{"Alex", "Jordan"}}))
	must[sql.Result](t)(s.DB.ExecContext(ctx, `DELETE FROM change_log WHERE table_name NOT IN ('plays', 'play_players')`))
	logged := told(t, s, u, game)
	newest := func() (id int64) {
		check(t, s.DB.QueryRowContext(ctx, `SELECT max(id) FROM change_log`).Scan(&id))
		return id
	}
	// at sets when the changes since from were logged, the last n a second
	// after the rest.
	at := func(from int64, minute, n int) {
		t.Helper()
		must[sql.Result](t)(s.DB.ExecContext(ctx, `UPDATE change_log SET at = printf('2099-01-01T10:%02d:%02dZ', ?1,
			id > (SELECT max(id) FROM change_log WHERE table_name = 'play_players') - ?2) WHERE id > ?3`, minute, n, from))
	}
	start := newest()
	check(t, s.MergePeople(ctx, u, named(t, s, "Alex"), named(t, s, "Jordan")))
	at(start, 0, 2)
	together := []string{
		`update 2026-11-14; players ["Alex","Jordan"] > ["Alex"]`,
		`update 2026-11-13; players ["","Alex","Jordan"] > ["","Alex"]; winners ["Jordan"] > ["Alex"]`,
	}
	wantTold(t, s, u, game, append(together, logged...)...)

	for minute, names := range [][2]string{{"Kai", "Alex"}, {"Sam", "Kai"}} {
		start := newest()
		into := must[int64](t)(s.AddPerson(ctx, u, names[0]))
		check(t, s.MergePeople(ctx, u, into, named(t, s, names[1])))
		at(start, minute+1, 0)
	}
	wantTold(t, s, u, game, slices.Concat([]string{
		`update 2026-11-14; players ["Kai"] > ["Sam"]`,
		`update 2026-11-13; players ["","Kai"] > ["","Sam"]; winners ["Kai"] > ["Sam"]`,
		`update 2026-11-14; players ["Alex"] > ["Kai"]`,
		`update 2026-11-13; players ["","Alex"] > ["","Kai"]; winners ["Alex"] > ["Kai"]`,
	}, together, logged)...)
}

// A play merged into another game before migration 0030 has its players
// logged there, though not its logging: that's no edit of theirs to undo.
func TestPlayHistoryAfterOldMerge(t *testing.T) {
	t.Parallel()
	s, u, game, play := loggedPlay(t)
	ctx := t.Context()
	other := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "board_game", Title: "Silver Orchard"}))
	check(t, withTx(ctx, s.DB, func(ctx context.Context, tx *sql.Tx) error { return mergeEntry(ctx, tx, other, game) }))
	must[sql.Result](t)(s.DB.ExecContext(ctx, `UPDATE change_log SET entry_id = ? WHERE table_name = 'play_players'`, other))
	if got := told(t, s, u, other); len(got) != 1 {
		t.Errorf("told as %q, want the move alone", got)
	}
	check(t, s.UpdatePlay(ctx, u, play, PlayInput{Date: "2026-11-13", Outcome: "competitive", People: []int64{named(t, s, "Alex")}, Notes: "Far."}))
	if got, want := told(t, s, u, other)[0], `update 2026-11-13; notes Close. > Far.; players ["","Alex","Jordan"] > ["Alex"]; winners ["Jordan"] > ; my_score 41 > ; undo`; got != want {
		t.Errorf("edited since, told as %q, want %q", got, want)
	}
}

// Undoing an edit under one that made the play co-op would leave a winner
// where nobody wins: it's refused, and not offered.
func TestUndoPlayEditLeavesNoWinner(t *testing.T) {
	t.Parallel()
	s, u, game, play := loggedPlay(t)
	ctx := t.Context()
	in := PlayInput{Date: "2026-11-13", Outcome: "competitive", Played: true, MyScore: 41, Others: []string{"Alex"}, Notes: "Close."}
	check(t, s.UpdatePlay(ctx, u, play, in))
	dropped := must[[]Change](t)(s.History(ctx, u, game))[0].ID
	in.Outcome = "coop_loss"
	check(t, s.UpdatePlay(ctx, u, play, in))
	if err := s.UndoChange(ctx, u, game, dropped); !isInvalid(err, "undo") {
		t.Errorf("undone: %v", err)
	}
	if got := told(t, s, u, game)[1]; strings.HasSuffix(got, "undo") {
		t.Errorf("offered: %q", got)
	}
	check(t, s.UndoChange(ctx, u, game, must[[]Change](t)(s.History(ctx, u, game))[0].ID))
	check(t, s.UndoChange(ctx, u, game, dropped))
	if got, want := table(t, s, play), "me 41, Alex, Jordan won"; got != want {
		t.Errorf("both undone: %q, want %q", got, want)
	}
}

// Random plays logged, edited, trashed and undone, and people merged,
// moments or minutes apart: the history offers Undo just where it works,
// and without merges undoes everything, newest first.
func TestPlayHistoryModel(t *testing.T) {
	t.Parallel()
	for seed := range uint64(24) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			playHistoryModel(t, rand.New(rand.NewPCG(seed, 0x706c6179)), seed%2 == 0) // #nosec G404 -- test programs, not secrets
		})
	}
}

func playHistoryModel(t *testing.T, r *rand.Rand, merges bool) {
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	game := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "board_game", Title: "Harbor Lights"}))
	people := []string{"Alex", "Sam", "Jordan", "Kai"}
	for _, name := range people {
		must[int64](t)(s.AddPerson(ctx, u, name))
	}
	ids := func(q string) []int64 { return must[[]int64](t)(queryList(ctx, s.DB, scanOne[int64], q)) }
	live := func() []int64 { return ids(`SELECT id FROM plays WHERE deleted_at IS NULL`) }
	state := func() string {
		var out []string
		for _, id := range live() {
			p := must[Play](t)(s.Play(ctx, u, id))
			out = append(out, fmt.Sprint(id, p.Date, p.Outcome, p.Notes, " ", table(t, s, id)))
		}
		return strings.Join(out, "\n")
	}
	input := func() PlayInput {
		in := PlayInput{Date: pickR(r, undoDates), Outcome: pickR(r, Outcomes), Played: r.IntN(3) > 0, IWon: r.IntN(2) == 0, MyScore: r.IntN(3), Notes: pickR(r, undoNotes)}
		for _, name := range people {
			if r.IntN(2) == 0 {
				in.Others = append(in.Others, name)
			}
		}
		if len(in.Others) > 0 && r.IntN(3) > 0 {
			in.Winners = in.Others[:1]
		}
		return in
	}
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	// step does one thing, logged as of now, or run over into the next second.
	step := func(gap time.Duration, do func() error) {
		t.Helper()
		var before int64
		check(t, s.DB.QueryRowContext(ctx, `SELECT coalesce(max(id), 0) FROM change_log`).Scan(&before))
		var refused *ValidationError
		if err := do(); err != nil && !errors.As(err, &refused) {
			t.Fatal(err)
		}
		now = now.Add(gap)
		split := before + r.Int64N(4)
		_, err := s.DB.ExecContext(ctx, `UPDATE change_log SET at = iif(id > ?, ?, ?) WHERE id > ?`,
			split, now.Add(time.Second).Format(time.RFC3339), now.Format(time.RFC3339), before)
		check(t, err)
	}
	offered := func() {
		t.Helper()
		for _, c := range must[[]Change](t)(s.History(ctx, u, game)) {
			if !c.Undoable || c.Table != "plays" {
				continue
			}
			tried := errors.New("tried")
			var err error
			if back := withTx(ctx, s.DB, func(ctx context.Context, _ *sql.Tx) error {
				err = s.UndoChange(ctx, u, game, c.ID)
				return tried
			}); !errors.Is(back, tried) {
				t.Fatal(back)
			}
			if refused := isInvalid(err, "undo"); refused != c.Superseded || err != nil && !refused {
				t.Fatalf("change %d superseded %v, undo: %v, in\n%s", c.ID, c.Superseded, err, strings.Join(told(t, s, u, game), "\n"))
			}
		}
	}
	states := map[int64]string{} // the plays before each change the history tells
	for range 14 {
		// A tap on what's there takes longer than a second; the toast's Undo may not.
		gap := time.Duration(3+r.IntN(100)) * time.Second
		plays, was := live(), state()
		op := r.IntN(8)
		switch {
		case len(plays) == 0 || op == 0:
			step(gap, func() error { _, err := s.AddPlay(ctx, u, game, input()); return err })
		case op < 5:
			step(gap, func() error { return s.UpdatePlay(ctx, u, pickR(r, plays), input()) })
		case op == 5:
			step(gap, func() error { _, err := s.TrashPlay(ctx, u, pickR(r, plays)); return err })
		case op == 6:
			changes := must[[]Change](t)(s.History(ctx, u, game))
			if c := changes[0]; c.Table == "plays" && c.Undoable {
				step(gap, func() error { return s.UndoChange(ctx, u, game, c.ID) })
			}
		case merges:
			if left := ids(`SELECT id FROM people WHERE merged_into IS NULL`); len(left) > 1 {
				step(gap, func() error { return s.MergePeople(ctx, u, left[0], left[1]) })
			}
		}
		offered()
		c := must[[]Change](t)(s.History(ctx, u, game))[0]
		if _, told := states[c.ID]; !told {
			states[c.ID] = was
		}
	}
	if merges {
		return
	}
	for i, c := range must[[]Change](t)(s.History(ctx, u, game)) {
		if c.Table != "plays" {
			continue
		}
		if err := s.UndoChange(ctx, u, game, c.ID); err != nil {
			t.Fatalf("undoing the last but %d: %v, in\n%s", i, err, strings.Join(told(t, s, u, game), "\n"))
		}
		if got, want := state(), states[c.ID]; got != want {
			t.Fatalf("change %d undone:\n%s\nwas\n%s", c.ID, got, want)
		}
	}
	if got := live(); len(got) != 0 {
		t.Errorf("all undone, plays %v are left", got)
	}
}

func pickR[T any](r *rand.Rand, xs []T) T { return xs[r.IntN(len(xs))] }
