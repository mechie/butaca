package provider

import "context"

// RefID means a reference is the source's own ID, ready for Fetch.
const RefID = "id"

// Kinds of reference a Resolver understands, besides a source's own ID.
const (
	RefSlug  = "slug"  // the source's own web page slug, e.g. hardcover.app/books/<slug>
	RefIMDb  = "imdb"  // an IMDb title ID, tt…
	RefSteam = "steam" // a Steam app ID
	RefAnime = "anime" // an AniList anime ID, which may be a show or a film
)

// A Resolver is a Source that can find a work by another reference to
// it: a slug from its own site, or another catalog's ID. The share target
// uses it for links that don't carry the source's ID.
type Resolver interface {
	// Resolve returns the work's type and the ID Fetch takes, or
	// ErrNotFound. Kinds it doesn't handle are an error too.
	Resolve(ctx context.Context, kind, ref string) (typ, id string, err error)
}
