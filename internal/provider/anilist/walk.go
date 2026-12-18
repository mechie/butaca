package anilist

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
)

// The walk: an anime show is the set of AniList entries connected by
// SEQUEL and PREQUEL relations, taken in both directions (they follow
// story order, not air order, and aren't always symmetric). Each request
// fetches the whole frontier (Page media(id_in)) with two levels of
// relations, the most AniList returns: a third level comes back empty.
// Entries are cached one by one, since batched responses rarely repeat.

const (
	maxWalkEntries  = 40
	maxWalkRequests = 10
	walkBatch       = 50
	entryTTL        = 30 * 24 * time.Hour
)

// Entry is one anime entry as the walk sees it.
type Entry struct {
	ID       int64  `json:"id"`
	MalID    int64  `json:"mal,omitempty"`
	Format   string `json:"format,omitempty"` // "" while AniList doesn't know yet
	Status   string `json:"status,omitempty"`
	Episodes *int   `json:"episodes,omitempty"`
	// Aired is how many episodes are out: all of them once finished,
	// none before it starts; nil while airing with nothing scheduled.
	Aired *int `json:"aired,omitempty"`
	// Duration is the minutes per episode (a film's runtime). Kept even
	// when unknown, so a chain walked before durations were fetched
	// shows by its absence.
	Duration *int       `json:"duration"`
	English  string     `json:"english,omitempty"`
	Romaji   string     `json:"romaji,omitempty"`
	Native   string     `json:"native,omitempty"`
	Start    fuzzy.Date `json:"start,omitempty"`
	Cover    string     `json:"cover,omitempty"`
	// Description is plain text. Kept even when empty, so a chain walked
	// before descriptions were fetched shows by its absence.
	Description string `json:"description"`
	// Genres are AniList's names. Kept even when there are none, so a
	// chain walked before genres were fetched shows by their absence.
	Genres []string `json:"genres"`
	// Edges are its relations that matter to a walk: SEQUEL and PREQUEL
	// (the chain), ALTERNATIVE and SUMMARY (recuts), to other anime.
	Edges []Edge `json:"edges,omitempty"`
}

// Edge is a relation from an entry: Rel is what ID is to it.
type Edge struct {
	Rel string `json:"rel"`
	ID  int64  `json:"id"`
}

// Titles returns the entry's title (English, else romaji) and its
// original title.
func (e Entry) Titles() (title, original string) {
	title, original = strings.TrimSpace(e.English), strings.TrimSpace(e.Romaji)
	if title == "" {
		title, original = original, strings.TrimSpace(e.Native)
	}
	if original == title {
		original = ""
	}
	return title, original
}

func chainRel(rel string) bool { return rel == "SEQUEL" || rel == "PREQUEL" }

// Chain is a walked show: its seasons in order (the first is the root,
// which names and keys the show), the films in it, and what the walk
// couldn't settle yet.
type Chain struct {
	Seed    int64
	Seasons []Entry
	Films   []Entry // by start date, undated last
	// Pending entries have no format yet: neither seasons nor films.
	Pending []Entry
	// Recuts are TV-like entries that re-edit an earlier season.
	Recuts []Entry
	// Truncated: the walk stopped at its limits with entries unvisited.
	Truncated bool
	// Open: something in the chain is still airing, announced or
	// unknown, so a later walk may find more.
	Open bool
}

// SeasonTitle names season i (0-based) by its own title (seasonTitle).
func (c *Chain) SeasonTitle(i int) string {
	return seasonTitle(i+1, c.Seasons[i].English, c.Seasons[i].Romaji)
}

// HasSeason reports whether id is one of the chain's seasons.
func (c *Chain) HasSeason(id int64) bool {
	return slices.ContainsFunc(c.Seasons, func(e Entry) bool { return e.ID == id })
}

// description is that of the entry the show is keyed by: its root, or
// the picked entry when that turned out not to be a season.
func (c *Chain) description() string {
	if len(c.Seasons) > 0 && c.HasSeason(c.Seed) {
		return c.Seasons[0].Description
	}
	for _, l := range [][]Entry{c.Films, c.Pending, c.Recuts} {
		for _, e := range l {
			if e.ID == c.Seed {
				return e.Description
			}
		}
	}
	return ""
}

// IDs returns every entry in the chain, of any kind.
func (c *Chain) IDs() []int64 {
	var ids []int64
	for _, l := range [][]Entry{c.Seasons, c.Films, c.Pending, c.Recuts} {
		for _, e := range l {
			ids = append(ids, e.ID)
		}
	}
	return ids
}

// Walk fetches the chain around seed and classifies it.
func (s *Source) Walk(ctx context.Context, seed int64) (*Chain, error) {
	got := map[int64]*Entry{}
	missing := map[int64]bool{}
	frontier := []int64{seed}
	truncated := false
	for requests := 0; len(frontier) > 0; {
		if len(got) >= maxWalkEntries || requests == maxWalkRequests {
			truncated = true
			break
		}
		var need []int64
		for _, id := range frontier {
			if e, ok := s.cachedEntry(ctx, id); ok {
				got[id] = e
			} else {
				need = append(need, id)
			}
		}
		if len(need) > 0 {
			need = need[:min(len(need), walkBatch, maxWalkEntries-len(got))]
			requests++
			entries, err := s.fetchEntries(ctx, need)
			if err != nil {
				return nil, err
			}
			for _, e := range entries {
				got[e.ID] = e
				s.cacheEntry(ctx, e)
			}
			for _, id := range need {
				if got[id] == nil {
					missing[id] = true
				}
			}
		}
		if got[seed] == nil {
			return nil, provider.ErrNotFound
		}
		frontier = nil
		for _, id := range component(got, seed) {
			for _, ed := range got[id].Edges {
				if chainRel(ed.Rel) && got[ed.ID] == nil && !missing[ed.ID] && !slices.Contains(frontier, ed.ID) {
					frontier = append(frontier, ed.ID)
				}
			}
		}
		slices.Sort(frontier)
	}
	return Build(got, seed, truncated), nil
}

func entryKey(id int64) string { return "walk-entry:" + strconv.FormatInt(id, 10) }

func (s *Source) cachedEntry(ctx context.Context, id int64) (*Entry, bool) {
	c := s.Client.Cache
	if c == nil || provider.IsFresh(ctx) {
		return nil, false
	}
	body, ok, err := c.Get(ctx, s.Client.Name, entryKey(id), s.Client.Now())
	if err != nil || !ok {
		return nil, false
	}
	var e Entry
	var since struct {
		Duration json.RawMessage `json:"duration"` // nil when cached before durations were fetched
		Genres   json.RawMessage `json:"genres"`   // nil when cached before genres were fetched
	}
	if json.Unmarshal(body, &e) != nil || json.Unmarshal(body, &since) != nil || since.Duration == nil || since.Genres == nil {
		return nil, false
	}
	return &e, true
}

func (s *Source) cacheEntry(ctx context.Context, e *Entry) {
	c := s.Client.Cache
	if c == nil {
		return
	}
	body, err := json.Marshal(e)
	if err == nil {
		err = c.Put(ctx, s.Client.Name, entryKey(e.ID), body, s.Client.Now(), entryTTL)
	}
	if err != nil {
		s.Client.Log.Warn("anilist: caching an entry", "id", e.ID, "err", err)
	}
}

const walkFields = `id idMal type format status genres episodes duration nextAiringEpisode { episode }
  title { romaji english native }
  startDate { year month day }
  description(asHtml: false)
  coverImage { extraLarge }`

type walkNode struct {
	media
	Type string `json:"type"`
	length
	Relations *struct {
		Edges []struct {
			RelationType string   `json:"relationType"`
			Node         walkNode `json:"node"`
		} `json:"edges"`
	} `json:"relations"`
}

func (n walkNode) anime() bool { return n.Type == "ANIME" && n.Format != "MUSIC" }

func (n walkNode) entry() *Entry {
	e := &Entry{
		ID: n.ID, Format: n.Format, Status: n.Status, Episodes: n.Episodes, Aired: n.aired(n.Status), Duration: n.Duration,
		English: n.Title.English, Romaji: n.Title.Romaji, Native: n.Title.Native,
		Start: n.date(), Cover: n.cover(), Description: stripTags(n.Description),
		Genres: n.Genres,
	}
	if e.Genres == nil {
		e.Genres = []string{}
	}
	if n.IDMal != nil {
		e.MalID = *n.IDMal
	}
	if n.Relations == nil {
		return e
	}
	for _, ed := range n.Relations.Edges {
		switch ed.RelationType {
		case "SEQUEL", "PREQUEL", "ALTERNATIVE", "SUMMARY":
			if ed.Node.anime() {
				e.Edges = append(e.Edges, Edge{ed.RelationType, ed.Node.ID})
			}
		}
	}
	return e
}

// fetchEntries fetches entries by ID in one request, with two levels of
// relations: it returns the requested entries and the chain neighbours
// that came with their own relations.
func (s *Source) fetchEntries(ctx context.Context, ids []int64) ([]*Entry, error) {
	var resp struct {
		Page struct {
			Media []walkNode `json:"media"`
		} `json:"Page"`
	}
	q := `query ($ids: [Int]) { Page(perPage: 50) { media(id_in: $ids, type: ANIME) { ` + walkFields +
		` relations { edges { relationType node { ` + walkFields +
		` relations { edges { relationType node { id type format } } } } } } } } }`
	// Entries are cached one by one, not the batch.
	if _, err := provider.GraphQL(ctx, s.Client, s.Endpoint, nil, q, map[string]any{"ids": ids}, 0, &resp); err != nil {
		return nil, err
	}
	var out []*Entry
	seen := map[int64]bool{}
	for _, n := range resp.Page.Media {
		if n.Relations == nil || !n.anime() || seen[n.ID] {
			continue
		}
		seen[n.ID] = true
		out = append(out, n.entry())
		for _, ed := range n.Relations.Edges {
			// A neighbour's own relations are the second level, complete;
			// its neighbours' (the third) would come back empty.
			if chainRel(ed.RelationType) && ed.Node.anime() && ed.Node.Relations != nil && !seen[ed.Node.ID] {
				seen[ed.Node.ID] = true
				out = append(out, ed.Node.entry())
			}
		}
	}
	return out, nil
}

// component returns the entries connected to seed by chain relations
// (either side's), sorted by ID.
func component(entries map[int64]*Entry, seed int64) []int64 {
	adj := chainAdjacency(entries)
	seen := map[int64]bool{seed: true}
	queue := []int64{seed}
	for i := 0; i < len(queue); i++ {
		for _, n := range adj[queue[i]] {
			if !seen[n] && entries[n] != nil {
				seen[n] = true
				queue = append(queue, n)
			}
		}
	}
	slices.Sort(queue)
	return queue
}

func chainAdjacency(entries map[int64]*Entry) map[int64][]int64 {
	adj := map[int64][]int64{}
	for id, e := range entries {
		for _, ed := range e.Edges {
			if chainRel(ed.Rel) {
				adj[id] = append(adj[id], ed.ID)
				adj[ed.ID] = append(adj[ed.ID], id)
			}
		}
	}
	return adj
}

// Build classifies and orders the chain around seed from walked entries.
//
//   - A season is TV or TV_SHORT, or an ONA/OVA with 6+ episodes, or one
//     of unknown length that is airing or announced.
//   - A season that is an ALTERNATIVE or SUMMARY of an earlier season in
//     the chain is a recut, not a season.
//   - An entry without a format is pending; anything else is a film.
//
// Seasons are numbered by start date. One without a full date goes right
// after its nearest earlier season in the chain (by PREQUEL/SEQUEL), or
// last if it has none.
func Build(entries map[int64]*Entry, seed int64, truncated bool) *Chain {
	c := &Chain{Seed: seed, Truncated: truncated, Open: truncated}
	ids := component(entries, seed)
	inChain := map[int64]bool{}
	for _, id := range ids {
		inChain[id] = true
	}
	// Chain order: SEQUELs after their PREQUELs, else by date and ID.
	next, pred := map[int64][]int64{}, map[int64][]int64{}
	for _, id := range ids {
		for _, ed := range entries[id].Edges {
			if !inChain[ed.ID] {
				continue
			}
			from, to := id, ed.ID
			switch ed.Rel {
			case "PREQUEL":
				from, to = ed.ID, id
			case "SEQUEL":
			default:
				continue
			}
			if !slices.Contains(next[from], to) {
				next[from] = append(next[from], to)
				pred[to] = append(pred[to], from)
			}
		}
	}
	byDate := func(a, b int64) int {
		return cmp.Or(cmp.Compare(entries[a].Start, entries[b].Start), cmp.Compare(a, b))
	}
	rank := map[int64]int{}
	indeg := map[int64]int{}
	for _, id := range ids {
		indeg[id] = len(pred[id])
	}
	for len(rank) < len(ids) {
		var ready []int64
		for _, id := range ids {
			if _, done := rank[id]; !done && indeg[id] == 0 {
				ready = append(ready, id)
			}
		}
		if len(ready) == 0 { // a cycle: break it at the earliest entry left
			for _, id := range ids {
				if _, done := rank[id]; !done {
					ready = append(ready, id)
				}
			}
		}
		slices.SortFunc(ready, byDate)
		id := ready[0]
		rank[id] = len(rank)
		for _, n := range next[id] {
			indeg[n]--
		}
	}

	var seasons []int64
	for _, id := range ids {
		e := entries[id]
		switch {
		case e.Format == "":
			c.Pending = append(c.Pending, *e)
		case asSeason(e.Format, e.Status, e.Episodes):
			seasons = append(seasons, id)
		default:
			c.Films = append(c.Films, *e)
		}
		switch e.Status {
		case "RELEASING", "NOT_YET_RELEASED", "HIATUS":
			c.Open = true
		}
	}
	c.Open = c.Open || len(c.Pending) > 0
	recut := func(x int64) bool {
		for _, y := range seasons {
			if y != x && related(entries, x, y, "ALTERNATIVE", "SUMMARY") && entries[y].Start.Before(entries[x].Start) {
				return true
			}
		}
		return false
	}
	var kept []int64
	for _, id := range seasons {
		if recut(id) {
			c.Recuts = append(c.Recuts, *entries[id])
		} else {
			kept = append(kept, id)
		}
	}

	// Number the seasons.
	byRank := func(a, b int64) int { return cmp.Compare(rank[a], rank[b]) }
	var order, undated []int64
	for _, id := range kept {
		if entries[id].Start.Precision() == fuzzy.Day {
			order = append(order, id)
		} else {
			undated = append(undated, id)
		}
	}
	slices.SortFunc(order, func(a, b int64) int {
		return cmp.Or(cmp.Compare(entries[a].Start, entries[b].Start), byRank(a, b))
	})
	slices.SortFunc(undated, byRank)
	anchor := map[int64]int64{}
	for _, u := range undated {
		p := nearestPlaced(u, pred, order)
		if p == 0 {
			order = append(order, u)
			continue
		}
		i := slices.Index(order, p)
		for i+1 < len(order) && anchor[order[i+1]] == p {
			i++
		}
		order = slices.Insert(order, i+1, u)
		anchor[u] = p
	}
	for _, id := range order {
		c.Seasons = append(c.Seasons, *entries[id])
	}
	slices.SortFunc(c.Films, func(a, b Entry) int {
		return cmp.Or(a.Start.Compare(b.Start), byRank(a.ID, b.ID))
	})
	slices.SortFunc(c.Pending, func(a, b Entry) int { return byRank(a.ID, b.ID) })
	slices.SortFunc(c.Recuts, func(a, b Entry) int { return byRank(a.ID, b.ID) })
	return c
}

// related reports whether a and b are linked, from either side, by one
// of rels.
func related(entries map[int64]*Entry, a, b int64, rels ...string) bool {
	has := func(x, y int64) bool {
		return slices.ContainsFunc(entries[x].Edges, func(e Edge) bool { return e.ID == y && slices.Contains(rels, e.Rel) })
	}
	return has(a, b) || has(b, a)
}

// nearestPlaced finds the closest entry before u in the chain (following
// PREQUELs back, through films and anything else) that is already in
// order; of several at the same distance, the latest placed. 0 if none.
func nearestPlaced(u int64, pred map[int64][]int64, order []int64) int64 {
	seen := map[int64]bool{u: true}
	level := []int64{u}
	for len(level) > 0 {
		var up []int64
		best, at := int64(0), -1
		for _, x := range level {
			for _, p := range pred[x] {
				if seen[p] {
					continue
				}
				seen[p] = true
				up = append(up, p)
				if i := slices.Index(order, p); i > at {
					best, at = p, i
				}
			}
		}
		if best != 0 {
			return best
		}
		level = up
	}
	return 0
}
