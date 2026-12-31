package store

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/mechie/butaca/internal/titles"
)

// PeopleChoices is what a field that names people offers: everyone, the
// aliases with whom each names, and for each role the names and aliases
// used most in the latest records.
type PeopleChoices struct {
	Names   []string
	Aliases []Alias
	Usual   map[string][]string // "with", "recommended", "played"
}

type Alias struct {
	Alias  string
	People []string
}

// The roles a field can name people in, each with its latest records:
// a pass and who it was with, an entry and who recommended it, a play
// and who else played.
var usualQueries = map[string]string{
	"with": `SELECT pp.pass_id, pp.person_id FROM pass_people pp
		JOIN (SELECT id FROM v_passes vp WHERE user_id = ? AND EXISTS (SELECT 1 FROM pass_people x WHERE x.pass_id = vp.id)
			ORDER BY coalesce(finished, started, substr(created_at, 1, 10)) DESC, id DESC LIMIT ?) r ON r.id = pp.pass_id`,
	"recommended": `SELECT r.entry_id, r.person_id FROM recommendations r
		JOIN (SELECT r2.entry_id FROM recommendations r2 JOIN library_entries e ON e.id = r2.entry_id AND e.deleted_at IS NULL
			WHERE e.user_id = ? AND r2.deleted_at IS NULL AND r2.person_id IS NOT NULL
			GROUP BY r2.entry_id ORDER BY max(coalesce(r2.date, substr(r2.created_at, 1, 10))) DESC, r2.entry_id DESC LIMIT ?) l
			ON l.entry_id = r.entry_id
		WHERE r.deleted_at IS NULL AND r.person_id IS NOT NULL`,
	"played": `SELECT pp.play_id, pp.person_id FROM play_players pp
		JOIN (SELECT pl.id FROM plays pl JOIN library_entries e ON e.id = pl.entry_id AND e.deleted_at IS NULL
			WHERE e.user_id = ? AND pl.deleted_at IS NULL AND EXISTS (SELECT 1 FROM play_players x WHERE x.play_id = pl.id AND x.is_self = 0)
			ORDER BY coalesce(pl.date, substr(pl.created_at, 1, 10)) DESC, pl.id DESC LIMIT ?) l ON l.id = pp.play_id
		WHERE pp.is_self = 0`,
}

const usualRecords, usualMax = 100, 6

// PeopleChoices returns the user's live people, their aliases and the
// usual picks for each role.
func (s *Store) PeopleChoices(ctx context.Context, userID int64) (PeopleChoices, error) {
	type person struct {
		id   int64
		name string
	}
	people, err := queryList(ctx, s.q(ctx), func(r scanner) (person, error) {
		var p person
		return p, r.Scan(&p.id, &p.name)
	}, `SELECT id, name FROM people WHERE user_id = ? AND deleted_at IS NULL ORDER BY name COLLATE NOCASE, id`, userID)
	if err != nil {
		return PeopleChoices{}, err
	}
	names := make(map[int64]string, len(people))
	c := PeopleChoices{Usual: map[string][]string{}}
	for _, p := range people {
		names[p.id] = p.name
		c.Names = append(c.Names, p.name)
	}

	type aliasRow struct {
		alias string
		id    int64
	}
	rows, err := queryList(ctx, s.q(ctx), func(r scanner) (aliasRow, error) {
		var a aliasRow
		return a, r.Scan(&a.alias, &a.id)
	}, `SELECT a.alias, a.person_id FROM person_aliases a JOIN people p ON p.id = a.person_id AND p.deleted_at IS NULL
		WHERE a.user_id = ? ORDER BY a.alias COLLATE NOCASE, p.name COLLATE NOCASE, a.person_id`, userID)
	if err != nil {
		return PeopleChoices{}, err
	}
	var groups []group
	at := map[string]int{} // titles.Caseless: where the alias is
	for _, r := range rows {
		k := titles.Caseless(r.alias)
		if n, ok := at[k]; ok {
			if !slices.Contains(groups[n].ids, r.id) {
				c.Aliases[n].People = append(c.Aliases[n].People, names[r.id])
				groups[n].ids = append(groups[n].ids, r.id)
			}
			continue
		}
		at[k] = len(groups)
		c.Aliases = append(c.Aliases, Alias{Alias: r.alias, People: []string{names[r.id]}})
		groups = append(groups, group{alias: r.alias, ids: []int64{r.id}})
	}

	for role, q := range usualQueries {
		type pair struct{ record, person int64 }
		pairs, err := queryList(ctx, s.q(ctx), func(r scanner) (pair, error) {
			var p pair
			return p, r.Scan(&p.record, &p.person)
		}, q, userID, usualRecords)
		if err != nil {
			return PeopleChoices{}, err
		}
		records := map[int64][]int64{}
		for _, p := range pairs {
			if _, live := names[p.person]; live {
				records[p.record] = append(records[p.record], p.person)
			}
		}
		c.Usual[role] = usual(slices.Collect(maps.Values(records)), groups, names)
	}
	return c, nil
}

// group is an alias by the IDs of the people it names.
type group struct {
	alias string
	ids   []int64
}

// usual picks the names and aliases used most in records (each a set of
// people): an alias for several people counts the records with all of
// them, and once it's picked, its people no longer count on their own in
// those records. A group that came together only once isn't a habit yet.
func usual(records [][]int64, groups []group, names map[int64]string) []string {
	type pick struct {
		label string
		n     int
	}
	var picks []pick
	covered := make([]map[int64]bool, len(records))
	seen := map[string]bool{} // the same people under another alias
	for _, g := range groups {
		key := fmt.Sprint(slices.Sorted(slices.Values(g.ids)))
		if len(g.ids) < 2 || seen[key] {
			continue
		}
		var hits []int
		for i, r := range records {
			if !slices.ContainsFunc(g.ids, func(id int64) bool { return !slices.Contains(r, id) }) {
				hits = append(hits, i)
			}
		}
		if len(hits) < 2 {
			continue
		}
		seen[key] = true
		picks = append(picks, pick{g.alias, len(hits)})
		for _, i := range hits {
			if covered[i] == nil {
				covered[i] = map[int64]bool{}
			}
			for _, id := range g.ids {
				covered[i][id] = true
			}
		}
	}
	counts := map[int64]int{}
	for i, r := range records {
		for _, id := range r {
			if !covered[i][id] {
				counts[id]++
			}
		}
	}
	for id, n := range counts {
		picks = append(picks, pick{names[id], n})
	}
	slices.SortFunc(picks, func(a, b pick) int {
		return cmp.Or(b.n-a.n, cmp.Compare(strings.ToLower(a.label), strings.ToLower(b.label)))
	})
	out := make([]string, 0, min(len(picks), usualMax))
	for _, p := range picks[:min(len(picks), usualMax)] {
		out = append(out, p.label)
	}
	return out
}
