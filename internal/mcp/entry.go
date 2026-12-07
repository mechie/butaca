package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/mechie/butaca/internal/db"
)

func (l *Library) entry(ctx context.Context, raw json.RawMessage) (string, error) {
	var a struct {
		ID    json.RawMessage `json:"id"`
		Title string          `json:"title"`
	}
	if err := decodeArgs(raw, &a); err != nil {
		return "", err
	}
	var entryID int64
	if len(a.ID) > 0 && string(a.ID) != "null" {
		var err error
		if entryID, err = l.idArg(a.ID); err != nil {
			return "", err
		}
	}
	type row struct {
		EntryID, Title, Type, ReleaseYear, OriginalTitle, Status, Ongoing, Score string
		PassCount, SeasonsTotal, SeasonsDone, InBacklog, Notes, Tags, WorkID     string
		Added, CanonicalTitle                                                    string
	}
	cols := `l.entry_id, ` + l.title() + ` AS title, l.type, l.release_year, l.original_title, l.status, l.ongoing, l.score,
		l.pass_count, l.seasons_total, l.seasons_done, l.in_backlog, l.notes, l.tags, l.work_id,
		substr(l.added_at, 1, 10) AS added, l.title AS canonical_title`
	var rows []row
	var err error
	switch t := strings.TrimSpace(a.Title); {
	case entryID != 0:
		rows, err = scan[row](ctx, l.DB, `SELECT `+cols+` FROM v_library l WHERE l.user_id = ? AND l.entry_id = ?`, l.User.ID, entryID)
	case t != "":
		rows, err = scan[row](ctx, l.DB, `SELECT `+cols+` FROM v_library l WHERE l.user_id = ?
			AND (l.title = ? COLLATE NOCASE OR EXISTS (SELECT 1 FROM json_each(l.titles) WHERE value = ? COLLATE NOCASE))
			ORDER BY l.entry_id LIMIT 21`, l.User.ID, t, t)
		if err == nil && len(rows) == 0 {
			rows, err = scan[row](ctx, l.DB, `SELECT `+cols+` FROM v_library l WHERE l.user_id = ?
				AND `+titleLike+`
				ORDER BY `+l.title()+` COLLATE NOCASE, l.entry_id LIMIT 21`, l.User.ID, likePattern(t), likePattern(t), likePattern(t))
		}
	default:
		return "", errors.New("give id or title")
	}
	if err != nil {
		return "", err
	}
	switch {
	case len(rows) == 0:
		return "", errors.New("no such entry; try search_library")
	case len(rows) > 1:
		var b strings.Builder
		b.WriteString("Several entries match; call entry again with an id.\n")
		out := make([][]string, 0, len(rows))
		for _, r := range rows[:min(len(rows), 20)] {
			out = append(out, []string{l.shown(r.EntryID), r.Title, r.Type, r.ReleaseYear})
		}
		table(&b, []string{"entry", "title", "type", "released"}, out)
		if len(rows) > 20 {
			b.WriteString("More match; use a longer title.\n")
		}
		return b.String(), nil
	}
	e := rows[0]
	id := e.EntryID
	var b strings.Builder
	fmt.Fprintf(&b, "%s (%s", db.CellText(e.Title), e.Type)
	if e.ReleaseYear != "" {
		fmt.Fprintf(&b, ", %s", e.ReleaseYear)
	}
	fmt.Fprintf(&b, "), entry %s\n", l.shown(id))
	line := func(k, v string) {
		if v != "" {
			fmt.Fprintf(&b, "%s: %s\n", k, db.CellText(v))
		}
	}
	if e.CanonicalTitle != e.Title {
		line("title in English", e.CanonicalTitle) // the canonical one, when another is shown
	}
	line("original title", e.OriginalTitle)
	line("status", status(e.Status, e.Ongoing))
	line("score", e.Score)
	line("passes", e.PassCount)
	if e.SeasonsTotal != "" && e.SeasonsTotal != "0" {
		line("seasons done", e.SeasonsDone+" of "+e.SeasonsTotal)
	}
	if e.InBacklog == "1" {
		line("in backlog", "yes")
	}
	line("added", e.Added)
	line("tags", e.Tags)
	line("notes", cut(e.Notes, maxNotes))

	recs, err := scan[struct{ Name, Date, Note string }](ctx, l.DB, `
		SELECT coalesce(pe.name, r.free_text, '?') AS name, r.date, r.note
		FROM recommendations r LEFT JOIN people pe ON pe.id = r.person_id AND pe.deleted_at IS NULL
		WHERE r.entry_id = ? AND r.deleted_at IS NULL ORDER BY r.id`, id)
	if err != nil {
		return "", err
	}
	var parts []string
	for _, r := range recs {
		s := r.Name
		var extra []string
		for _, x := range []string{r.Date, r.Note} {
			if x != "" {
				extra = append(extra, x)
			}
		}
		if len(extra) > 0 {
			s += " (" + strings.Join(extra, "; ") + ")"
		}
		parts = append(parts, s)
	}
	line("recommended by", strings.Join(parts, ", "))

	colls, err := column(ctx, l.DB, `
		SELECT c.name || ' (' || c.kind || ')'
		FROM collection_works cw JOIN collections c ON c.id = cw.collection_id
		WHERE cw.work_id = ? AND c.deleted_at IS NULL AND (c.user_id = ? OR c.user_id IS NULL)
		ORDER BY c.name, c.id`, e.WorkID, l.User.ID)
	if err != nil {
		return "", err
	}
	line("collections", strings.Join(colls, ", "))

	acts, err := column(ctx, l.DB, `
		SELECT DISTINCT date FROM activity
		WHERE entry_id = ?1 AND deleted_at IS NULL AND (coalesce(note, '') <> '' OR year NOT IN (
			SELECT year FROM v_entry_years WHERE entry_id = ?1 AND via IN ('started', 'finished', 'play')))
		ORDER BY date`, id)
	if err != nil {
		return "", err
	}
	line("also counted in", strings.Join(acts, ", "))

	plays, err := scan[struct{ Count, First, Last string }](ctx, l.DB,
		`SELECT count(*) AS count, min(date) AS first, max(date) AS last FROM plays WHERE entry_id = ? AND deleted_at IS NULL`, id)
	if err != nil {
		return "", err
	}
	if p := plays[0]; p.Count != "0" {
		line("plays", p.Count+" ("+span(p.First, p.Last)+")")
	}

	type pass struct {
		ID, SortIndex, Status, Ongoing, IsRepeat, Started, Finished, Score string
		Companions, Format, Platform, Completion, Hours, Progress          string
		Details, Notes                                                     string
	}
	passes, err := scan[pass](ctx, l.DB, `
		SELECT p.id, s.sort_index, p.status, p.ongoing, p.is_repeat, p.started, p.finished, p.score,
		  (SELECT group_concat(name, ', ') FROM (SELECT pe.name FROM pass_people pp JOIN people pe ON pe.id = pp.person_id
		     WHERE pp.pass_id = p.id AND pe.deleted_at IS NULL ORDER BY pe.name, pe.id)) AS companions,
		  p.format, p.platform, p.completion, p.hours, p.progress, p.details, p.notes
		FROM v_passes p LEFT JOIN works s ON s.id = p.season_work_id
		WHERE p.entry_id = ?
		ORDER BY s.sort_index NULLS FIRST, coalesce(p.started, p.finished) NULLS LAST, p.id`, id)
	if err != nil {
		return "", err
	}
	if len(passes) > 0 {
		out := make([][]string, len(passes))
		for i, p := range passes {
			st := status(p.Status, p.Ongoing)
			if p.IsRepeat == "1" {
				st += " (repeat)"
			}
			var det []string
			for _, kv := range [][2]string{{"format", p.Format}, {"platform", p.Platform}, {"completion", p.Completion},
				{"hours", p.Hours}, {"progress", p.Progress}} {
				if kv[1] != "" {
					det = append(det, kv[0]+"="+kv[1])
				}
			}
			det = append(det, detailsText(p.Details)...)
			out[i] = []string{l.shown(p.ID), p.SortIndex, st, p.Started, p.Finished, p.Score, p.Companions,
				strings.Join(det, "; "), cut(p.Notes, maxNotes)}
		}
		b.WriteString("passes:\n")
		table(&b, []string{"pass", "season", "status", "started", "finished", "score", "with", "details", "notes"}, out)
	}
	return b.String(), nil
}

// detailsText flattens a pass's details JSON (city, venue, performers)
// into key=value pairs, keys sorted.
func detailsText(s string) []string {
	if s == "" {
		return nil
	}
	var m map[string]any
	if json.Unmarshal([]byte(s), &m) != nil {
		return []string{"details=" + s}
	}
	var out []string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		v := m[k]
		var text string
		switch v := v.(type) {
		case string:
			text = v
		default:
			j, _ := json.Marshal(v)
			text = string(j)
		}
		out = append(out, k+"="+text)
	}
	return out
}
