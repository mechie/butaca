package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/export"
	"github.com/mechie/butaca/internal/fuzzy"
)

// FuzzUndo is a model test of undo: a program of random changes to a
// library (the taps of the entry pages, the backlog and the inbox), then
// every one of them undone, newest first, either the way each tap's
// toast undoes it (UndoChanges over its changes) or one change at a time
// from the entries' histories (UndoChange). An assistant's actions aren't
// in it: undoing an older one after a newer one on the same field is
// refused by design (the user's latest call stands). Afterwards the user's export
// must match the one taken before, and the other user's must not have
// moved at all. A table whose writes reach no change log, or a change
// undo skips or puts back wrong, shows up as a difference.
//
// make test runs the seeds below, programs drawn from fixed random
// seeds; the nightly fuzz job (make fuzz) mutates them, and saves any
// failing program under testdata/fuzz/FuzzUndo to replay.
func FuzzUndo(f *testing.F) {
	for _, prog := range undoSeeds() {
		f.Add(prog)
	}
	f.Fuzz(func(t *testing.T, prog []byte) { runUndoModel(t, prog) })
}

// undoSeeds are FuzzUndo's seed programs, drawn from fixed random seeds.
func undoSeeds() [][]byte {
	var out [][]byte
	for seed := range uint64(24) {
		r := rand.New(rand.NewPCG(seed, 0x756e646f)) // #nosec G404 -- test programs, not secrets
		prog := make([]byte, 64+r.IntN(400))
		for i := range prog {
			prog[i] = byte(r.Uint32())
		}
		out = append(out, prog)
	}
	return out
}

// The seeds change every table undo covers, so a table added to
// undoTables without a step in undoStep that writes it fails here.
func TestUndoSeedsCoverUndoTables(t *testing.T) {
	t.Parallel()
	changed := map[string]bool{}
	for _, prog := range undoSeeds() {
		for table := range runUndoModel(t, prog) {
			changed[table] = true
		}
	}
	for table := range undoTables {
		if !changed[table] {
			t.Errorf("no seed program changes %s: give undoStep a step that does", table)
		}
	}
}

// undoProgram reads a fuzz input: each call takes a byte and picks one of
// n choices. An exhausted program ends.
type undoProgram struct {
	b []byte
	i int
}

func (p *undoProgram) done() bool { return p.i >= len(p.b) }

func (p *undoProgram) pick(n int) int {
	if p.done() {
		return 0
	}
	p.i++
	return int(p.b[p.i-1]) % n
}

func pickOf[T any](p *undoProgram, xs []T) T { return xs[p.pick(len(xs))] }

func pickRating(p *undoProgram) Rating {
	n := p.pick(12)
	return Rating{Score: n % 11, Declined: n == 11}
}

// some picks a subset of xs, in order.
func some[T any](p *undoProgram, xs []T) []T {
	mask := p.pick(1 << len(xs))
	var out []T
	for i, x := range xs {
		if mask&(1<<i) != 0 {
			out = append(out, x)
		}
	}
	return out
}

var (
	undoNames = []string{"Alex", "Sam", "Jordan", "Robin", "Kai"}
	undoTags  = []string{"favourites", "rewatch", "with friends", "cozy"}
	undoDates = []fuzzy.Date{"", "2024", "2025-03", "2025-03-14", "2025-11", "2026-01-02"}
	undoNotes = []string{"", "great", "slow start", "would see again"}
	undoTexts = []string{"", "a podcast", "the shop"}
)

// undoTap is one change the program made: the changes from From to To
// (empty when it wrote nothing), made on Entry.
type undoTap struct {
	what            string
	entry, from, to int64
	before          string // the export before it, when undone by toasts
}

// runUndoModel runs one program, undoes it and compares the exports. It
// returns the tables whose changes were undone.
func runUndoModel(t *testing.T, prog []byte) map[string]bool {
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	other := user(t, s, "robin@example.com")
	p := &undoProgram{b: prog}
	entries := seedUndoLibrary(t, s, u)
	seedUndoLibrary(t, s, other)
	if p.pick(2) == 1 {
		// An imported backlog whose places collide, so moves renumber it.
		_, err := s.DB.ExecContext(ctx, `UPDATE library_entries SET backlog_rank = 'm' WHERE user_id = ? AND in_backlog = 1`, u)
		check(t, err)
	}

	exportOf := func(userID int64) string {
		t.Helper()
		var b bytes.Buffer
		check(t, export.JSON(ctx, s.DB, userID, time.Time{}, &b))
		return b.String()
	}
	mine, theirs := exportOf(u), exportOf(other)
	lastChange := func() int64 {
		var id int64
		check(t, s.DB.QueryRowContext(ctx, `SELECT coalesce(max(id), 0) FROM change_log`).Scan(&id))
		return id
	}
	start := lastChange()

	// How it's all undone: each tap's toast, or the history page change
	// by change.
	mode := pickOf(p, []string{"toasts", "history"})
	var taps []undoTap
	trace := func() string {
		var b strings.Builder
		for i, tap := range taps {
			fmt.Fprintf(&b, "\n  %d. %s (changes %d-%d)", i+1, tap.what, tap.from, tap.to)
		}
		return b.String()
	}
	for !p.done() && len(taps) < 200 {
		e := pickOf(p, entries)
		before := lastChange()
		// A toast brackets its tap from the entry's last change, as
		// undoToast does: the range can span other entries' taps.
		from := must[int64](t)(s.LastChange(ctx, u, e)) + 1
		var was string
		if mode == "toasts" {
			was = exportOf(u)
		}
		what, err := undoStep(ctx, t, s, u, e, p)
		after := lastChange()
		backdateTrash(t, s, before, after, len(taps))
		taps = append(taps, undoTap{what: fmt.Sprintf("%s on entry %d: %v", what, e, err), entry: e, from: from, to: must[int64](t)(s.LastChange(ctx, u, e)), before: was})
		if err != nil && after != before {
			t.Fatalf("a refused change wrote %d change_log rows:%s", after-before, trace())
		}
		var verr *ValidationError
		if err != nil && !errors.As(err, &verr) && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrNoPlay) {
			t.Fatalf("%v:%s", err, trace())
		}
	}

	// The history page offers Undo on a change just when undoing it
	// would work (Superseded), tried in a transaction rolled back.
	for _, e := range entries {
		for _, c := range must[[]Change](t)(s.History(ctx, u, e)) {
			if !c.Undoable {
				continue
			}
			tried := errors.New("tried")
			var err error
			back := withTx(ctx, s.DB, func(ctx context.Context, tx *sql.Tx) error {
				if c.playID != 0 {
					err = s.undoPlay(ctx, u, e, c.ID)
				} else {
					err = undoChange(ctx, tx, c)
				}
				return tried
			})
			if !errors.Is(back, tried) {
				t.Fatal(back)
			}
			var verr *ValidationError
			if refused := errors.As(err, &verr) && verr.Msg == "error.undo_changed"; refused != c.Superseded || err != nil && !refused {
				t.Fatalf("change %d (%s %s) superseded %v, undo: %v:%s", c.ID, c.Op, c.Table, c.Superseded, err, trace())
			}
		}
	}

	switch mode {
	case "history":
		// The history page: every undoable change, newest first.
		entryOf := map[int64]int64{} // an undoable change, and whose history shows it
		for _, e := range entries {
			for _, c := range must[[]Change](t)(s.History(ctx, u, e)) {
				if c.ID > start && c.Undoable {
					entryOf[c.ID] = e
				}
			}
		}
		for _, id := range slices.Backward(slices.Sorted(maps.Keys(entryOf))) {
			if err := s.UndoChange(ctx, u, entryOf[id], id); err != nil {
				t.Fatalf("undoing change %d: %v:%s", id, err, trace())
			}
		}
	default:
		// Each tap's toast, newest first: each puts the library back as
		// it was before its tap.
		for i, tap := range slices.Backward(taps) {
			if tap.to >= tap.from {
				err := s.UndoChanges(ctx, u, tap.entry, tap.from, tap.to)
				if err != nil && !errors.Is(err, ErrNotFound) {
					t.Fatalf("undoing %s: %v:%s", tap.what, err, trace())
				}
			}
			if want, got := undoNormalize(t, tap.before, tap.before), undoNormalize(t, tap.before, exportOf(u)); got != want {
				t.Fatalf("after undoing tap %d, the export differs:\n%s\nchanges:%s", i+1, undoDiff(want, got), trace())
			}
		}
	}

	undone := map[string]bool{}
	for _, table := range must[[]string](t)(queryList(ctx, s.DB, scanOne[string], `SELECT DISTINCT table_name FROM change_log WHERE id > ?`, start)) {
		if _, ok := undoTables[table]; ok {
			undone[table] = true
		}
	}
	if got := exportOf(other); got != theirs {
		t.Fatalf("the other user's export changed:%s", trace())
	}
	want, got := undoNormalize(t, mine, mine), undoNormalize(t, mine, exportOf(u))
	if mode == "history" {
		// The history shows hours, not the play they came from: a skip,
		// or play in hours typed, has no line of its own to undo.
		noPlay := func(s string) string {
			return strings.Join(slices.DeleteFunc(strings.Split(s, "\n"), func(l string) bool { return strings.HasPrefix(l, "steam_playtime ") }), "\n")
		}
		want, got = noPlay(want), noPlay(got)
	}
	if got != want {
		t.Fatalf("after undoing every change (by %s), the export differs:\n%s\nchanges:%s", mode, undoDiff(want, got), trace())
	}
	return undone
}

// backdateTrash moves what the changes after before up to after trashed
// back in time, a moment of its own for each tap n: the timestamps are
// whole seconds, and an undo that puts back the wrong one would otherwise
// go unseen whenever the program runs within one.
func backdateTrash(t *testing.T, s *Store, before, after int64, n int) {
	t.Helper()
	ctx := t.Context()
	type trashed struct {
		id, row int64
		table   string
	}
	rows := must[[]trashed](t)(queryList(ctx, s.DB, func(r scanner) (trashed, error) {
		var x trashed
		return x, r.Scan(&x.id, &x.row, &x.table)
	}, `SELECT id, row_id, table_name FROM change_log WHERE id > ? AND id <= ? AND op = 'delete' ORDER BY id`, before, after))
	at := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(n) * time.Minute).Format("2006-01-02T15:04:05Z")
	for _, x := range rows {
		if !undoTables[x.table] {
			continue // a link row, deleted rather than trashed
		}
		// The row's own update logs a change; it isn't one of the tap's.
		_, err := s.DB.ExecContext(ctx, `UPDATE `+db.QuoteIdent(x.table)+` SET deleted_at = ? WHERE rowid = ?`, at, x.row) // #nosec G202 -- a table from change_log
		check(t, err)
		_, err = s.DB.ExecContext(ctx, `DELETE FROM change_log WHERE id = (SELECT max(id) FROM change_log)`)
		check(t, err)
		_, err = s.DB.ExecContext(ctx, `UPDATE change_log SET after = json_set(after, '$.deleted_at', ?) WHERE id = ?`, at, x.id)
		check(t, err)
	}
}

// undoStep makes one random change to entry e and says what it was.
func undoStep(ctx context.Context, t *testing.T, s *Store, u, e int64, p *undoProgram) (string, error) {
	t.Helper()
	// ids lists the IDs a query finds for the entry, oldest first.
	ids := func(q string) []int64 {
		t.Helper()
		return must[[]int64](t)(queryList(ctx, s.q(ctx), scanOne[int64], q, e))
	}
	// pickID picks one of them, 0 (no such row) when there's none.
	pickID := func(q string) int64 {
		t.Helper()
		l := ids(q)
		if len(l) == 0 {
			p.pick(1)
			return 0
		}
		return pickOf(p, l)
	}
	livePass := `SELECT id FROM passes WHERE entry_id = ? AND deleted_at IS NULL ORDER BY id`
	seasons := ids(`SELECT s.id FROM library_entries e JOIN works s ON s.parent_id = e.work_id WHERE e.id = ? ORDER BY s.id`)
	passInput := func() PassInput {
		rating := pickRating(p)
		in := PassInput{
			Status: pickOf(p, Statuses), Ongoing: p.pick(4) == 0,
			Started: pickOf(p, undoDates), Finished: pickOf(p, undoDates),
			Score: rating.Score, ScoreDeclined: rating.Declined, Notes: pickOf(p, undoNotes),
			Format: pickOf(p, []string{"", "cinema", "4K", "paperback"}), Service: pickOf(p, []string{"", "steam", "gog", "physical"}), Platform: pickOf(p, []string{"", "PC", "Switch"}),
			Completion: pickOf(p, append([]string{""}, Completions...)), Hours: float64(p.pick(5)) * 1.5,
			Progress: pickOf(p, []string{"", "p. 120", "S2E3"}), IsRepeat: p.pick(5) == 0,
			Venue: pickOf(p, []string{"", "The Old Hall"}), City: pickOf(p, []string{"", "Lisbon", "Porto"}),
			Performers: pickOf(p, []string{"", "The Lanterns"}),
			Companions: some(p, undoNames), KeepCompanions: p.pick(4) == 0,
		}
		if len(seasons) > 0 && p.pick(3) > 0 {
			in.SeasonID = pickOf(p, seasons)
		}
		return in
	}
	playInput := func() PlayInput {
		players := some(p, undoNames)
		return PlayInput{
			Date: pickOf(p, undoDates), Outcome: pickOf(p, Outcomes), Played: p.pick(4) > 0, IWon: p.pick(2) == 0,
			MyScore: p.pick(60), Others: players, Winners: some(p, players), Notes: pickOf(p, undoNotes),
		}
	}
	// The backlog's moves and drags come up more often: their undo
	// depends on the taps around them.
	op := p.pick(28)
	if op == 25 {
		op = 14
	}
	switch op {
	case 0:
		_, err := s.AddPass(ctx, u, e, passInput())
		return "add a pass", err
	case 1:
		return "edit a pass", s.UpdatePass(ctx, u, pickID(livePass), passInput())
	case 2:
		return "trash a pass", s.TrashPass(ctx, u, pickID(livePass))
	case 3:
		return "set a pass's status", s.SetPassStatus(ctx, u, pickID(livePass), pickOf(p, Statuses), "")
	case 4:
		return "rate a pass", s.RatePass(ctx, u, pickID(livePass), pickRating(p), pickOf(p, append([]string{""}, Completions...)), pickOf(p, []string{"", "PC", "cinema"}))
	case 5:
		_, err := s.AddPlay(ctx, u, e, playInput())
		return "log a play", err
	case 27:
		return "edit a play", s.UpdatePlay(ctx, u, pickID(`SELECT id FROM plays WHERE entry_id = ? AND deleted_at IS NULL ORDER BY id`), playInput())
	case 6:
		_, err := s.TrashPlay(ctx, u, pickID(`SELECT id FROM plays WHERE entry_id = ? AND deleted_at IS NULL ORDER BY id`))
		return "trash a play", err
	case 7:
		return "log activity", s.AddActivity(ctx, u, e, pickOf(p, undoDates[1:]), pickOf(p, undoNotes), p.pick(2) == 0)
	case 8:
		return "trash activity", s.TrashActivity(ctx, u, pickID(`SELECT id FROM activity WHERE entry_id = ? AND deleted_at IS NULL ORDER BY id`))
	case 9:
		return "add a recommendation", s.AddRecommendation(ctx, u, e, strings.Join(some(p, undoNames), ", "), pickOf(p, undoTexts), pickOf(p, undoNotes), pickOf(p, undoDates))
	case 10:
		return "trash a recommendation", s.TrashRecommendation(ctx, u, pickID(`SELECT id FROM recommendations WHERE entry_id = ? AND deleted_at IS NULL ORDER BY id`))
	case 11:
		return "tag", s.AddTag(ctx, u, e, pickOf(p, undoTags))
	case 12:
		return "untag", s.RemoveTag(ctx, u, e, pickID(`SELECT tag_id FROM entry_tags WHERE entry_id = ? ORDER BY tag_id`))
	case 13:
		return "backlog on or off", s.SetBacklog(ctx, u, e, p.pick(2) == 0)
	case 14:
		return "move in the backlog", s.MoveBacklog(ctx, u, e, BacklogFilter{Type: pickOf(p, []string{"", "movie", "book"})}, pickOf(p, []string{MoveTop, MoveUp, MoveDown, MoveBottom}))
	case 15:
		return "score a board game", s.RateEntry(ctx, u, e, pickRating(p))
	case 16:
		var title string
		check(t, s.q(ctx).QueryRowContext(ctx, `SELECT w.title FROM library_entries e JOIN works w ON w.id = e.work_id WHERE e.id = ?`, e).Scan(&title))
		_, err := s.UpdateEntry(ctx, u, e, EntryEdit{Title: title, Notes: pickOf(p, undoNotes), Rating: pickRating(p)})
		return "edit the entry's notes", err
	case 17:
		return "skip new seasons", s.SkipNews(ctx, u, e)
	case 18:
		pass := pickID(`SELECT id FROM passes WHERE entry_id = ? AND deleted_at IS NULL AND season_work_id IS NULL ORDER BY id`)
		_, err := s.SplitPass(ctx, u, pass, some(p, seasons))
		return "split a whole-show pass", err
	case 19:
		kind := pickOf(p, []string{"pass", "play", "activity", "recommendation"})
		table := trashKinds[kind].table
		return "restore a " + kind, s.Restore(ctx, u, kind, pickID(`SELECT id FROM `+table+` WHERE entry_id = ? AND deleted_at IS NOT NULL ORDER BY id`))
	case 23:
		_, err := s.NewSteamPlaythrough(ctx, u, e, pickOf(p, undoDates))
		return "play again on Steam", err
	case 24:
		if p.pick(3) == 0 {
			return "skip Steam play", s.SkipSteamPlay(ctx, u, e)
		}
		return "add Steam play", s.AddSteamPlay(ctx, u, e, pickID(livePass), p.pick(2) == 0)
	case 26:
		platform := pickOf(p, []string{"", "Switch", "PS5"})
		return "say where it's owned", s.SetOwned(ctx, u, e, OwnedEdit{Add: some(p, []string{"steam", "gog", "physical"}),
			Remove: some(p, []string{"steam", "gog", "physical"}), Platform: &platform})
	default:
		before := pickID(`SELECT id FROM library_entries WHERE user_id = (SELECT user_id FROM library_entries WHERE id = ?1) AND in_backlog = 1 AND deleted_at IS NULL ORDER BY backlog_rank, id`)
		return "drag in the backlog", s.PlaceBacklog(ctx, u, e, before)
	}
}

// seedUndoLibrary gives a user a few entries with history to change:
// a backlog (imported, its places colliding), a show with seasons, a board game with a play, a live
// event with companions, and some of it in the Trash.
func seedUndoLibrary(t *testing.T, s *Store, u int64) []int64 {
	t.Helper()
	ctx := t.Context()
	add := func(n NewEntry) int64 { return must[int64](t)(s.AddEntry(ctx, u, n)) }
	movie := add(NewEntry{Type: "movie", Title: "Northbound", Backlog: true})
	book := add(NewEntry{Type: "book", Title: "The Quiet Orchard", Backlog: true})
	boats := add(NewEntry{Type: "movie", Title: "Paper Boats", Backlog: true})
	show := add(NewEntry{Type: "show", Title: "Harbor Days", Seasons: 3})
	game := add(NewEntry{Type: "board_game", Title: "Tile Kingdoms"})
	live := add(NewEntry{Type: "live_event", Title: "Harbor Lights Live"})
	videogame := add(NewEntry{Type: "game", Title: "Starfall", ExternalIDs: map[string]any{"steam": "41"}})

	must[int64](t)(s.AddPass(ctx, u, show, PassInput{Status: "done", Started: "2024-05", Finished: "2024-08", Score: 8, Companions: []string{"Sam"}}))
	season := must[[]int64](t)(queryList(ctx, s.DB, scanOne[int64], `SELECT s.id FROM library_entries e JOIN works s ON s.parent_id = e.work_id WHERE e.id = ? ORDER BY s.id`, show))[0]
	must[int64](t)(s.AddPass(ctx, u, show, PassInput{SeasonID: season, Status: "in_progress", Started: "2025-02"}))
	must[int64](t)(s.AddPlay(ctx, u, game, PlayInput{Date: "2025-01-03", Outcome: "competitive", Played: true, Others: []string{"Alex", "Jordan"}, Winners: []string{"Jordan"}}))
	check(t, s.RateEntry(ctx, u, game, Rating{Score: 7}))
	must[int64](t)(s.AddPass(ctx, u, live, PassInput{Status: "done", Started: "2025-06-01", Venue: "The Old Hall", City: "Lisbon", Companions: []string{"Alex", "Kai"}}))
	gone := must[int64](t)(s.AddPass(ctx, u, live, PassInput{Status: "done", Started: "2024-06-01"}))
	check(t, s.TrashPass(ctx, u, gone))
	must[int64](t)(s.AddPass(ctx, u, videogame, PassInput{Status: "paused", Platform: "PC", Hours: 12}))
	check(t, s.SetSteamID(ctx, u, fmt.Sprintf("7656119000000%04d", u)))
	for i, minutes := range []int64{600, 640, 700} {
		at := time.Date(2026, 3, 1+i, 12, 0, 0, 0, time.UTC)
		check(t, s.SaveSteamGames(ctx, u, []SteamOwned{{AppID: 41, Name: "Starfall", Minutes: minutes, LastPlayed: at.Add(-time.Hour)}}, at))
	}
	check(t, s.AddTag(ctx, u, live, "with friends"))
	check(t, s.AddTag(ctx, u, movie, "favourites"))
	check(t, s.AddRecommendation(ctx, u, book, "Robin", "", "you'll love it", "2025"))
	check(t, s.AddActivity(ctx, u, videogame, "2025", "", true))
	return []int64{movie, book, boats, show, game, live, videogame}
}

// undoNormalize reads an export (after) against the one it should match
// (before), leaving out what undo can't, and needn't, put back:
//
//   - updated_at, and when a row was trashed (whether it is still counts);
//   - rows added since and now in the Trash (undoing an add trashes the
//     row), with the link rows hanging off them;
//   - people and tags created along the way: a name typed in a form adds
//     one, which undoing that change leaves, unused. Whatever still links
//     to one differs elsewhere in the export.
func undoNormalize(t *testing.T, before, after string) string {
	t.Helper()
	type doc struct {
		Tables map[string][]map[string]any `json:"tables"`
	}
	var b, a doc
	check(t, json.Unmarshal([]byte(before), &b))
	check(t, json.Unmarshal([]byte(after), &a))
	had := map[string]map[string]bool{}
	for name, rows := range b.Tables {
		had[name] = map[string]bool{}
		for _, r := range rows {
			had[name][fmt.Sprint(r["id"])] = true
		}
	}
	// gone are the rows left out, by table and ID.
	gone := map[string]map[string]bool{}
	for name, rows := range a.Tables {
		gone[name] = map[string]bool{}
		for _, r := range rows {
			id := fmt.Sprint(r["id"])
			if r["id"] == nil || had[name][id] {
				continue
			}
			if trashed, soft := r["deleted_at"]; (soft && trashed != nil) || name == "people" || name == "tags" {
				gone[name][id] = true
			}
		}
	}
	var lines []string
	for _, name := range slices.Sorted(maps.Keys(a.Tables)) {
		for _, r := range a.Tables[name] {
			parentGone := func(col, table string) bool { v, ok := r[col]; return ok && gone[table][fmt.Sprint(v)] }
			if gone[name][fmt.Sprint(r["id"])] || parentGone("pass_id", "passes") || parentGone("play_id", "plays") {
				continue
			}
			_, soft := r["deleted_at"]
			delete(r, "updated_at")
			if name == "steam_playtime" {
				delete(r, "entry_id") // the last answer's, undone or not
			}
			if soft {
				r["deleted_at"] = r["deleted_at"] != nil
			}
			line, err := json.Marshal(r)
			check(t, err)
			lines = append(lines, name+" "+string(line))
		}
	}
	slices.Sort(lines) // a link row put back is a new row, listed last
	return strings.Join(lines, "\n")
}

// undoDiff lists the lines one side has more of than the other.
func undoDiff(want, got string) string {
	n := map[string]int{}
	for _, l := range strings.Split(want, "\n") {
		n[l]--
	}
	for _, l := range strings.Split(got, "\n") {
		n[l]++
	}
	var out strings.Builder
	for _, l := range slices.Sorted(maps.Keys(n)) {
		for ; n[l] < 0; n[l]++ {
			out.WriteString("- " + l + "\n")
		}
		for ; n[l] > 0; n[l]-- {
			out.WriteString("+ " + l + "\n")
		}
	}
	return out.String()
}
