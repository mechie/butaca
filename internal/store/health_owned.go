package store

import (
	"context"
	"database/sql"
	"regexp"
	"slices"

	"github.com/mechie/butaca/internal/fuzzy"
)

// The check of playthroughs that don't say their store, though the user
// owns the game on one. "Not a problem" is for good: there's no
// fingerprint.

// StorelessPass is a playthrough on no service, of a game the user owns
// on Stores.
type StorelessPass struct {
	PassID, EntryID   int64
	Title, Cover      string
	Status            string
	Started, Finished fuzzy.Date
	Stores            []string // those it may have been on
}

// platformKinds tell what a platform is, by the names and short forms people type. A
// PC's headset is a computer too.
var platformKinds = map[string]*regexp.Regexp{
	"computer":    regexp.MustCompile(`(?i)\b(pc|windows|mac|macos|macbook|linux|steam|steamos|steamvr|browser|index|rift|vive)\b`),
	"mac":         regexp.MustCompile(`(?i)\b(mac|macos|macbook)\b`),
	"playstation": regexp.MustCompile(`(?i)\b(ps[1-5px]?|ps ?vita|psvr2?|playstation|vita)\b`),
	"nintendo":    regexp.MustCompile(`(?i)\b(nintendo|switch|wiiu?|[3n]?ds|gamecube|ngc|game ?boy|gba|s?nes|n64)\b`),
	"xbox":        regexp.MustCompile(`(?i)\b(xbox|x360|xone|series [xs])\b`),
	"android":     regexp.MustCompile(`(?i)\bandroid\b`),
	"ios":         regexp.MustCompile(`(?i)\b(ios|iphone|ipad|ipados)\b`),
	"quest":       regexp.MustCompile(`(?i)\b(quest|oculus)\b`),
	"pico":        regexp.MustCompile(`(?i)\bpico\b`),
}

// storeKinds are the platformKinds each store sells for. Those not here
// sell for any.
var storeKinds = map[string][]string{
	ServiceSteam: {"computer"}, "gog": {"computer"}, "epic": {"computer"}, "itch": {"computer"}, "battlenet": {"computer"},
	"ea": {"computer"}, "ubisoft": {"computer"}, "humble": {"computer"}, "amazon": {"computer"},
	"xbox": {"xbox", "computer"}, "playstation": {"playstation"}, "nintendo": {"nintendo"},
	"googleplay": {"android"}, "appstore": {"ios", "mac"},
	"quest": {"quest"}, "pico": {"pico"}, "sidequest": {"quest", "pico"}, "viveport": {"computer"},
}

// mayBeOn says whether a playthrough on the platform, "" if not said, may
// be on the service. On a platform it doesn't know, only a service that
// sells for any may be: what this says is filled in.
func mayBeOn(service, platform string) bool {
	kinds, bound := storeKinds[service]
	return !bound || platform == "" ||
		slices.ContainsFunc(kinds, func(k string) bool { return platformKinds[k].MatchString(platform) })
}

// StorelessPasses lists the window w of the user's playthroughs on no
// service, of games they own on one it may have been on, by title: the
// open ones, or the dismissed. It counts both, and the open ones
// FillStores would fill in.
func (s *Store) StorelessPasses(ctx context.Context, userID int64, dismissed bool, w Window) ([]StorelessPass, HealthCount, int, error) {
	all, err := s.storeless(ctx, userID)
	if err != nil {
		return nil, HealthCount{}, 0, err
	}
	fill, err := s.onlyStore(ctx, userID, all)
	if err != nil {
		return nil, HealthCount{}, 0, err
	}
	list, n, err := healthSplit(ctx, s, userID, HealthNoStore, all, func(p StorelessPass) ([2]int64, string) {
		return pairKey(p.PassID, 0), fingerprint()
	}, dismissed, w)
	return list, n, len(fill), err
}

// storeless is every such playthrough.
func (s *Store) storeless(ctx context.Context, userID int64) ([]StorelessPass, error) {
	type found struct {
		StorelessPass
		platform string
	}
	rows, err := queryList(ctx, s.q(ctx), func(r scanner) (found, error) {
		var x found
		var started, finished string
		err := r.Scan(&x.PassID, &x.EntryID, &x.Title, &x.Cover, &x.Status, &started, &finished, &x.platform)
		x.Started, x.Finished = fuzzy.Date(started), fuzzy.Date(finished)
		return x, err
	}, `SELECT p.id, p.entry_id, `+shownTitle(ctx, "w")+`, coalesce(w.cover_path, ''), p.status,
			coalesce(p.started, ''), coalesce(p.finished, ''), coalesce(p.platform, '')
		FROM v_passes p JOIN works w ON w.id = p.work_id
		WHERE p.user_id = ?1 AND w.type = 'game' AND p.service IS NULL
			AND p.entry_id IN (SELECT entry_id FROM v_owned WHERE user_id = ?1)
		ORDER BY `+byTitle(ctx, "w")+`, p.entry_id, p.id`, userID)
	if err != nil {
		return nil, err
	}
	var entries []int64
	for _, x := range rows {
		entries = append(entries, x.EntryID)
	}
	owned, err := s.OwnedOf(ctx, userID, entries)
	if err != nil {
		return nil, err
	}
	var out []StorelessPass
	for _, x := range rows {
		x.Stores = slices.DeleteFunc(Stores(owned[x.EntryID]), func(v string) bool { return !mayBeOn(v, x.platform) })
		if len(x.Stores) > 0 {
			out = append(out, x.StorelessPass)
		}
	}
	return out, nil
}

// onlyStore lists those of all that can only have been on one store,
// without the dismissed.
func (s *Store) onlyStore(ctx context.Context, userID int64, all []StorelessPass) ([]StorelessPass, error) {
	gone, err := s.healthDismissed(ctx, userID, HealthNoStore)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(slices.Clone(all), func(p StorelessPass) bool {
		_, no := gone[pairKey(p.PassID, 0)]
		return no || len(p.Stores) != 1
	}), nil
}

// FillStores says of every playthrough that can only have been on one
// store that it was.
func (s *Store) FillStores(ctx context.Context, userID int64) (Changed, error) {
	var c Changed
	err := withTx(ctx, s.DB, func(ctx context.Context, tx *sql.Tx) error {
		all, err := s.storeless(ctx, userID)
		if err != nil {
			return err
		}
		fill, err := s.onlyStore(ctx, userID, all)
		if err != nil || len(fill) == 0 {
			return err
		}
		before, err := lastChange(ctx, tx)
		if err != nil {
			return err
		}
		for _, p := range fill {
			if err := s.setPassStore(ctx, tx, userID, p, p.Stores[0]); err != nil {
				return err
			}
		}
		c.Entries, c.From = len(fill), before+1
		c.To, err = lastChange(ctx, tx)
		return err
	})
	return c, err
}

// FillStore says which store a playthrough on none was on, one the user
// owns the game on. ErrNotFound: it isn't such a playthrough.
func (s *Store) FillStore(ctx context.Context, userID, passID int64, service string) error {
	return withTx(ctx, s.DB, func(ctx context.Context, tx *sql.Tx) error {
		all, err := s.storeless(ctx, userID)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(all, func(p StorelessPass) bool { return p.PassID == passID && slices.Contains(p.Stores, service) })
		if i < 0 {
			return ErrNotFound
		}
		return s.setPassStore(ctx, tx, userID, all[i], service)
	})
}

func (s *Store) setPassStore(ctx context.Context, tx *sql.Tx, userID int64, p StorelessPass, service string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE passes SET service = ?, updated_at = `+nowSQL+` WHERE id = ?`, service, p.PassID); err != nil {
		return err
	}
	return s.playthroughChanged(ctx, tx, userID, p.EntryID)
}
