package anilist

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/provider"
)

// Anime: a show is a chain of AniList entries (one per season or cour),
// found by Walk. Searching and fetching here deal with single entries:
// the picked entry becomes a show with one season, and the walk fills in
// the rest later.

// minSeasonEpisodes is the episode count from which an ONA or OVA counts
// as a season rather than a film.
const minSeasonEpisodes = 6

const animeFields = `id idMal type format status genres episodes duration nextAiringEpisode { episode }
  title { romaji english native }
  startDate { year month day }
  description(asHtml: false)
  coverImage { extraLarge }
  studios(isMain: true) { nodes { name } }`

type anime struct {
	media
	length
	Studios struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	} `json:"studios"`
}

// length is how long an anime entry is, as AniList says.
type length struct {
	Episodes *int `json:"episodes"`
	Duration *int `json:"duration"` // minutes per episode
	Next     *struct {
		Episode int `json:"episode"`
	} `json:"nextAiringEpisode"`
}

// aired is how many episodes are out: AniList lists the next one to air
// while a season airs, and often no total until it ends; a cancelled
// season's total is what came out.
func (l length) aired(status string) *int {
	var n int
	switch {
	case l.Next != nil:
		n = l.Next.Episode - 1
	case (status == "FINISHED" || status == "CANCELLED") && l.Episodes != nil:
		n = *l.Episodes
	case status == "NOT_YET_RELEASED":
	default:
		return nil
	}
	return &n
}

// asSeason reports whether an entry of this format and size is a season
// (TV, or an ONA/OVA long enough or still airing) rather than a film.
func asSeason(format, status string, episodes *int) bool {
	switch format {
	case "TV", "TV_SHORT":
		return true
	case "ONA", "OVA":
		if episodes == nil {
			return status == "RELEASING" || status == "NOT_YET_RELEASED"
		}
		return *episodes >= minSeasonEpisodes
	}
	return false
}

func (a anime) candidate(typ string) provider.Candidate {
	c := a.media.candidate()
	c.Type = typ
	c.Format = a.Format
	if a.Episodes != nil && typ == "show" {
		c.Episodes = *a.Episodes
	}
	if len(a.Studios.Nodes) > 0 {
		c.Hint = a.Studios.Nodes[0].Name
	}
	return c
}

// seasonTitle names a season by its own title: English, else romaji. One
// with neither is "Season N", as TMDB names an untitled season, which
// pages show in the viewer's language.
func seasonTitle(n int, english, romaji string) string {
	if english = strings.TrimSpace(english); english != "" {
		return english
	}
	if romaji = strings.TrimSpace(romaji); romaji != "" {
		return romaji
	}
	return fmt.Sprintf("Season %d", n)
}

// animeSearch is the query for one anime search: shows (TV, and ONAs and
// OVAs) or films (and ONAs and OVAs, which may be short).
func animeSearch(typ string) string {
	return `query ($s: String) { Page(perPage: 15) { ` + animeMedia(typ, "$s") + ` } }`
}

// animeMedia is the media field of an anime search for typ, searching
// for the variable v.
func animeMedia(typ, v string) string {
	formats := "[TV, TV_SHORT, ONA, OVA]"
	if typ == "movie" {
		formats = "[MOVIE, ONA, OVA]"
	}
	return `media(search: ` + v + `, type: ANIME, format_in: ` + formats + `, sort: [SEARCH_MATCH, POPULARITY_DESC]) { ` + animeFields + ` }`
}

type animePage struct {
	Page struct {
		Media []anime `json:"media"`
	} `json:"Page"`
}

func (s *Source) searchAnime(ctx context.Context, typ, query string) ([]provider.Candidate, error) {
	var resp animePage
	if _, err := provider.GraphQL(ctx, s.Client, s.Endpoint, nil, animeSearch(typ), map[string]any{"s": query}, searchTTL, &resp); err != nil {
		return nil, err
	}
	return animeCandidates(typ, resp.Page.Media), nil
}

// animeCandidates keeps the hits of the type searched for: ONAs and OVAs
// known to be short are films, not shows.
func animeCandidates(typ string, media []anime) []provider.Candidate {
	out := make([]provider.Candidate, 0, len(media))
	for _, m := range media {
		short := (m.Format == "ONA" || m.Format == "OVA") && m.Episodes != nil && *m.Episodes < minSeasonEpisodes
		if film := short || m.Format == "MOVIE"; film == (typ == "movie") {
			out = append(out, m.candidate(typ))
		}
	}
	return out
}

// Query is one search of a batch: an anime show or film by title.
type Query struct {
	Type string // "show" or "movie"
	Text string
}

// searchBatch is how many searches share a request: AniList counts a
// request as one whatever it holds (docs/research/providers.md).
const searchBatch = 10

// SearchBatch runs anime searches, up to 10 per request as aliased
// fields (a0: Page {...} a1: Page {...}), and returns each query's
// candidates in order. Each answer is cached as its own search would be,
// so a later Search for the same text is served from the cache, and
// queries already cached aren't asked again.
func (s *Source) SearchBatch(ctx context.Context, queries []Query) ([][]provider.Candidate, error) {
	out := make([][]provider.Candidate, len(queries))
	var ask []Query // not cached, each once
	where := map[Query][]int{}
	for i, q := range queries {
		if q.Type != "show" && q.Type != "movie" {
			return nil, fmt.Errorf("anilist: can't batch-search %s", q.Type)
		}
		var page animePage
		ok, err := provider.CachedGraphQL(ctx, s.Client, s.Endpoint, animeSearch(q.Type), map[string]any{"s": q.Text}, &page)
		if err != nil {
			return nil, err
		}
		if ok {
			out[i] = animeCandidates(q.Type, page.Page.Media)
			continue
		}
		if where[q] == nil {
			ask = append(ask, q)
		}
		where[q] = append(where[q], i)
	}
	for start := 0; start < len(ask); start += searchBatch {
		part := ask[start:min(start+searchBatch, len(ask))]
		var params, fields []string
		vars := map[string]any{}
		for i, q := range part {
			v := "s" + strconv.Itoa(i)
			params = append(params, "$"+v+": String")
			fields = append(fields, "a"+strconv.Itoa(i)+": Page(perPage: 15) { "+animeMedia(q.Type, "$"+v)+" }")
			vars[v] = q.Text
		}
		var resp map[string]json.RawMessage
		query := "query (" + strings.Join(params, ", ") + ") { " + strings.Join(fields, " ") + " }"
		// The batch isn't cached as a whole; its parts are, below.
		if _, err := provider.GraphQL(ctx, s.Client, s.Endpoint, nil, query, vars, 0, &resp); err != nil {
			return nil, err
		}
		for i, q := range part {
			raw := resp["a"+strconv.Itoa(i)]
			if raw == nil {
				return nil, fmt.Errorf("anilist: batch answer without a%d", i)
			}
			var page struct {
				Media []anime `json:"media"`
			}
			if err := json.Unmarshal(raw, &page); err != nil {
				return nil, fmt.Errorf("anilist: %w", err)
			}
			data, _ := json.Marshal(map[string]json.RawMessage{"Page": raw})
			if err := provider.CacheGraphQL(ctx, s.Client, s.Endpoint, animeSearch(q.Type), map[string]any{"s": q.Text}, data, searchTTL); err != nil {
				s.Client.Log.Warn("anilist: caching a search", "err", err)
			}
			for _, j := range where[q] {
				out[j] = animeCandidates(q.Type, page.Media)
			}
		}
	}
	return out, nil
}

// fetchAnime fetches one entry: a film, or a show whose only season (for
// now) is the entry itself.
func (s *Source) fetchAnime(ctx context.Context, typ string, id int64) (*provider.Work, error) {
	m, raw, err := s.anime(ctx, id)
	if err != nil {
		return nil, err
	}
	ids := map[string]any{"anilist": m.ID}
	if m.IDMal != nil {
		ids["mal"] = *m.IDMal
	}
	w := &provider.Work{Candidate: m.candidate(typ), ExternalIDs: ids, Raw: raw}
	if typ == "show" {
		w.Seasons = []provider.Season{{
			Number: 1, Title: seasonTitle(1, m.Title.English, m.Title.Romaji), ReleaseDate: m.date(),
			CoverURL: m.cover(), ExternalIDs: map[string]any{"anilist": m.ID},
		}}
	}
	return w, nil
}

func (s *Source) anime(ctx context.Context, id int64) (anime, json.RawMessage, error) {
	var resp struct {
		Media *anime `json:"Media"`
	}
	q := `query ($id: Int) { Media(id: $id, type: ANIME) { ` + animeFields + ` } }`
	raw, err := provider.GraphQL(ctx, s.Client, s.Endpoint, nil, q, map[string]any{"id": id}, fetchTTL, &resp)
	if err != nil {
		return anime{}, nil, err
	}
	if resp.Media == nil {
		return anime{}, nil, provider.ErrNotFound
	}
	return *resp.Media, raw, nil
}

var _ provider.Resolver = (*Source)(nil)

// Resolve tells whether an anime entry, from its anilist.co/anime/<id>
// link, is a show or a film. Its Fetch then answers from the cache.
func (s *Source) Resolve(ctx context.Context, kind, ref string) (typ, id string, err error) {
	n, err := parseID("anime", ref)
	if kind != provider.RefAnime || err != nil {
		return "", "", fmt.Errorf("anilist: can't resolve %s %q", kind, ref)
	}
	m, _, err := s.anime(ctx, n)
	if err != nil {
		return "", "", err
	}
	if asSeason(m.Format, m.Status, m.Episodes) {
		return "show", ref, nil
	}
	return "movie", ref, nil
}

func parseID(typ, id string) (int64, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("anilist: bad %s id %q", typ, id)
	}
	return n, nil
}
