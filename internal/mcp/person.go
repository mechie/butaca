package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/kit/mcp"
)

func (l *Library) person(ctx context.Context, raw json.RawMessage) (string, error) {
	var a struct {
		Name string `json:"name"`
		Type string `json:"type"`
		Year int    `json:"year"`
	}
	if err := mcp.DecodeArgs(raw, &a); err != nil {
		return "", err
	}
	name := strings.TrimSpace(a.Name)
	if name == "" {
		return "", errors.New("name is required")
	}
	if err := checkEnum("type", a.Type, workTypes); err != nil {
		return "", err
	}
	names, err := scan[struct{ ID, Name string }](ctx, l.DB, `SELECT id, name FROM people WHERE user_id = ?1 AND deleted_at IS NULL
		UNION ALL SELECT person_id, alias FROM person_aliases WHERE user_id = ?1`, l.User.ID)
	if err != nil {
		return "", err
	}
	var called []string // the IDs of who has the name itself, as a person or an alias
	for _, n := range names {
		if store.SameName(n.Name, name) {
			called = append(called, n.ID)
		}
	}
	// Closest first: "Marti" is who has "Martí" as an alias, not Martina.
	// Part of a group's alias counts only when no name has it: "Morgan" is
	// Morgan Reed, not everyone in "Morgan's crew".
	var people []person
	exact := true
	for i, by := range []struct{ named, arg string }{
		{`id IN (SELECT value FROM json_each(?2))`, "[" + strings.Join(called, ",") + "]"},
		{`(same_title(name, ?2) OR id IN (SELECT person_id FROM person_aliases WHERE user_id = ?1 AND same_title(alias, ?2)))`, name},
		{`holds_phrase(name, ?2)`, name},
		{`id IN (SELECT person_id FROM person_aliases WHERE user_id = ?1 AND holds_phrase(alias, ?2))`, name},
	} {
		if people, err = scan[person](ctx, l.DB, `SELECT id, name, notes FROM people
			WHERE user_id = ?1 AND deleted_at IS NULL AND `+by.named+`
			ORDER BY name COLLATE NOCASE, id`, l.User.ID, by.arg); err != nil {
			return "", err
		}
		if len(people) > 0 {
			exact = i == 0
			break
		}
	}
	if len(people) == 0 {
		known, err := column(ctx, l.DB, `SELECT name FROM people WHERE user_id = ? AND deleted_at IS NULL
			ORDER BY name COLLATE NOCASE, id LIMIT 101`, l.User.ID)
		if err != nil {
			return "", err
		}
		if len(known) == 0 {
			return "", errors.New("no people recorded")
		}
		msg := "no person matches " + strconv.Quote(name) + "; known people: " + strings.Join(known[:min(len(known), 100)], ", ")
		if len(known) > 100 {
			msg += ", …"
		}
		return "", errors.New(msg)
	}
	const maxPeople = 5
	var b strings.Builder
	if !exact {
		b.WriteString("Nobody is called exactly that; the closest:\n\n")
	}
	if len(people) > maxPeople {
		fmt.Fprintf(&b, "%d people match; showing the first %d. Use a full name.\n\n", len(people), maxPeople)
		people = people[:maxPeople]
	}
	for i, p := range people {
		if i > 0 {
			b.WriteString("\n")
		}
		if err := l.writePerson(ctx, &b, p, a.Type, a.Year); err != nil {
			return "", err
		}
	}
	return b.String(), nil
}

type person struct{ ID, Name, Notes string }

func (l *Library) writePerson(ctx context.Context, b *strings.Builder, p person, typ string, year int) error {
	id := p.ID
	aliases, err := column(ctx, l.DB, `SELECT alias FROM person_aliases WHERE user_id = ? AND person_id = ? ORDER BY alias`, l.User.ID, id)
	if err != nil {
		return err
	}
	fmt.Fprintf(b, "%s (person %s)\n", db.CellText(p.Name), l.shown(id))
	if len(aliases) > 0 {
		fmt.Fprintf(b, "aliases: %s\n", db.CellText(strings.Join(aliases, ", ")))
	}
	if p.Notes != "" {
		fmt.Fprintf(b, "notes: %s\n", db.CellText(cut(p.Notes, maxNotes)))
	}

	recs, err := scan[struct{ EntryID, Title, Type, Status, Ongoing, Score string }](ctx, l.DB, `
		SELECT l.entry_id, `+l.title()+` AS title, l.type, l.status, l.ongoing, l.score
		FROM v_library l
		WHERE l.user_id = ?1 AND (?2 = '' OR l.type = ?2) AND l.entry_id IN (
		  SELECT r.entry_id FROM recommendations r WHERE r.person_id = ?3 AND r.deleted_at IS NULL)
		ORDER BY l.score DESC NULLS LAST, `+l.title()+` COLLATE NOCASE, l.entry_id`, l.User.ID, typ, id)
	if err != nil {
		return err
	}
	sum, n := 0.0, 0
	out := make([][]string, len(recs))
	for i, r := range recs {
		if s, err := strconv.ParseFloat(r.Score, 64); err == nil {
			sum += s
			n++
		}
		out[i] = []string{l.shown(r.EntryID), r.Title, r.Type, status(r.Status, r.Ongoing), r.Score}
	}
	fmt.Fprintf(b, "recommended: %d", len(recs))
	if n > 0 {
		fmt.Fprintf(b, ", average score %.1f of %d scored", sum/float64(n), n)
	}
	b.WriteString("\n")
	if len(out) > 0 {
		table(b, []string{"entry", "title", "type", "status", "score"}, out)
	}

	// Years come from the shared passes only: v_entry_years rows carry
	// the pass that put the entry in the year.
	shared, err := scan[struct{ EntryID, Title, Type, Score, Years string }](ctx, l.DB, `
		WITH yrs AS (
		  SELECT y.entry_id, group_concat(y.year, ', ') AS years, max(y.year) AS last
		  FROM (SELECT DISTINCT y.entry_id, y.year FROM v_entry_years y
		        JOIN pass_people pp ON pp.pass_id = y.pass_id
		        WHERE y.user_id = ?1 AND pp.person_id = ?3 ORDER BY y.entry_id, y.year) y
		  GROUP BY y.entry_id)
		SELECT l.entry_id, `+l.title()+` AS title, l.type, l.score, yrs.years
		FROM v_library l LEFT JOIN yrs ON yrs.entry_id = l.entry_id
		WHERE l.user_id = ?1 AND (?2 = '' OR l.type = ?2)
		  AND EXISTS (SELECT 1 FROM v_passes p JOIN pass_people pp ON pp.pass_id = p.id
		              WHERE p.entry_id = l.entry_id AND pp.person_id = ?3)
		  AND (?4 = 0 OR EXISTS (SELECT 1 FROM v_entry_years y JOIN pass_people pp ON pp.pass_id = y.pass_id
		              WHERE y.user_id = ?1 AND y.entry_id = l.entry_id AND pp.person_id = ?3 AND y.year = ?4))
		ORDER BY yrs.last DESC NULLS LAST, `+l.title()+` COLLATE NOCASE, l.entry_id`, l.User.ID, typ, id, year)
	if err != nil {
		return err
	}
	if year != 0 {
		fmt.Fprintf(b, "with them in %d: %d\n", year, len(shared))
	} else {
		fmt.Fprintf(b, "with them: %d\n", len(shared))
	}
	if len(shared) > 0 {
		out := make([][]string, len(shared))
		for i, r := range shared {
			out[i] = []string{l.shown(r.EntryID), r.Title, r.Type, r.Score, r.Years}
		}
		table(b, []string{"entry", "title", "type", "score", "years"}, out)
	}

	plays, err := scan[struct{ Count, Won string }](ctx, l.DB, `
		SELECT count(*) AS count, sum(pp.is_winner) AS won FROM play_players pp
		JOIN plays pl ON pl.id = pp.play_id AND pl.deleted_at IS NULL
		JOIN library_entries e ON e.id = pl.entry_id AND e.deleted_at IS NULL
		WHERE pp.person_id = ?1 AND e.user_id = ?2 AND (?3 = 0 OR pl.year = ?3)`, id, l.User.ID, year)
	if err != nil {
		return err
	}
	if p := plays[0]; p.Count != "0" {
		fmt.Fprintf(b, "board game plays together: %s (they won %s)\n", p.Count, p.Won)
	}
	return nil
}
