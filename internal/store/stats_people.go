package store

import (
	"cmp"
	"context"
	"math"
	"slices"
)

// Companion is a person the user consumed things with: Times counts
// passes (a show's season is one) and board game plays with them.
type Companion struct {
	PersonID int64
	Name     string
	Times    int
	ByType   []TypeCount // Times per type, most first
}

// Companions are the people the user consumed things with, most often
// first.
type Companions struct {
	Types  []TypeCount // types with any companion, in WorkTypes order; Count is people
	All    int         // people across every type
	People []Companion
}

// Companions returns who the user consumed things with: of type typ
// ("" = any), touched in year (0 = ever), at most limit people. Board
// game co-players count, for plays the user was at.
func (s *Store) Companions(ctx context.Context, userID int64, typ string, year, limit int) (Companions, error) {
	passYear, playYear := "", ""
	args := []any{userID}
	if year != 0 {
		passYear = ` AND EXISTS (SELECT 1 FROM v_entry_years y WHERE y.user_id = ? AND y.pass_id = p.id AND y.year = ?)`
		args = append(args, userID, year)
	}
	args = append(args, userID)
	if year != 0 {
		playYear = ` AND pl.year = ?`
		args = append(args, year)
	}
	args = append(args, userID)
	type row struct {
		Companion
		typ string
	}
	rows, err := queryList(ctx, s.q(ctx), func(r scanner) (row, error) {
		var x row
		return x, r.Scan(&x.PersonID, &x.Name, &x.typ, &x.Times)
	}, `WITH t AS (
		SELECT pp.person_id, w.type
		FROM v_passes p JOIN works w ON w.id = p.work_id JOIN pass_people pp ON pp.pass_id = p.id
		WHERE p.user_id = ?`+passYear+`
		UNION ALL
		SELECT ppl.person_id, w.type
		FROM library_entries e
		CROSS JOIN plays pl ON pl.entry_id = e.id
		JOIN works w ON w.id = e.work_id
		JOIN play_players ppl ON ppl.play_id = pl.id AND ppl.is_self = 0
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND pl.deleted_at IS NULL
		  AND EXISTS (SELECT 1 FROM play_players me WHERE me.play_id = pl.id AND me.is_self = 1)`+playYear+`
	)
	SELECT pe.id, pe.name, t.type, count(*)
	FROM t JOIN people pe ON pe.id = t.person_id
	WHERE pe.user_id = ? AND pe.deleted_at IS NULL
	GROUP BY pe.id, t.type`, args...)
	if err != nil {
		return Companions{}, err
	}
	var out Companions
	perType := map[string]int{}
	everyone := map[int64]bool{}
	times := map[int64]*Companion{}
	var people []*Companion
	for _, r := range rows {
		perType[r.typ]++ // a row per person and type
		everyone[r.PersonID] = true
		if typ != "" && r.typ != typ {
			continue
		}
		c := times[r.PersonID]
		if c == nil {
			c = &Companion{PersonID: r.PersonID, Name: r.Name}
			times[r.PersonID] = c
			people = append(people, c)
		}
		c.Times += r.Times
		c.ByType = append(c.ByType, TypeCount{Type: r.typ, Count: r.Times})
	}
	for _, t := range WorkTypes {
		if n := perType[t]; n > 0 {
			out.Types = append(out.Types, TypeCount{Type: t, Count: n})
		}
	}
	out.All = len(everyone)
	slices.SortFunc(people, func(a, b *Companion) int {
		return cmp.Or(cmp.Compare(b.Times, a.Times), cmp.Compare(a.Name, b.Name), cmp.Compare(a.PersonID, b.PersonID))
	})
	for i, c := range people {
		slices.SortFunc(c.ByType, func(a, b TypeCount) int {
			return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(slices.Index(WorkTypes, a.Type), slices.Index(WorkTypes, b.Type)))
		})
		if limit > 0 && i == limit {
			break
		}
		out.People = append(out.People, *c)
	}
	return out, nil
}

// Recommender is one person's record as a recommender. PersonID 0
// gathers recommendations that name no person ("a podcast episode").
// Recommendations are per entry, so a show counts once.
type Recommender struct {
	PersonID    int64
	Name        string
	Recommended int // entries
	Consumed    int // of those, with a pass or a play
	Scored      int // of those, with a score
	ScoreSum    float64
}

// Average is the mean score of the scored entries they recommended, to
// one decimal.
func (r Recommender) Average() float64 {
	if r.Scored == 0 {
		return 0
	}
	return math.Round(10*r.ScoreSum/float64(r.Scored)) / 10
}

// Recommenders returns everyone who recommended something, most
// recommendations first; other sources last.
func (s *Store) Recommenders(ctx context.Context, userID int64) ([]Recommender, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (Recommender, error) {
		var x Recommender
		return x, r.Scan(&x.PersonID, &x.Name, &x.Recommended, &x.Consumed, &x.Scored, &x.ScoreSum)
	}, `WITH rec AS (
		SELECT DISTINCT r.person_id, r.entry_id
		FROM recommendations r
		JOIN library_entries e ON e.id = r.entry_id AND e.deleted_at IS NULL
		LEFT JOIN people pe ON pe.id = r.person_id
		WHERE e.user_id = ? AND r.deleted_at IS NULL AND (r.person_id IS NULL OR pe.deleted_at IS NULL)
	)
	SELECT coalesce(rec.person_id, 0), coalesce((SELECT name FROM people WHERE id = rec.person_id), '') AS name,
		count(*),
		sum(EXISTS (SELECT 1 FROM v_passes p WHERE p.entry_id = rec.entry_id)
		    OR EXISTS (SELECT 1 FROM plays pl WHERE pl.entry_id = rec.entry_id AND pl.deleted_at IS NULL)),
		count(cs.score), coalesce(sum(cs.score), 0)
	FROM rec LEFT JOIN v_current_score cs ON cs.entry_id = rec.entry_id
	GROUP BY rec.person_id
	ORDER BY rec.person_id IS NULL, count(*) DESC, name COLLATE NOCASE, rec.person_id`, userID)
}

type PersonRef struct {
	ID   int64
	Name string
}

// NewPeople returns the people who first appear in year: as a companion
// on a pass touching it, a player in a play, or a dated recommendation.
func (s *Store) NewPeople(ctx context.Context, userID int64, year int) ([]PersonRef, error) {
	return queryList(ctx, s.q(ctx), func(r scanner) (PersonRef, error) {
		var p PersonRef
		return p, r.Scan(&p.ID, &p.Name)
	}, `WITH f AS (
		SELECT pp.person_id, y.year FROM pass_people pp JOIN v_entry_years y ON y.pass_id = pp.pass_id
		WHERE y.user_id = ?1
		UNION ALL
		SELECT ppl.person_id, pl.year FROM library_entries e
		CROSS JOIN plays pl ON pl.entry_id = e.id AND pl.deleted_at IS NULL
		JOIN play_players ppl ON ppl.play_id = pl.id
		WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND ppl.person_id IS NOT NULL
		UNION ALL
		SELECT r.person_id, CAST(substr(r.date, 1, 4) AS INTEGER) FROM library_entries e
		CROSS JOIN recommendations r ON r.entry_id = e.id
		WHERE e.user_id = ?1 AND e.deleted_at IS NULL
		  AND r.deleted_at IS NULL AND r.person_id IS NOT NULL AND r.date IS NOT NULL
	)
	SELECT pe.id, pe.name FROM people pe JOIN f ON f.person_id = pe.id
	WHERE pe.user_id = ?1 AND pe.deleted_at IS NULL AND f.year IS NOT NULL
	GROUP BY pe.id HAVING min(f.year) = ?2
	ORDER BY pe.name COLLATE NOCASE, pe.id`, userID, year)
}
