package provider

import (
	"context"
	"encoding/json"

	"github.com/mechie/butaca/internal/fuzzy"
)

// A Source finds works in one provider's catalog.
type Source interface {
	// ID names the source in URLs and external_ids, e.g. "tmdb".
	ID() string
	// Types lists the work types it can search.
	Types() []string
	// Search returns candidates for a typed title.
	Search(ctx context.Context, typ, query string) ([]Candidate, error)
	// Fetch returns one work in full, by the ID a Candidate carried.
	Fetch(ctx context.Context, typ, id string) (*Work, error)
}

// Candidate is a search hit, enough to pick the right one.
type Candidate struct {
	Source        string
	ID            string // the source's ID, as text
	Type          string // the work type
	Title         string
	OriginalTitle string
	ReleaseDate   fuzzy.Date
	CoverURL      string
	Overview      string
	Hint          string // a short disambiguation, e.g. an author
}

// Work is a fetched work, normalized.
type Work struct {
	Candidate
	// ExternalIDs is what goes into works.external_ids: the source's own
	// ID plus any others it reports (e.g. IMDb, a TMDB link from AniList).
	ExternalIDs map[string]any
	Seasons     []Season
	// Raw is the provider's response, stored in works.metadata.
	Raw json.RawMessage
}

// Season is one season of a show.
type Season struct {
	Number      int
	Title       string
	ReleaseDate fuzzy.Date
	CoverURL    string
	ExternalIDs map[string]any
}

// Date turns a provider's date ("2024-03-08", "2024", "") into a fuzzy
// date, dropping anything invalid.
func Date(s string) fuzzy.Date {
	if len(s) > 10 {
		s = s[:10]
	}
	d, err := fuzzy.Parse(s)
	if err != nil {
		return ""
	}
	return d
}
