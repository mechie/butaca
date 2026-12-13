package tmdb

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
)

// Episode is one episode of a season, as Butaca keeps it: TMDB's season
// response also lists each episode's crew and guest stars, hundreds of KB
// for a long season.
type Episode struct {
	Number  int    `json:"episode_number"`
	AirDate string `json:"air_date,omitempty"`
	Runtime *int   `json:"runtime"` // minutes; null until it airs
}

// SeasonEpisodes is a season's snapshot: works.metadata of a TMDB season.
type SeasonEpisodes struct {
	Episodes []Episode `json:"episodes"`
}

// Episodes returns season n of show id, trimmed to its episodes' numbers,
// air dates and runtimes, as JSON to store: one request.
func (s *Source) Episodes(ctx context.Context, id string, n int) (json.RawMessage, error) {
	if _, err := strconv.ParseInt(id, 10, 64); err != nil || n < 1 {
		return nil, fmt.Errorf("tmdb: bad season %q/%d", id, n)
	}
	var se SeasonEpisodes
	q := url.Values{}
	q.Set("language", s.Lang)
	path := "/tv/" + id + "/season/" + strconv.Itoa(n)
	return s.Client.JSON(ctx, s.request(path, q, fetchTTL, func(body []byte) ([]byte, error) {
		var full SeasonEpisodes
		if err := json.Unmarshal(body, &full); err != nil {
			return nil, err
		}
		if full.Episodes == nil {
			full.Episodes = []Episode{}
		}
		return json.Marshal(full)
	}), &se)
}
