package web

import (
	"context"
	"net/http"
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
	ID   int64
	Name string
	Last bool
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
				out = append(out, coPlayer{ID: pl.PersonID, Name: pl.Name, Last: i == 0})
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
	// Known players come as rows (player, winner), anyone else typed in
	// players, with others_won for whether they won.
	f := r.PostForm
	date, err := fuzzy.Parse(f.Get("date"))
	myScore, scoreErr := 0, error(nil)
	if v := strings.TrimSpace(f.Get("my_score")); v != "" {
		myScore, scoreErr = strconv.Atoi(v)
	}
	switch {
	case err != nil:
		err = &store.ValidationError{Field: "date", Msg: "error.date"}
	case scoreErr != nil:
		err = &store.ValidationError{Field: "my_score", Msg: "error.my_score"}
	default:
		typed := store.SplitNames(f.Get("players"))
		winners := slices.Clone(f["winner"])
		if f.Get("others_won") == "1" {
			winners = append(winners, typed...)
		}
		err = s.withUndo(w, r, id, "toast.played", func(ctx context.Context) error {
			_, err := s.store.AddPlay(ctx, userID(r), id, store.PlayInput{
				Date: date, Outcome: f.Get("outcome"), Played: f.Get("played") == "1", IWon: f.Get("won") == "1",
				MyScore: myScore, Others: append(slices.Clone(f["player"]), typed...),
				Winners: winners, Notes: f.Get("notes"),
			})
			return err
		})
	}
	if err != nil {
		s.entryFormError(w, r, id, "plays", err)
		return
	}
	redirect(w, r, s.entryURL(id))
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
