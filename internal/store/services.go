package store

import (
	"context"
	"slices"
)

// ServiceSteam is the service of what's played on Steam, whose hours the
// sync knows.
const ServiceSteam = "steam"

// Services are the stores and launchers a game can be played on, in the
// order they're offered.
var Services = []string{ServiceSteam, "gog", "epic", "itch", "xbox", "playstation", "nintendo", "battlenet", "ea",
	"ubisoft", "humble", "amazon", "googleplay", "appstore", "quest", "pico", "sidequest", "viveport", "physical", "other"}

// UsedServices are the services of the user's passes, most used first.
func (s *Store) UsedServices(ctx context.Context, userID int64) ([]string, error) {
	used, err := queryList(ctx, s.q(ctx), scanOne[string], `SELECT service FROM v_passes WHERE user_id = ? AND service IS NOT NULL
		GROUP BY service ORDER BY count(*) DESC, service`, userID)
	return slices.DeleteFunc(used, func(v string) bool { return !slices.Contains(Services, v) }), err
}
