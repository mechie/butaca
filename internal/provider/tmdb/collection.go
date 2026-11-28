package tmdb

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"

	"github.com/mechie/butaca/internal/provider"
)

// Series returns a collection's films by release date, undated last.
func (s *Source) Series(ctx context.Context, id string) (*provider.Series, error) {
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		return nil, err
	}
	var v json.RawMessage
	raw, err := s.get(ctx, "/collection/"+id, url.Values{}, fetchTTL, &v)
	if err != nil {
		return nil, err
	}
	return CollectionFrom(raw)
}

// CollectionFrom reads a /collection response.
func CollectionFrom(raw json.RawMessage) (*provider.Series, error) {
	var d struct {
		Name  string   `json:"name"`
		Parts []result `json:"parts"`
	}
	if err := json.Unmarshal(raw, &d); err != nil {
		return nil, err
	}
	out := &provider.Series{Name: d.Name}
	for _, p := range d.Parts {
		if p.ID == 0 || p.Title == "" {
			continue
		}
		out.Members = append(out.Members, provider.SeriesMember{Candidate: p.candidate("movie")})
	}
	slices.SortStableFunc(out.Members, func(a, b provider.SeriesMember) int {
		switch {
		case a.ReleaseDate == "" || b.ReleaseDate == "":
			return len(b.ReleaseDate) - len(a.ReleaseDate) // undated last
		}
		return a.ReleaseDate.Compare(b.ReleaseDate)
	})
	return out, nil
}
