package tmdb

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strconv"

	"github.com/mechie/butaca/internal/provider"
)

var imdbID = regexp.MustCompile(`^tt[0-9]{1,10}$`)

var _ provider.Resolver = (*Source)(nil)

// Resolve finds a movie or show by its IMDb ID through /find. An
// episode's or season's ID resolves to its show.
func (s *Source) Resolve(ctx context.Context, kind, ref string) (typ, id string, err error) {
	if kind != provider.RefIMDb || !imdbID.MatchString(ref) {
		return "", "", fmt.Errorf("tmdb: can't resolve %s %q", kind, ref)
	}
	type hit struct {
		ID     int64 `json:"id"`
		ShowID int64 `json:"show_id"`
	}
	var resp struct {
		Movies   []hit `json:"movie_results"`
		Shows    []hit `json:"tv_results"`
		Episodes []hit `json:"tv_episode_results"`
		Seasons  []hit `json:"tv_season_results"`
	}
	if _, err := s.get(ctx, "/find/"+ref, url.Values{"external_source": {"imdb_id"}}, fetchTTL, &resp); err != nil {
		return "", "", err
	}
	switch {
	case len(resp.Movies) > 0:
		return "movie", strconv.FormatInt(resp.Movies[0].ID, 10), nil
	case len(resp.Shows) > 0:
		return "show", strconv.FormatInt(resp.Shows[0].ID, 10), nil
	case len(resp.Episodes) > 0 && resp.Episodes[0].ShowID > 0:
		return "show", strconv.FormatInt(resp.Episodes[0].ShowID, 10), nil
	case len(resp.Seasons) > 0 && resp.Seasons[0].ShowID > 0:
		return "show", strconv.FormatInt(resp.Seasons[0].ShowID, 10), nil
	}
	return "", "", provider.ErrNotFound
}
