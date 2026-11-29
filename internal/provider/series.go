package provider

import "context"

// A SeriesSource knows which works make up a series: a Hardcover series,
// a TMDB collection. The series ID is the one a fetched work carries in
// its ExternalIDs.
type SeriesSource interface {
	Series(ctx context.Context, id string) (*Series, error)
}

// Series is a series' entries, in the provider's order.
type Series struct {
	Name    string
	Slug    string // for its page at the provider, where the ID alone can't make one
	Members []SeriesMember
}

// SeriesMember is one entry of a series. Number is the provider's own
// ("2", "2.5"), or "" where it has none (a TMDB collection's films).
type SeriesMember struct {
	Candidate
	Number string
}
