package web

import (
	"cmp"
	"net/http"
	"slices"
	"strconv"

	"github.com/mechie/butaca/internal/store"
)

func pathYear(r *http.Request) (int, bool) {
	y, err := strconv.Atoi(r.PathValue("year"))
	return y, err == nil && y >= 1000 && y <= 2999
}

func rankingURL(year int, typ string) string {
	return "/year/" + strconv.Itoa(year) + "/rank/" + typ
}

// sortByRank puts each group's ranked rows first, in rank order, and
// keeps the rest in their order (by score).
func sortByRank(groups []rowGroup, ranks map[int64]int) {
	for _, g := range groups {
		slices.SortStableFunc(g.Rows, func(a, b store.Row) int {
			ra, rb := ranks[a.EntryID], ranks[b.EntryID]
			switch {
			case ra == 0 && rb == 0:
				return 0
			case ra == 0:
				return 1
			case rb == 0:
				return -1
			}
			return cmp.Compare(ra, rb)
		})
	}
}

// rankingData is a year's ranking of one type, and the Others to add.
type rankingData struct {
	Year   int
	Type   string
	Ranked []rankPlace
	Others []store.Row
	URL    string
}

type rankPlace struct {
	store.Row
	N int // 1 for the top
}

// ranking shows a year's ranking for one type: the ranked items in order,
// then what else was consumed that year, to add.
func (s *server) ranking(w http.ResponseWriter, r *http.Request) {
	year, ok := pathYear(r)
	typ := r.PathValue("type")
	if !ok || !slices.Contains(store.WorkTypes, typ) {
		s.notFound(w, r)
		return
	}
	ranked, others, err := s.store.YearRanking(r.Context(), userID(r), year, typ)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	places := make([]rankPlace, len(ranked))
	for i, row := range ranked {
		places[i] = rankPlace{row, i + 1}
	}
	s.render(w, r, http.StatusOK, "ranking", "stats", "", rankingData{
		Year: year, Type: typ, Ranked: places, Others: others, URL: rankingURL(year, typ),
	})
}

// rankingEntry reads the year, type and entry of a ranking action.
func (s *server) rankingEntry(r *http.Request) (year int, typ string, id int64, ok bool) {
	year, ok = pathYear(r)
	typ = r.PathValue("type")
	id, idOK := s.pathID(r, "id")
	return year, typ, id, ok && idOK && slices.Contains(store.WorkTypes, typ)
}

func (s *server) rankingAdd(w http.ResponseWriter, r *http.Request) {
	year, typ, id, ok := s.rankingEntry(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if err := s.store.AddToRanking(r.Context(), userID(r), year, typ, id); err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, rankingURL(year, typ))
}

func (s *server) rankingRemove(w http.ResponseWriter, r *http.Request) {
	year, typ, id, ok := s.rankingEntry(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	if err := s.store.RemoveFromRanking(r.Context(), userID(r), year, typ, id); err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, rankingURL(year, typ))
}

// rankingMove moves a ranked item: top, up, down or bottom from the
// buttons, or above another item (before=ID) from a drag in app.js.
func (s *server) rankingMove(w http.ResponseWriter, r *http.Request) {
	year, typ, id, ok := s.rankingEntry(r)
	if !ok {
		s.notFound(w, r)
		return
	}
	var err error
	if b := r.PostFormValue("before"); b != "" {
		before, ok := s.IDs.Decode(b)
		if !ok {
			s.notFound(w, r)
			return
		}
		err = s.store.PlaceInRanking(r.Context(), userID(r), year, typ, id, before)
	} else {
		err = s.store.MoveInRanking(r.Context(), userID(r), year, typ, id, r.PostFormValue("move"))
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	redirect(w, r, rankingURL(year, typ))
}
