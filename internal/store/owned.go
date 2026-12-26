package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
)

// Where the user owns a game comes from three places (v_owned): a store's
// own list of what they own, the services of their
// playthroughs, and what they say by hand (entry_owned), which can also
// take back what a playthrough says, or a list nothing reads again. Only the last is stored, so changing
// or deleting a playthrough changes what it said.

// ServicePhysical is a disc or cartridge, the one service that says its
// console.
const ServicePhysical = "physical"

// Owned is a service the user has a game on, and what says so.
type Owned struct {
	Service  string
	Platform string // a physical copy's console, "" if not known
	Said     bool   // the user said Platform; else a playthrough does
	// Platforms are all the consoles there are physical copies for, those
	// of playthroughs too.
	Platforms []string
	Synced    bool // the store says so, and only it can say otherwise
	Listed    bool // a list of the store's that isn't read again says so (a file's), and the user can say otherwise
	Played    bool // a playthrough is on it
	ByHand    bool // the user said so
}

// Says says whether the user has said the console is this one, "" to say
// none: a playthrough's isn't theirs to clear, and one they name stays
// when a later playthrough is on another.
func (o Owned) Says(console string) bool {
	if console == "" {
		return !o.Said
	}
	return o.Said && o.Platform == console
}

// Stores names the services of what's owned.
func Stores(owned []Owned) []string {
	var out []string
	for _, o := range owned {
		out = append(out, o.Service)
	}
	return out
}

// OwnedOn is where the user owns an entry, in the order of Services.
func (s *Store) OwnedOn(ctx context.Context, userID, entryID int64) ([]Owned, error) {
	m, err := s.OwnedOf(ctx, userID, []int64{entryID})
	return m[entryID], err
}

// OwnedOf is where the user owns each of the entries owned anywhere, in
// the order of Services.
func (s *Store) OwnedOf(ctx context.Context, userID int64, entries []int64) (map[int64][]Owned, error) {
	type row struct {
		entry                  int64
		service, via, platform string
		read                   bool // its store's list is read again
	}
	ids, err := json.Marshal(entries)
	if err != nil {
		return nil, err
	}
	rows, err := queryList(ctx, s.q(ctx), func(r scanner) (row, error) {
		var x row
		return x, r.Scan(&x.entry, &x.service, &x.via, &x.platform, &x.read)
	}, `SELECT DISTINCT entry_id, service, via, coalesce(platform, ''),
			service = '`+ServiceSteam+`' OR service IN (SELECT a.service FROM store_accounts a WHERE a.user_id = ?1 AND a.secret IS NOT NULL)
		FROM v_owned
		WHERE user_id = ?1 AND entry_id IN (SELECT value FROM json_each(?2)) ORDER BY entry_id, via, 4`, userID, string(ids))
	if err != nil {
		return nil, err
	}
	out := map[int64][]Owned{}
	for _, x := range rows {
		list := out[x.entry]
		i := slices.IndexFunc(list, func(o Owned) bool { return o.Service == x.service })
		if i < 0 {
			i, list = len(list), append(list, Owned{Service: x.service})
		}
		o := &list[i]
		if x.platform != "" && !slices.Contains(o.Platforms, x.platform) {
			o.Platforms = append(o.Platforms, x.platform)
		}
		switch x.via {
		case "hand": // first of an entry's rows
			o.ByHand, o.Platform, o.Said = true, x.platform, x.platform != ""
		case "pass":
			o.Played = true
			if o.Platform == "" {
				o.Platform = x.platform
			}
		default:
			o.Synced, o.Listed = x.read, !x.read
		}
		out[x.entry] = list
	}
	for _, list := range out {
		slices.SortFunc(list, func(a, b Owned) int { return slices.Index(Services, a.Service) - slices.Index(Services, b.Service) })
	}
	return out, nil
}

// OwnedServices are the services the user owns a game on, in the order of
// Services.
func (s *Store) OwnedServices(ctx context.Context, userID int64) ([]string, error) {
	used, err := queryList(ctx, s.q(ctx), scanOne[string], `SELECT DISTINCT service FROM v_owned WHERE user_id = ?`, userID)
	return slices.DeleteFunc(slices.Clone(Services), func(v string) bool { return !slices.Contains(used, v) }), err
}

// OwnedEdit is a change to where the user owns a game: the services to
// add and those to take away, others staying as they are. Platform, unless
// nil, is the physical copy's console.
type OwnedEdit struct {
	Add, Remove []string
	Platform    *string
}

// SetOwned changes where the user owns a game. A service its store syncs
// can't be taken away.
func (s *Store) SetOwned(ctx context.Context, userID, entryID int64, edit OwnedEdit) error {
	for _, v := range slices.Concat(edit.Add, edit.Remove) {
		if !slices.Contains(Services, v) {
			return invalid("store", "error.service")
		}
	}
	return withTx(ctx, s.DB, func(ctx context.Context, tx *sql.Tx) error {
		_, typ, err := entryWork(ctx, tx, userID, entryID)
		if err != nil {
			return err
		}
		if typ != "game" {
			return invalid("store", "error.owned_type")
		}
		have, err := s.OwnedOn(ctx, userID, entryID)
		if err != nil {
			return err
		}
		of := func(service string) (Owned, bool) {
			i := slices.IndexFunc(have, func(o Owned) bool { return o.Service == service })
			if i < 0 {
				return Owned{}, false
			}
			return have[i], true
		}
		console := ""
		if edit.Platform != nil {
			console = strings.TrimSpace(*edit.Platform)
		}
		for _, v := range Services {
			o, owned := of(v)
			platform := ""
			if v == ServicePhysical {
				platform = console
			}
			switch {
			case slices.Contains(edit.Add, v) && !owned:
				if err := addOwned(ctx, tx, entryID, v, platform); err != nil {
					return err
				}
			case !slices.Contains(edit.Add, v) && slices.Contains(edit.Remove, v) && owned && !o.Synced:
				say := ""
				if o.Played || o.Listed {
					say = "not_owned"
				}
				if err := sayOwned(ctx, tx, entryID, v, say, ""); err != nil {
					return err
				}
			}
		}
		if edit.Platform == nil {
			return nil
		}
		if have, err = s.OwnedOn(ctx, userID, entryID); err != nil {
			return err
		}
		if o, ok := of(ServicePhysical); ok && !o.Says(console) {
			return sayOwned(ctx, tx, entryID, ServicePhysical, "owned", console)
		}
		return nil
	})
}

// sayOwned makes what the user says of an entry on a service state, or
// nothing (""). A row is replaced rather than updated: an entry's history
// undoes link rows as they come and go.
func sayOwned(ctx context.Context, tx *sql.Tx, entryID int64, service, state, platform string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM entry_owned WHERE entry_id = ? AND service = ?`, entryID, service); err != nil || state == "" {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO entry_owned (entry_id, service, state, platform) VALUES (?, ?, ?, ?)`,
		entryID, service, state, nullString(platform))
	return err
}

// addOwned makes an entry owned on a service, a physical copy on the
// platform if it's known. Taking back that it isn't is
// enough where a playthrough or a store's list says so.
func addOwned(ctx context.Context, tx *sql.Tx, entryID int64, service, platform string) error {
	if err := playedOn(ctx, tx, entryID, service); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO entry_owned (entry_id, service, state, platform) SELECT ?1, ?2, 'owned', ?3
		WHERE NOT EXISTS (SELECT 1 FROM v_owned WHERE entry_id = ?1 AND service = ?2)`, entryID, service, nullString(platform))
	return err
}

// playedOn takes back that an entry isn't owned on the service of a
// playthrough just put there: playing it there again says it is.
func playedOn(ctx context.Context, tx *sql.Tx, entryID int64, service string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM entry_owned WHERE entry_id = ? AND service = ? AND state = 'not_owned'`, entryID, service)
	return err
}
