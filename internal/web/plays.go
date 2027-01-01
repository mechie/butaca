package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/store"
)

type playStats struct {
	Plays, Won, Decided int
	With                string // who it's most played with
}

func statsOf(plays []store.Play) playStats {
	st := playStats{Plays: len(plays)}
	times := map[string]int{}
	for _, p := range plays {
		if p.Outcome != "unfinished" {
			st.Decided++
			if p.Won() {
				st.Won++
			}
		}
		for _, pl := range p.Players {
			if !pl.Self {
				times[pl.Name]++
			}
		}
	}
	best := 0
	for name, n := range times {
		if n > best || n == best && name < st.With {
			st.With, best = name, n
		}
	}
	return st
}

// coPlayer is someone a board game was played with, offered as a row
// of the play sheet; Last says they played the latest play.
type coPlayer struct {
	ID    int64
	Name  string
	Last  bool
	Value string // what the row sends: their name, or their ID to edit a play
}

// playersOf lists who a game was played with, most often first.
func playersOf(plays []store.Play) []coPlayer {
	times := map[int64]int{}
	var out []coPlayer
	for i, p := range plays {
		for _, pl := range p.Players {
			if pl.Self {
				continue
			}
			if times[pl.PersonID] == 0 {
				out = append(out, coPlayer{ID: pl.PersonID, Name: pl.Name, Value: pl.Name, Last: i == 0})
			}
			times[pl.PersonID]++
		}
	}
	slices.SortStableFunc(out, func(a, b coPlayer) int { return times[b.ID] - times[a.ID] })
	return out
}

func (s *server) playAdd(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	f := r.PostForm
	in, err := playInput(f)
	if err == nil {
		// The sheet's rows send names.
		in.Others, in.Winners = append(slices.Clone(f["player"]), in.Others...), append(slices.Clone(f["winner"]), in.Winners...)
		err = s.withUndo(w, r, id, "toast.played", func(ctx context.Context) error {
			_, err := s.store.AddPlay(ctx, userID(r), id, in)
			return err
		})
	}
	if err != nil {
		s.entryFormError(w, r, id, "plays", err)
		return
	}
	redirect(w, r, s.entryURL(id))
}

// playEditData is a play's edit form.
type playEditData struct {
	ID       int64
	Entry    store.Entry
	Outcomes []string
	Players  []coPlayer // who the game was played with, this play's first
	People   store.PeopleChoices
	AllPlays bool // Save and Cancel go back to the page with every play
}

// playEditPage is the edit form of the play in the path, and the play.
func (s *server) playEditPage(r *http.Request) (*page, store.Play, error) {
	ctx, u := r.Context(), userID(r)
	id, ok := s.pathID(r, "id")
	if !ok {
		return nil, store.Play{}, store.ErrNotFound
	}
	p, err := s.store.Play(ctx, u, id)
	if err != nil {
		return nil, p, err
	}
	e, err := s.store.Entry(ctx, u, p.EntryID)
	if err != nil {
		return nil, p, err
	}
	plays, err := s.store.Plays(ctx, u, p.EntryID)
	if err != nil {
		return nil, p, err
	}
	people, err := s.store.PeopleChoices(ctx, u)
	if err != nil {
		return nil, p, err
	}
	players := playersOf(plays)
	for i := range players {
		players[i].Value = s.IDs.Encode(players[i].ID)
	}
	here := func(c coPlayer) int {
		if slices.ContainsFunc(p.Players, func(pl store.Player) bool { return pl.PersonID == c.ID }) {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(players, func(a, b coPlayer) int { return here(a) - here(b) })
	return &page{Data: &playEditData{ID: id, Entry: e, Outcomes: store.Outcomes, Players: players, People: people,
		AllPlays: r.URL.Query().Get("plays") == "all"}}, p, nil
}

// playValues is p as its edit form shows it.
func (s *server) playValues(p store.Play) url.Values {
	f := url.Values{"outcome": {p.Outcome}, "notes": {p.Notes}, "my_score": {""}}
	if p.Date != "" && p.Date.Day() == 0 {
		f["date_y"], f["date_m"], f["date_d"] = []string{""}, []string{""}, []string{""}
		dateForm(f, "date", p.Date)
	} else {
		f.Set("date", string(p.Date))
	}
	for _, pl := range p.Players {
		who, won, value := "player", "winner", "1"
		if pl.Self {
			who, won = "played", "won"
			if pl.Score != 0 {
				f.Set("my_score", strconv.Itoa(pl.Score))
			}
		} else {
			value = s.IDs.Encode(pl.PersonID)
		}
		f.Add(who, value)
		if pl.Winner {
			f.Add(won, value)
		}
	}
	return f
}

func (s *server) playEditForm(w http.ResponseWriter, r *http.Request) {
	pg, p, err := s.playEditPage(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	pg.Form = filled(s.playValues(p))
	s.renderPage(w, r, http.StatusOK, "play_edit", pg)
}

func (s *server) playEdit(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	var pg *page
	var p store.Play
	var t toast
	err := s.shared.Together(ctx, func(ctx context.Context) (err error) {
		if pg, p, err = s.playEditPage(r.WithContext(ctx)); err != nil {
			return err
		}
		pg.Form = playFields.merged(r.PostForm, s.playValues(p))
		if err := s.playRows(ctx, u, pg, r.PostForm); err != nil {
			return err
		}
		in, err := playInput(pg.Form)
		if err != nil {
			return err
		}
		in.People, in.PeopleWon = s.rowIDs(pg.Form["player"]), s.rowIDs(pg.Form["winner"])
		t, err = s.undoToast(r.WithContext(ctx), p.EntryID, "toast.play_edited", func(ctx context.Context) error {
			return s.store.UpdatePlay(ctx, u, p.ID, in)
		})
		return err
	})
	if err != nil {
		if pg == nil {
			s.fail(w, r, err)
			return
		}
		s.formError(w, r, err, "play_edit", pg)
		return
	}
	if t.Entry != 0 { // something changed
		s.setToast(w, t)
	}
	to := s.entryURL(p.EntryID)
	if pg.Data.(*playEditData).AllPlays {
		to += "?plays=all"
	}
	redirect(w, r, to)
}

// playInput is the play a form says, but for its rows of known players
// (player, winner): anyone else is typed in players, with others_won for
// whether they won.
func playInput(f url.Values) (store.PlayInput, error) {
	in := store.PlayInput{Outcome: f.Get("outcome"), Played: f.Get("played") == "1", IWon: f.Get("won") == "1", Notes: f.Get("notes")}
	var err error
	if f.Has("date_y") {
		in.Date, err = formDate(f, "date")
	} else if in.Date, err = fuzzy.Parse(f.Get("date")); err != nil {
		err = &store.ValidationError{Field: "date", Msg: "error.date"}
	}
	if err != nil {
		return in, err
	}
	if v := strings.TrimSpace(f.Get("my_score")); v != "" {
		if in.MyScore, err = strconv.Atoi(v); err != nil {
			return in, &store.ValidationError{Field: "my_score", Msg: "error.my_score"}
		}
	}
	in.Others = store.SplitNames(f.Get("players"))
	if f.Get("others_won") == "1" {
		in.Winners = in.Others
	}
	return in, nil
}

// playRows settles who the edit form's rows say played and won, as people
// are by now (merged into someone since, say), each with a row to show if
// the form is refused. Whoever won was there, unless their row was unticked
// (sent has those shown ticked in there): without app.js their Won stays
// ticked. Nobody wins but in a competitive play, whose Won toggles alone
// show.
func (s *server) playRows(ctx context.Context, u int64, pg *page, sent url.Values) error {
	d, f := pg.Data.(*playEditData), pg.Form
	competitive := f.Get("outcome") == "competitive"
	if competitive && f.Get("won") == "1" && (sent.Has("played") || !slices.Contains(sent["there"], "me")) {
		f.Set("played", "1")
	}
	if f.Get("played") != "1" {
		f.Del("won")
	}
	unticked := slices.DeleteFunc(slices.Clone(sent["there"]), func(v string) bool { return v == "me" || slices.Contains(sent["player"], v) })
	now := map[string][]store.PersonRef{}
	for field, vals := range map[string][]string{"player": f["player"], "winner": f["winner"], "unticked": unticked} {
		var err error
		if now[field], err = s.store.PeopleNow(ctx, u, s.rowIDs(vals)); err != nil {
			return err
		}
	}
	winners := slices.DeleteFunc(now["winner"], func(p store.PersonRef) bool {
		return !slices.Contains(now["player"], p) && (!competitive || slices.Contains(now["unticked"], p))
	})
	players := now["player"]
	f["player"], f["winner"] = nil, nil
	for _, p := range winners {
		f.Add("winner", s.IDs.Encode(p.ID))
		if !slices.Contains(players, p) {
			players = append(players, p)
		}
	}
	for _, p := range players {
		f.Add("player", s.IDs.Encode(p.ID))
		if !slices.ContainsFunc(d.Players, func(c coPlayer) bool { return c.ID == p.ID }) {
			d.Players = append(d.Players, coPlayer{ID: p.ID, Name: p.Name, Value: s.IDs.Encode(p.ID)})
		}
	}
	return nil
}

// rowIDs are the people an edit form's rows send. What isn't an ID is 0,
// nobody's, whom the store doesn't find.
func (s *server) rowIDs(vals []string) []int64 {
	out := make([]int64, len(vals))
	for i, v := range vals {
		out[i], _ = s.IDs.Decode(v)
	}
	return out
}

func (s *server) playDeleteConfirm(w http.ResponseWriter, r *http.Request) {
	s.childDeleteConfirm(w, r, "play", "confirm.delete_play")
}

func (s *server) playDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	entryID, err := s.store.TrashPlay(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, s.entryURL(entryID))
}
