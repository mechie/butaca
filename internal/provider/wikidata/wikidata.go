// Package wikidata links works across providers through Wikidata's query
// service (SPARQL): an AniList anime entry's TMDB and IMDb IDs, and back.
// It also knows the day some works TMDB dates only to a year came out.
// It isn't a Source: it finds no works of its own.
//
// Limits (docs/research/providers.md): the query service allows 60 s of
// query time a minute per User-Agent and IP, and wants a User-Agent with a
// contact (Butaca's names its repository). Butaca sends one query at a
// time, at most one every 5 s; a query takes well under a second. Long ID
// lists go as a POST: a long GET URL gets a 503. Data is CC0.
package wikidata

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
)

// Limits: one query every 5 s.
var Limits = provider.Limits{Interval: 5 * time.Second, MaxInFlight: 1}

const (
	Endpoint = "https://query.wikidata.org/sparql"
	linksTTL = 24 * time.Hour      // the linking job's batches
	backTTL  = 30 * 24 * time.Hour // TMDB → AniList, asked while the user waits
	// MaxBatch caps the AniList IDs in one query.
	MaxBatch = 200
)

// Linker asks Wikidata.
type Linker struct {
	Client   *provider.Client
	Endpoint string
}

// New returns a Linker.
func New(c *provider.Client) *Linker { return &Linker{Client: c, Endpoint: Endpoint} }

func (l *Linker) Status() provider.Status { return l.Client.Status() }

// Properties.
const (
	pAniList   = "P8729" // AniList anime ID
	pTMDBMovie = "P4947"
	pTMDBTV    = "P4983"
	pIMDb      = "P345"
	pSeries    = "P179" // part of the series
	pPartOf    = "P361"
	pPublished = "P577"
	pStart     = "P580"
)

// AnimeLinks is what Wikidata says of one AniList anime entry. A season
// is often its own item, with the TMDB and IMDb IDs on the series it is
// part of: those come as TMDBTV and IMDb when the item has none itself.
type AnimeLinks struct {
	Items     []string // Wikidata item IDs, e.g. "Q1"
	TMDBTV    []int64
	TMDBMovie []int64
	IMDb      []string
}

// Anime returns the links of each AniList anime ID Wikidata knows, by ID.
// At most MaxBatch IDs, all digits.
func (l *Linker) Anime(ctx context.Context, anilistIDs []string) (map[string]AnimeLinks, error) {
	if len(anilistIDs) == 0 {
		return nil, nil
	}
	if len(anilistIDs) > MaxBatch {
		return nil, fmt.Errorf("wikidata: %d AniList IDs, at most %d", len(anilistIDs), MaxBatch)
	}
	values, err := idValues("AniList", anilistIDs)
	if err != nil {
		return nil, err
	}
	q := `SELECT ?al ?item ?tv ?movie ?imdb ?uptv ?upimdb WHERE {
  VALUES ?al { ` + values + ` }
  ?item wdt:` + pAniList + ` ?al .
  OPTIONAL { ?item wdt:` + pTMDBTV + ` ?tv }
  OPTIONAL { ?item wdt:` + pTMDBMovie + ` ?movie }
  OPTIONAL { ?item wdt:` + pIMDb + ` ?imdb }
  OPTIONAL { ?item wdt:` + pSeries + `|wdt:` + pPartOf + ` ?up . ?up wdt:` + pTMDBTV + ` ?uptv .
    OPTIONAL { ?up wdt:` + pIMDb + ` ?upimdb } }
}`
	rows, err := l.query(ctx, q, linksTTL)
	if err != nil {
		return nil, err
	}
	type acc struct {
		items, tv, movie, imdb, uptv, upimdb []string
	}
	by := map[string]*acc{}
	for _, r := range rows {
		al := r["al"]
		a := by[al]
		if a == nil {
			a = &acc{}
			by[al] = a
		}
		a.items = add(a.items, entity(r["item"]))
		a.tv = add(a.tv, r["tv"])
		a.movie = add(a.movie, r["movie"])
		a.imdb = add(a.imdb, imdbID(r["imdb"]))
		a.uptv = add(a.uptv, r["uptv"])
		a.upimdb = add(a.upimdb, imdbID(r["upimdb"]))
	}
	out := make(map[string]AnimeLinks, len(by))
	for al, a := range by {
		tv, imdb := a.tv, a.imdb
		if len(tv) == 0 {
			tv = a.uptv
		}
		if len(imdb) == 0 {
			imdb = a.upimdb
		}
		out[al] = AnimeLinks{Items: a.items, TMDBTV: numbers(tv), TMDBMovie: numbers(a.movie), IMDb: imdb}
	}
	return out, nil
}

// AniListFor returns the AniList anime entry for a TMDB show or film
// ("show" or "movie"), or "" if Wikidata knows none. For a show it is the
// earliest season's: the series item's own AniList ID, or one of the
// items that are part of it, by date.
func (l *Linker) AniListFor(ctx context.Context, typ, tmdbID string) (string, error) {
	if !provider.IsNumericID(tmdbID) {
		return "", fmt.Errorf("wikidata: bad TMDB ID %q", tmdbID)
	}
	var q string
	switch typ {
	case "movie":
		q = `SELECT ?al WHERE { ?i wdt:` + pTMDBMovie + ` "` + tmdbID + `" ; wdt:` + pAniList + ` ?al . }`
	case "show":
		q = `SELECT ?al ?date WHERE {
  ?s wdt:` + pTMDBTV + ` "` + tmdbID + `" .
  { ?s wdt:` + pAniList + ` ?al . BIND(?s AS ?i) } UNION { ?i wdt:` + pSeries + `|wdt:` + pPartOf + ` ?s . ?i wdt:` + pAniList + ` ?al }
  OPTIONAL { ?i wdt:` + pPublished + `|wdt:` + pStart + ` ?date }
}`
	default:
		return "", fmt.Errorf("wikidata: no TMDB %s", typ)
	}
	rows, err := l.query(ctx, q, backTTL)
	if err != nil {
		return "", err
	}
	// Earliest dated first; undated last; then the lowest ID.
	sort.SliceStable(rows, func(i, j int) bool {
		di, dj := rows[i]["date"], rows[j]["date"]
		if (di == "") != (dj == "") {
			return di != ""
		}
		if di != dj {
			return di < dj
		}
		ni, _ := strconv.ParseInt(rows[i]["al"], 10, 64)
		nj, _ := strconv.ParseInt(rows[j]["al"], 10, 64)
		return ni < nj
	})
	for _, r := range rows {
		if provider.IsNumericID(r["al"]) {
			return r["al"], nil
		}
	}
	return "", nil
}

// TMDBDates are the days Wikidata has a TMDB film or show released on,
// by TMDB ID, earliest first.
type TMDBDates struct {
	Movies, Shows map[string][]fuzzy.Date
}

// ReleaseDays returns the release days Wikidata knows to the day: it
// keeps how precise each date is, and those known to the month or year
// are left out. At most MaxBatch IDs together, all digits.
func (l *Linker) ReleaseDays(ctx context.Context, movies, shows []string) (TMDBDates, error) {
	out := TMDBDates{Movies: map[string][]fuzzy.Date{}, Shows: map[string][]fuzzy.Date{}}
	if n := len(movies) + len(shows); n == 0 {
		return out, nil
	} else if n > MaxBatch {
		return out, fmt.Errorf("wikidata: %d TMDB IDs, at most %d", n, MaxBatch)
	}
	movieIDs, err := idValues("TMDB", movies)
	if err != nil {
		return out, err
	}
	showIDs, err := idValues("TMDB", shows)
	if err != nil {
		return out, err
	}
	rows, err := l.query(ctx, `SELECT ?movie ?tv ?date WHERE {
  { VALUES ?movie { `+movieIDs+` } ?i wdt:`+pTMDBMovie+` ?movie ; p:`+pPublished+` ?s . ?s psv:`+pPublished+` ?v }
  UNION { VALUES ?tv { `+showIDs+` } ?i wdt:`+pTMDBTV+` ?tv ; p:`+pStart+`|p:`+pPublished+` ?s . ?s psv:`+pStart+`|psv:`+pPublished+` ?v }
  ?s wikibase:rank ?rank . FILTER(?rank != wikibase:DeprecatedRank)
  ?v wikibase:timeValue ?date ; wikibase:timePrecision 11 .
}`, backTTL)
	if err != nil {
		return out, err
	}
	slices.SortStableFunc(rows, func(a, b map[string]string) int { return strings.Compare(a["date"], b["date"]) })
	for _, r := range rows {
		date := provider.Date(r["date"])
		if date == "" {
			continue
		}
		if id := r["movie"]; id != "" {
			out.Movies[id] = append(out.Movies[id], date)
		}
		if id := r["tv"]; id != "" {
			out.Shows[id] = append(out.Shows[id], date)
		}
	}
	return out, nil
}

// idValues writes a site's IDs as a SPARQL VALUES list, sorted: the same
// IDs, the same cache key.
func idValues(site string, ids []string) (string, error) {
	values := slices.Sorted(slices.Values(ids))
	for i, id := range values {
		if !provider.IsNumericID(id) {
			return "", fmt.Errorf("wikidata: bad %s ID %q", site, id)
		}
		values[i] = strconv.Quote(id)
	}
	return strings.Join(values, " "), nil
}

// query runs a SPARQL query, returning each result row's values by
// variable (unbound ones absent).
func (l *Linker) query(ctx context.Context, q string, ttl time.Duration) ([]map[string]string, error) {
	body := []byte(url.Values{"query": {q}}.Encode())
	h := http.Header{}
	h.Set("Content-Type", "application/x-www-form-urlencoded")
	h.Set("Accept", "application/sparql-results+json")
	var res struct {
		Results struct {
			Bindings []map[string]struct {
				Value string `json:"value"`
			} `json:"bindings"`
		} `json:"results"`
	}
	if _, err := l.Client.JSON(ctx, provider.Request{
		Method: http.MethodPost, URL: l.Endpoint, Header: h, Body: body,
		CacheKey: provider.BodyKey(l.Endpoint, body), TTL: ttl,
	}, &res); err != nil {
		return nil, err
	}
	out := make([]map[string]string, len(res.Results.Bindings))
	for i, b := range res.Results.Bindings {
		out[i] = make(map[string]string, len(b))
		for k, v := range b {
			out[i][k] = v.Value
		}
	}
	return out, nil
}

// entity turns an item URI into its ID: ".../entity/Q1" → "Q1".
func entity(uri string) string {
	if i := strings.LastIndexByte(uri, '/'); i >= 0 {
		uri = uri[i+1:]
	}
	if len(uri) < 2 || uri[0] != 'Q' || !provider.IsNumericID(uri[1:]) {
		return ""
	}
	return uri
}

// imdbID keeps an IMDb title ID, or returns "".
func imdbID(s string) string {
	if !provider.IsIMDbID(s) {
		return ""
	}
	return s
}

// add appends v to list unless empty or already there.
func add(list []string, v string) []string {
	if v == "" || slices.Contains(list, v) {
		return list
	}
	return append(list, v)
}

// numbers keeps the values that are IDs made of digits.
func numbers(list []string) []int64 {
	var out []int64
	for _, s := range list {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && provider.IsNumericID(s) {
			out = append(out, n)
		}
	}
	return out
}
