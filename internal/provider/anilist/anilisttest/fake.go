// Package anilisttest is an in-memory AniList for tests of what uses it
// (matching, the review page): anime entries and their relations, searched
// by title and walked with the real chain rules (anilist.Build). Nothing
// touches the network.
package anilisttest

import (
	"context"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/anilist"
)

// Fake is an AniList holding Entries. Searches match an entry whose
// English or romaji title contains the text (ignoring case).
type Fake struct {
	Entries map[int64]*anilist.Entry
	Err     error // every call fails with it, if set

	mu      sync.Mutex
	Batches [][]anilist.Query // each SearchBatch call's queries
	Walks   []int64           // each Walk's seed
	Fresh   []bool            // whether each Walk was asked past the cache
}

// New returns a fake holding entries.
func New(entries ...anilist.Entry) *Fake {
	f := &Fake{Entries: map[int64]*anilist.Entry{}}
	for _, e := range entries {
		f.Entries[e.ID] = &e
	}
	return f
}

// Entry makes an entry: format TV, MOVIE, ONA…; start a date ("2020-04-01").
func Entry(id int64, format, english, romaji, start string, edges ...anilist.Edge) anilist.Entry {
	eps, minutes := 12, 24
	if format == "MOVIE" {
		eps, minutes = 1, 95
	}
	return anilist.Entry{ID: id, Format: format, Status: "FINISHED", Episodes: &eps, Aired: &eps, Duration: &minutes, English: english, Romaji: romaji,
		Start: provider.Date(start), Cover: "https://s4.anilist.co/file/" + strconv.FormatInt(id, 10) + ".png", Edges: edges}
}

// Sequel and Prequel make chain edges.
func Sequel(id int64) anilist.Edge  { return anilist.Edge{Rel: "SEQUEL", ID: id} }
func Prequel(id int64) anilist.Edge { return anilist.Edge{Rel: "PREQUEL", ID: id} }

func (f *Fake) ID() string              { return "anilist" }
func (f *Fake) Types() []string         { return []string{"comic", "show", "movie"} }
func (f *Fake) Status() provider.Status { return provider.Status{} }

func film(e *anilist.Entry) bool { return e.Format == "MOVIE" || e.Format == "SPECIAL" }

func candidate(e *anilist.Entry, typ string) provider.Candidate {
	title, original := e.Titles()
	return provider.Candidate{Source: "anilist", ID: strconv.FormatInt(e.ID, 10), Type: typ, Title: title,
		OriginalTitle: original, ReleaseDate: e.Start, Format: e.Format}
}

// Search finds anime shows or films.
func (f *Fake) Search(_ context.Context, typ, query string) ([]provider.Candidate, error) {
	if f.Err != nil {
		return nil, f.Err
	}
	q := strings.ToLower(query)
	var out []provider.Candidate
	for _, id := range slices.Sorted(maps.Keys(f.Entries)) {
		e := f.Entries[id]
		if film(e) != (typ == "movie") {
			continue
		}
		if strings.Contains(strings.ToLower(e.English), q) || strings.Contains(strings.ToLower(e.Romaji), q) {
			out = append(out, candidate(e, typ))
		}
	}
	return out, nil
}

// SearchBatch runs each search, recording the batch.
func (f *Fake) SearchBatch(ctx context.Context, queries []anilist.Query) ([][]provider.Candidate, error) {
	f.mu.Lock()
	f.Batches = append(f.Batches, slices.Clone(queries))
	f.mu.Unlock()
	out := make([][]provider.Candidate, len(queries))
	for i, q := range queries {
		var err error
		if out[i], err = f.Search(ctx, q.Type, q.Text); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Fetch returns a film, or an entry as a one-season show.
func (f *Fake) Fetch(_ context.Context, typ, id string) (*provider.Work, error) {
	if f.Err != nil {
		return nil, f.Err
	}
	n, _ := strconv.ParseInt(id, 10, 64)
	e := f.Entries[n]
	if e == nil {
		return nil, provider.ErrNotFound
	}
	w := &provider.Work{Candidate: candidate(e, typ), ExternalIDs: map[string]any{"anilist": e.ID},
		Raw: []byte(`{"id":` + id + `}`)}
	if typ == "show" {
		w.Seasons = []provider.Season{{Number: 1, Title: w.Title, ExternalIDs: map[string]any{"anilist": e.ID}}}
	}
	return w, nil
}

// Walk builds the chain around seed with the real rules.
func (f *Fake) Walk(ctx context.Context, seed int64) (*anilist.Chain, error) {
	f.mu.Lock()
	f.Walks = append(f.Walks, seed)
	f.Fresh = append(f.Fresh, provider.IsFresh(ctx))
	f.mu.Unlock()
	if f.Err != nil {
		return nil, f.Err
	}
	if f.Entries[seed] == nil {
		return nil, provider.ErrNotFound
	}
	entries := map[int64]*anilist.Entry{}
	for id, e := range f.Entries {
		c := *e
		entries[id] = &c
	}
	return anilist.Build(entries, seed, false), nil
}
