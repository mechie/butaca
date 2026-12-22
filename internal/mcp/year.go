package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/mechie/butaca/kit/mcp"
)

func (l *Library) yearSummary(ctx context.Context, raw json.RawMessage) (string, error) {
	var a struct {
		Year int    `json:"year"`
		Type string `json:"type"`
	}
	if err := mcp.DecodeArgs(raw, &a); err != nil {
		return "", err
	}
	if a.Year < 1000 || a.Year > 2999 {
		return "", errors.New("year must be between 1000 and 2999")
	}
	if err := checkEnum("type", a.Type, workTypes); err != nil {
		return "", err
	}
	// Ranks count only entries that are live and in the year, as on the
	// year page; position is per work type.
	type row struct {
		Type, Pos, EntryID, Title, Status, Ongoing, Score, Finished, Plays string
	}
	rows, err := scan[row](ctx, l.DB, `
		WITH y AS (SELECT DISTINCT entry_id FROM v_entry_years WHERE user_id = ?2 AND year = ?1),
		ranked AS (
		  SELECT r.entry_id, row_number() OVER (PARTITION BY l.type ORDER BY r.rank, r.entry_id) AS pos
		  FROM year_ranks r JOIN v_library l ON l.entry_id = r.entry_id
		  WHERE r.user_id = ?2 AND r.year = ?1 AND r.entry_id IN (SELECT entry_id FROM y))
		SELECT l.type, rk.pos, l.entry_id, `+l.title()+` AS title, l.status, l.ongoing, ys.score,
		  (SELECT max(p.finished) FROM v_passes p WHERE p.entry_id = l.entry_id AND p.finished_year = ?1) AS finished,
		  (SELECT count(*) FROM plays pl WHERE pl.entry_id = l.entry_id AND pl.deleted_at IS NULL AND pl.year = ?1) AS plays
		FROM v_library l LEFT JOIN ranked rk ON rk.entry_id = l.entry_id
		LEFT JOIN v_year_score ys ON ys.entry_id = l.entry_id AND ys.year = ?1
		WHERE l.user_id = ?2 AND l.entry_id IN (SELECT entry_id FROM y) AND (?3 = '' OR l.type = ?3)
		ORDER BY l.type, rk.pos NULLS LAST, ys.score DESC NULLS LAST, `+l.title()+` COLLATE NOCASE, l.entry_id`,
		a.Year, l.User.ID, a.Type)
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return fmt.Sprintf("Nothing recorded in %d.", a.Year), nil
	}
	type group struct {
		typ      string
		rows     [][]string
		statuses map[string]int
		sum      float64
		n        int
	}
	var groups []*group
	for _, r := range rows {
		if len(groups) == 0 || groups[len(groups)-1].typ != r.Type {
			groups = append(groups, &group{typ: r.Type, statuses: map[string]int{}})
		}
		g := groups[len(groups)-1]
		g.statuses[status(r.Status, "")]++
		if s, err := strconv.ParseFloat(r.Score, 64); err == nil {
			g.sum += s
			g.n++
		}
		when := r.Finished
		if r.Plays != "0" {
			when = r.Plays + " plays"
		}
		g.rows = append(g.rows, []string{r.Pos, l.shown(r.EntryID), r.Title, status(r.Status, r.Ongoing), r.Score, when})
	}
	watched, err := scan[struct{ Type, Minutes, Episodes string }](ctx, l.DB, `
		SELECT ew.type, sum(lw.minutes) AS minutes, sum(lw.aired_episodes) AS episodes
		FROM v_passes p JOIN works ew ON ew.id = p.work_id JOIN works lw ON lw.id = coalesce(p.season_work_id, p.work_id)
		WHERE p.user_id = ? AND p.status = 'done' AND p.finished_year = ? AND ew.type IN ('movie', 'show')
		AND (?3 = '' OR ew.type = ?3)
		GROUP BY ew.type HAVING count(lw.minutes) OR count(lw.aired_episodes) ORDER BY ew.type`, l.User.ID, a.Year, a.Type)
	if err != nil {
		return "", err
	}
	// Page counts are Hardcover's, read at query time, as Stats reads them
	// (store.Pages): only positive counts, and no audiobooks.
	read, err := scan[struct{ Pages, Counted, Books string }](ctx, l.DB, `
		SELECT sum(n) AS pages, count(n) AS counted, count(*) AS books FROM (
		  SELECT CASE WHEN CAST(w.metadata ->> '$.books[0].pages' AS INTEGER) > 0
		    THEN CAST(w.metadata ->> '$.books[0].pages' AS INTEGER) END AS n
		  FROM v_passes p JOIN works w ON w.id = p.work_id
		  WHERE p.user_id = ? AND p.status = 'done' AND p.finished_year = ? AND w.type = 'book' AND coalesce(p.format, '') NOT IN ('audio', 'audiobook')
		    AND ?3 IN ('', 'book'))
		HAVING count(n) > 0`, l.User.ID, a.Year, a.Type)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d: %d entries.\n", a.Year, len(rows))
	for _, w := range watched {
		var parts []string
		if w.Minutes != "" {
			parts = append(parts, w.Minutes+" minutes")
		}
		if w.Type == "show" && w.Episodes != "" {
			parts = append(parts, w.Episodes+" episodes")
		}
		if len(parts) > 0 {
			fmt.Fprintf(&b, "watched %s: %s (done passes of known length)\n", w.Type, strings.Join(parts, ", "))
		}
	}
	for _, r := range read {
		fmt.Fprintf(&b, "read book: %s pages (%s of %s done passes have a page count)\n", r.Pages, r.Counted, r.Books)
	}
	for _, g := range groups {
		fmt.Fprintf(&b, "%s: %d (", g.typ, len(g.rows))
		for i, st := range slices.Sorted(maps.Keys(g.statuses)) {
			if i > 0 {
				b.WriteString(", ")
			}
			fmt.Fprintf(&b, "%s %d", st, g.statuses[st])
		}
		b.WriteString(")")
		if g.n > 0 {
			fmt.Fprintf(&b, ", average score %.1f of %d scored", g.sum/float64(g.n), g.n)
		}
		b.WriteString("\n")
	}
	for _, g := range groups {
		fmt.Fprintf(&b, "\n%s:\n", g.typ)
		table(&b, []string{"rank", "entry", "title", "status", "score", "finished"}, g.rows)
	}
	return b.String(), nil
}
