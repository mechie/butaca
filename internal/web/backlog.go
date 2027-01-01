package web

import (
	"cmp"
	"math/rand/v2"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/store"
)

// fitTimes are the times the backlog's Fits tonight menu offers, in
// minutes; ?fits= takes any other too.
var fitTimes = []int{30, 60, 90, 120, 150, 180}

const (
	maxFits = 24 * 60 // the longest ?fits= taken, in minutes: a day
	maxPick = 1 << 20 // the furthest place in a seed's picks
)

// backlogData is the backlog narrowed to Filter: Grow of its Rows, and
// the strip's Types with their Total.
type backlogData struct {
	Rows   []store.BacklogRow
	Filter store.BacklogFilter
	Types  []typeTab
	Total  int
	Grow   growth
	Owned  map[int64][]string // the services its games are owned on, by entry
	// The page itself, for its forms to come back to; with every type;
	// with any length.
	Here, AllURL, AnyURL string
	// The page itself with one row more, for the last row loaded to come
	// back in view moved below it.
	Through string
	Times   []fitTime
	Pick    string // Surprise me's page
	// Unknown is how many more there are whose length isn't known, when
	// only those that fit show.
	Unknown int
}

// typeTab is a type in a strip, and how many titles it holds.
type typeTab struct {
	Type, URL string
	Count     int
}

// fitTime is a choice in the Fits tonight menu; 0 Minutes is any length.
type fitTime struct {
	Minutes int
	URL     string
	Current bool
}

// backlogFilter reads the backlog's filters from q, as of the user's today;
// what it can't read doesn't filter.
func (s *server) backlogFilter(r *http.Request, q url.Values) store.BacklogFilter {
	f := store.BacklogFilter{Today: fuzzy.DayOf(s.today(r))}
	if t := q.Get("type"); slices.Contains(store.WorkTypes, t) {
		f.Type = t
	}
	if n, err := strconv.Atoi(q.Get("fits")); err == nil && n > 0 && n <= maxFits {
		f.Fits = n
	}
	return f
}

// backlogParams is f as backlogFilter reads it.
func backlogParams(f store.BacklogFilter) url.Values {
	q := url.Values{}
	if f.Type != "" {
		q.Set("type", f.Type)
	}
	if f.Fits > 0 {
		q.Set("fits", strconv.Itoa(f.Fits))
	}
	return q
}

func backlogURL(path string, f store.BacklogFilter) string {
	if q := backlogParams(f).Encode(); q != "" {
		return path + "?" + q
	}
	return path
}

func (s *server) backlog(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	f := s.backlogFilter(r, r.URL.Query())
	of := func(typ string) store.BacklogFilter {
		return store.BacklogFilter{Type: typ, Fits: f.Fits, Today: f.Today}
	}
	counts, err := s.store.BacklogCounts(ctx, u, of(""))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The strip lists the types with something waiting, and the one being
	// shown even once it's empty, so the page never loses its own tab.
	total, shown, found := 0, 0, f.Type == ""
	for _, c := range counts {
		total += c.Count
		if c.Type == f.Type {
			shown, found = c.Count, true
		}
	}
	if !found {
		counts = append(counts, store.TypeCount{Type: f.Type})
		slices.SortFunc(counts, func(a, b store.TypeCount) int {
			return cmp.Compare(slices.Index(store.WorkTypes, a.Type), slices.Index(store.WorkTypes, b.Type))
		})
	}
	if f.Type == "" {
		shown = total
	}
	d := backlogData{Filter: f, Total: total, Here: backlogURL("/backlog", f),
		AllURL: backlogURL("/backlog", of("")), AnyURL: backlogURL("/backlog", store.BacklogFilter{Type: f.Type}),
		Pick: backlogURL("/backlog/surprise", f), Owned: map[int64][]string{}}
	for _, c := range counts {
		d.Types = append(d.Types, typeTab{c.Type, backlogURL("/backlog", of(c.Type)), c.Count})
	}
	for _, m := range append([]int{0}, fitTimes...) {
		d.Times = append(d.Times, fitTime{Minutes: m, URL: backlogURL("/backlog", store.BacklogFilter{Type: f.Type, Fits: m}), Current: f.Fits == m})
	}
	if f.Fits > 0 {
		if d.Unknown, err = s.store.BacklogNoLength(ctx, u, f.Type); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	g := s.growing(r.URL.Query())
	d.Grow = s.grown(g, shown, "/backlog", backlogParams(f))
	through := backlogParams(f)
	through.Set("n", strconv.Itoa(g.Shown+1))
	d.Through = "/backlog?" + through.Encode()
	if d.Rows, err = s.store.Backlog(ctx, u, f, g.window()); err != nil {
		s.fail(w, r, err)
		return
	}
	var games []int64
	for _, row := range d.Rows {
		if row.Type == "game" {
			games = append(games, row.EntryID)
		}
	}
	on, err := s.store.OwnedOf(ctx, u, games)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for id, o := range on {
		d.Owned[id] = store.Stores(o)
	}
	s.render(w, r, http.StatusOK, "backlog", "backlog", "backlog.title", d)
}

// surpriseData is a title picked from the backlog as Filter narrows it,
// one of Of (0: there was none to pick); Seed and Next, as PickBacklog
// takes them, lead to another.
type surpriseData struct {
	Pick        store.BacklogRow
	Description string
	Filter      store.BacklogFilter
	Back        string // the backlog it's picked from
	Of, Next    int
	Seed        string
}

// backlogSurprise is Surprise me: a title picked from those the backlog
// shows. Its address holds the pick's seed and place in it, so asking for
// another repeats none until all have come up, and Back and a reload show
// the same. A page opened without them goes to a pick's address; the
// sheet, which has none, shows one.
func (s *server) backlogSurprise(w http.ResponseWriter, r *http.Request) {
	ctx, u, q := r.Context(), userID(r), r.URL.Query()
	f := s.backlogFilter(r, q)
	seed, err := strconv.ParseUint(q.Get("seed"), 36, 64)
	n, nerr := strconv.Atoi(q.Get("place")) // not n, the rows the list under a sheet shows
	if err != nil || nerr != nil || n < 0 || n > maxPick {
		seed, n = rand.Uint64(), 0 // #nosec G404 -- a pick, not a secret
		if !fetched(r) {
			to := backlogParams(f)
			to.Set("seed", strconv.FormatUint(seed, 36))
			to.Set("place", "0")
			seeOther(w, r, "/backlog/surprise?"+to.Encode())
			return
		}
	}
	d := surpriseData{Filter: f, Back: backlogURL("/backlog", f),
		Seed: strconv.FormatUint(seed, 36), Next: n + 1}
	d.Pick, d.Of, err = s.store.PickBacklog(ctx, u, f, seed, n)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if d.Of > 0 {
		e, err := s.store.Entry(ctx, u, d.Pick.EntryID)
		if err == nil {
			d.Description, err = s.describe(r, e)
		}
		if err != nil {
			s.fail(w, r, err)
			return
		}
	}
	s.render(w, r, http.StatusOK, "surprise", "backlog", "surprise.title", d)
}
