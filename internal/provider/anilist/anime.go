package anilist

import (
	"context"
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

const animeFields = `id idMal type format status episodes
  title { romaji english native }
  startDate { year month day }
  description(asHtml: false)
  coverImage { large }
  studios(isMain: true) { nodes { name } }`

type anime struct {
	media
	Episodes *int `json:"episodes"`
	Studios  struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	} `json:"studios"`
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
	var hint []string
	if a.Format != "" {
		hint = append(hint, strings.ReplaceAll(a.Format, "_", " "))
	}
	if a.Episodes != nil && typ == "show" {
		hint = append(hint, fmt.Sprintf("%d ep.", *a.Episodes))
	}
	for _, s := range a.Studios.Nodes {
		hint = append(hint, s.Name)
		break
	}
	c.Hint = strings.Join(hint, " · ")
	return c
}

// seasonTitle names a season: its English title, else "Season N: <romaji>".
func seasonTitle(n int, english, romaji string) string {
	if english != "" {
		return english
	}
	return fmt.Sprintf("Season %d: %s", n, romaji)
}

func (s *Source) searchAnime(ctx context.Context, typ, query string) ([]provider.Candidate, error) {
	formats := "[TV, TV_SHORT, ONA, OVA]"
	if typ == "movie" {
		formats = "[MOVIE, ONA, OVA]"
	}
	var resp struct {
		Page struct {
			Media []anime `json:"media"`
		} `json:"Page"`
	}
	q := `query ($s: String) { Page(perPage: 15) { media(search: $s, type: ANIME, format_in: ` + formats +
		`, sort: [SEARCH_MATCH, POPULARITY_DESC]) { ` + animeFields + ` } } }`
	if _, err := provider.GraphQL(ctx, s.Client, s.Endpoint, nil, q, map[string]any{"s": query}, searchTTL, &resp); err != nil {
		return nil, err
	}
	out := make([]provider.Candidate, 0, len(resp.Page.Media))
	for _, m := range resp.Page.Media {
		// ONAs and OVAs known to be short are films, not shows.
		short := (m.Format == "ONA" || m.Format == "OVA") && m.Episodes != nil && *m.Episodes < minSeasonEpisodes
		if film := short || m.Format == "MOVIE"; film == (typ == "movie") {
			out = append(out, m.candidate(typ))
		}
	}
	return out, nil
}

// fetchAnime fetches one entry: a film, or a show whose only season (for
// now) is the entry itself.
func (s *Source) fetchAnime(ctx context.Context, typ string, id int64) (*provider.Work, error) {
	var resp struct {
		Media *anime `json:"Media"`
	}
	q := `query ($id: Int) { Media(id: $id, type: ANIME) { ` + animeFields + ` } }`
	raw, err := provider.GraphQL(ctx, s.Client, s.Endpoint, nil, q, map[string]any{"id": id}, fetchTTL, &resp)
	if err != nil {
		return nil, err
	}
	if resp.Media == nil {
		return nil, provider.ErrNotFound
	}
	m := *resp.Media
	ids := map[string]any{"anilist": m.ID}
	if m.IDMal != nil {
		ids["mal"] = *m.IDMal
	}
	w := &provider.Work{Candidate: m.candidate(typ), ExternalIDs: ids, Raw: raw}
	if typ == "show" {
		w.Seasons = []provider.Season{{
			Number: 1, Title: seasonTitle(1, m.Title.English, m.Title.Romaji), ReleaseDate: m.date(),
			CoverURL: m.CoverImage.Large, ExternalIDs: map[string]any{"anilist": m.ID},
		}}
	}
	return w, nil
}

func parseID(typ, id string) (int64, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("anilist: bad %s id %q", typ, id)
	}
	return n, nil
}
