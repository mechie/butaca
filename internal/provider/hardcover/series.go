package hardcover

import (
	"cmp"
	"context"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/provider"
)

const seriesQuery = `query ($id: Int!) {
  series(where: {id: {_eq: $id}}) {
    name slug
    book_series(order_by: {position: asc_nulls_last}) {
      position
      book { id title slug release_date release_year users_count image { url } }
    }
  }
}`

// Series returns a series' books in order, one per position (see
// SeriesFrom).
func (s *Source) Series(ctx context.Context, id string) (*provider.Series, error) {
	n, err := strconv.Atoi(id)
	if err != nil {
		return nil, err
	}
	var data json.RawMessage
	raw, err := s.query(ctx, seriesQuery, map[string]any{"id": n}, fetchTTL, &data)
	if err != nil {
		return nil, err
	}
	return SeriesFrom(raw)
}

// SeriesFrom reads a series query's data. Hardcover lists every edition-level
// book it has in a series: translations and box sets share a position with
// the book they hold, and split editions ("Part 1 of 2") sit at x.1, x.2.
// What's kept is the most-read book at each position, among those with
// readers, less a fractional one whose title starts with the title kept
// at its whole number. Other fractional positions are the novellas and
// stories between books. Books without a position (companions, audio
// sets) are left out. Hardcover's compilation flag and categories are
// user-entered and unreliable, so they aren't used.
func SeriesFrom(raw json.RawMessage) (*provider.Series, error) {
	var resp struct {
		Series []struct {
			Name       string `json:"name"`
			Slug       string `json:"slug"`
			BookSeries []struct {
				Position *float64 `json:"position"`
				Book     struct {
					ID          int    `json:"id"`
					Title       string `json:"title"`
					Slug        string `json:"slug"`
					ReleaseDate string `json:"release_date"`
					ReleaseYear int    `json:"release_year"`
					UsersCount  int    `json:"users_count"`
					Image       *struct {
						URL string `json:"url"`
					} `json:"image"`
				} `json:"book"`
			} `json:"book_series"`
		} `json:"series"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	if len(resp.Series) == 0 {
		return nil, provider.ErrNotFound
	}
	sr := resp.Series[0]
	type pick struct {
		pos   float64
		users int
		m     provider.SeriesMember
	}
	best := map[float64]pick{}
	for _, bs := range sr.BookSeries {
		b := bs.Book
		if bs.Position == nil || b.UsersCount == 0 || b.ID == 0 || strings.TrimSpace(b.Title) == "" {
			continue
		}
		if p, ok := best[*bs.Position]; ok && p.users >= b.UsersCount {
			continue
		}
		m := provider.SeriesMember{Candidate: provider.Candidate{
			Source: "hardcover", ID: strconv.Itoa(b.ID), Type: "book", Title: strings.TrimSpace(b.Title),
			ReleaseDate: releaseDate(b.ReleaseDate, b.ReleaseYear), URL: bookURL(b.Slug),
		}, Number: strconv.FormatFloat(*bs.Position, 'f', -1, 64)}
		if b.Image != nil {
			m.CoverURL = b.Image.URL
		}
		best[*bs.Position] = pick{*bs.Position, b.UsersCount, m}
	}
	picks := slices.SortedFunc(func(yield func(pick) bool) {
		for _, p := range best {
			if !yield(p) {
				return
			}
		}
	}, func(a, b pick) int { return cmp.Compare(a.pos, b.pos) })
	out := &provider.Series{Name: sr.Name, Slug: sr.Slug}
	for _, p := range picks {
		if whole, ok := best[math.Floor(p.pos)]; ok && whole.pos != p.pos &&
			strings.HasPrefix(strings.ToLower(p.m.Title), strings.ToLower(whole.m.Title)) {
			continue
		}
		out.Members = append(out.Members, p.m)
	}
	return out, nil
}
