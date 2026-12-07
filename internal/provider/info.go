package provider

import (
	"encoding/json"
	"net/url"
	"strconv"
)

// Info is what a provider tells the rest of the app about itself: how
// it is credited and built, where its pages and covers are, and how to
// read what its Fetch stored. Each provider package exports one;
// internal/provider/registry lists them.
type Info struct {
	ID   string
	Home string // its home page, credited in Settings

	// Env names the environment variables holding its credentials, all
	// needed; none means it is always on. BaseEnv names the one that
	// points it at another API base, for tests.
	Env     []string
	BaseEnv string
	// New builds the provider's Source; nil for one that isn't searched.
	New func(Setup) Source

	// Page is a work's page from its ID (path-escaped), or "" where the
	// ID alone can't make one (a page addressed by a slug).
	Page func(typ, id string) string
	// StoredPage, if set, replaces Page for a work in the library: its
	// page from works.external_ids, where a slug or the URL the provider
	// gave is kept.
	StoredPage func(typ string, ids map[string]any) string
	// ParseLink reads a link to one of its sites (a page Page makes,
	// among others); false for a link it doesn't know.
	ParseLink func(SiteURL) (LinkRef, bool)
	// SeriesPage is a series' page from its ID and slug (both
	// path-escaped, either may be ""), or "".
	SeriesPage func(id, slug string) string
	// Describe reads a work's description from the snapshot its Fetch
	// returned (works.metadata); "" for one it doesn't recognise, such
	// as another provider's.
	Describe func(json.RawMessage) string

	// CoverHosts are the image hosts its covers come from, and
	// CoverMirrors the domains (with their subdomains) those may
	// redirect to. AnyCoverHost lets its covers come from any host on a
	// public address instead (a podcast's artwork is wherever its feed
	// says).
	CoverHosts   []string
	CoverMirrors []string
	AnyCoverHost bool
}

// Setup is what a provider's New gets from the app.
type Setup struct {
	Keys    []string // Info.Env's values, in order, none empty
	Base    string   // BaseEnv's value: "" for the real API
	Contact bool     // the User-Agent names a contact
	// Client returns a client with the app's User-Agent and response
	// cache; Uncached one without the cache, for responses that carry a
	// secret.
	Client   func(name string, lim Limits) *Client
	Uncached func(name string, lim Limits) *Client
	State    *State
}

// WorkPage is a library work's page at the provider, or "".
func (i Info) WorkPage(typ string, ids map[string]any) string {
	if i.StoredPage != nil {
		return i.StoredPage(typ, ids)
	}
	if id := PathID(ids, i.ID); id != "" && i.Page != nil {
		return i.Page(typ, id)
	}
	return ""
}

// PathID is ids[key] as a path segment: a number in decimal, a string
// path-escaped, anything else "".
func PathID(ids map[string]any, key string) string {
	return PathValue(ids[key])
}

// PathValue is PathID for a single value.
func PathValue(v any) string {
	switch v := v.(type) {
	case float64:
		return strconv.FormatInt(int64(v), 10)
	case string:
		return url.PathEscape(v)
	}
	return ""
}
