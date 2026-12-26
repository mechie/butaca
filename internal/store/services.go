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

// OnSteam says whether the entry is a game in the user's Steam library, as
// last synced.
func (s *Store) OnSteam(ctx context.Context, userID, entryID int64) (bool, error) {
	type app struct{ id, igdb int64 }
	apps, err := queryList(ctx, s.q(ctx), func(r scanner) (app, error) {
		var x app
		return x, r.Scan(&x.id, &x.igdb)
	}, `SELECT app_id, coalesce(igdb_id, 0) FROM steam_games WHERE user_id = ?1
		AND synced_at = (SELECT max(synced_at) FROM steam_games WHERE user_id = ?1)`, userID)
	if err != nil || len(apps) == 0 {
		return false, err
	}
	links, err := loadSteamLinks(ctx, s.q(ctx), userID)
	return slices.ContainsFunc(apps, func(x app) bool { return links.entry(x.id, x.igdb) == entryID }), err
}
