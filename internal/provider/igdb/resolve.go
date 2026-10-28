package igdb

import (
	"context"
	"fmt"
	"regexp"
	"strconv"

	"github.com/mechie/butaca/internal/provider"
)

var (
	slug     = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,200}$`)
	steamApp = regexp.MustCompile(`^[0-9]{1,10}$`)
)

var _ provider.Resolver = (*Source)(nil)

// Resolve finds a game by the slug in its igdb.com/games/<slug> URL, or
// by a Steam app ID through external_games.
func (s *Source) Resolve(ctx context.Context, kind, ref string) (typ, id string, err error) {
	var endpoint, q string
	switch {
	case kind == provider.RefSlug && slug.MatchString(ref):
		endpoint, q = "games", "fields id; where slug = "+quote(ref)+"; limit 1;"
	case kind == provider.RefSteam && steamApp.MatchString(ref):
		endpoint, q = "external_games", fmt.Sprintf("fields game; where external_game_source = %d & uid = %s; limit 1;", steamSource, quote(ref))
	default:
		return "", "", fmt.Errorf("igdb: can't resolve %s %q", kind, ref)
	}
	var rows []struct {
		ID   int64 `json:"id"`
		Game int64 `json:"game"`
	}
	if _, err := s.query(ctx, endpoint, q, fetchTTL, &rows); err != nil {
		return "", "", err
	}
	if len(rows) == 0 {
		return "", "", provider.ErrNotFound
	}
	n := rows[0].ID
	if endpoint == "external_games" {
		n = rows[0].Game
	}
	if n <= 0 {
		return "", "", provider.ErrNotFound
	}
	return "game", strconv.FormatInt(n, 10), nil
}
