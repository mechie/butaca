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
	"github.com/mechie/butaca/kit/mcp"
)

type entryRow struct {
	EntryID, Title, Type, ReleaseYear, OriginalTitle, Status, Ongoing, Score string
	PassCount, SeasonsTotal, SeasonsDone, InBacklog, Notes, Tags, WorkID     string
	Added, CanonicalTitle, Minutes, Episodes, Aired, Declined                string
}

func (l *Library) entry(ctx context.Context, raw json.RawMessage) (string, error) {
	var a struct {
		ID    json.RawMessage `json:"id"`
		Title string          `json:"title"`
	}
	if err := mcp.DecodeArgs(raw, &a); err != nil {
		return "", err
	}
	rows, exact, err := l.findEntry(ctx, a.ID, a.Title)
	if err != nil {
		return "", err
	}
	switch {
	case len(rows) == 0:
		return "", errors.New("no such entry; try search_library")
	case len(rows) > 1:
		return l.ambiguousEntries(rows), nil
	}
	e := rows[0]
	var b strings.Builder
	if !exact {
		// "Mother!" may have found "Mother", or "How I Met Your Mother".
		b.WriteString("No entry is titled exactly that; this is the closest. Check it's the one meant.\n")
	}
	writeEntryHeader(&b, l, e)
	for _, write := range []func(context.Context, *strings.Builder, entryRow) error{
		l.writeRecommendations, l.writeCollections, l.writeOwned, l.writeActivity, l.writePlays, l.writeSeasons, l.writePasses,
	} {
		if err := write(ctx, &b, e); err != nil {
			return "", err
		}
	}
	return b.String(), nil
}

// findEntry returns the user's entry with this id, or those with this
// title. When none is written so, exact is false, and they are those with
// the same title however it's typed (titles.Same), else those with it as
// part of theirs.
func (l *Library) findEntry(ctx context.Context, rawID json.RawMessage, title string) (rows []entryRow, exact bool, err error) {
	var entryID int64
	if len(rawID) > 0 && string(rawID) != "null" {
		if entryID, err = l.idArg(rawID); err != nil {
			return nil, false, err
		}
	}
	cols := `l.entry_id, ` + l.title() + ` AS title, l.type, l.release_year, l.original_title, l.status, l.ongoing, l.score,
		l.pass_count, l.seasons_total, l.seasons_done, l.in_backlog, l.notes, l.tags, l.work_id,
		substr(l.added_at, 1, 10) AS added, l.title AS canonical_title,
		(SELECT minutes FROM works w WHERE w.id = l.work_id) AS minutes,
		(SELECT episodes FROM works w WHERE w.id = l.work_id) AS episodes,
		(SELECT aired_episodes FROM works w WHERE w.id = l.work_id) AS aired,
		(SELECT score_declined FROM library_entries e WHERE e.id = l.entry_id) AS declined`
	switch t := strings.TrimSpace(title); {
	case entryID != 0:
		rows, err = scan[entryRow](ctx, l.DB, `SELECT `+cols+` FROM v_library l WHERE l.user_id = ? AND l.entry_id = ?`, l.User.ID, entryID)
		return rows, true, err
	case t != "":
		for i, same := range []string{
			`(l.title = ? COLLATE NOCASE OR l.original_title = ? COLLATE NOCASE
				OR EXISTS (SELECT 1 FROM json_each(l.titles) WHERE value = ? COLLATE NOCASE))`,
			titleHolds("same_title"),
		} {
			rows, err = scan[entryRow](ctx, l.DB, `SELECT `+cols+` FROM v_library l WHERE l.user_id = ?
				AND `+same+` ORDER BY l.entry_id LIMIT 21`, l.User.ID, t, t, t)
			if err != nil || len(rows) > 0 {
				return rows, i == 0, err
			}
		}
		rows, err = scan[entryRow](ctx, l.DB, `SELECT `+cols+` FROM v_library l WHERE l.user_id = ?
			AND `+titleHolds("holds_phrase")+`
			ORDER BY `+l.title()+` COLLATE NOCASE, l.entry_id LIMIT 21`, l.User.ID, t, t, t)
		return rows, false, err
	}
	return nil, false, errors.New("give id or title")
}

func (l *Library) ambiguousEntries(rows []entryRow) string {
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
	return b.String()
}

func writeField(b *strings.Builder, k, v string) {
	if v != "" {
		fmt.Fprintf(b, "%s: %s\n", k, db.CellText(v))
	}
}

func writeEntryHeader(b *strings.Builder, l *Library, e entryRow) {
	fmt.Fprintf(b, "%s (%s", db.CellText(e.Title), e.Type)
	if e.ReleaseYear != "" {
		fmt.Fprintf(b, ", %s", e.ReleaseYear)
	}
	fmt.Fprintf(b, "), entry %s\n", l.shown(e.EntryID))
	if e.CanonicalTitle != e.Title {
		writeField(b, "title in English", e.CanonicalTitle) // the canonical one, when another is shown
	}
	writeField(b, "original title", e.OriginalTitle)
	writeField(b, "status", status(e.Status, e.Ongoing))
	writeField(b, "episodes", episodesText(e.Episodes, e.Aired))
	if e.Minutes != "" {
		writeField(b, "minutes", e.Minutes+map[bool]string{true: " aired", false: ""}[e.Type == "show"])
	}
	if e.Score == "" && e.Type == "board_game" && e.Declined == "1" {
		e.Score = "no score"
	}
	writeField(b, "score", e.Score)
	writeField(b, "passes", e.PassCount)
	if e.SeasonsTotal != "" && e.SeasonsTotal != "0" {
		writeField(b, "seasons done", e.SeasonsDone+" of "+e.SeasonsTotal)
	}
	if e.InBacklog == "1" {
		writeField(b, "in backlog", "yes")
	}
	writeField(b, "added", e.Added)
	writeField(b, "tags", e.Tags)
	writeField(b, "notes", cut(e.Notes, maxNotes))
}

func (l *Library) writeRecommendations(ctx context.Context, b *strings.Builder, e entryRow) error {
	recs, err := scan[struct{ Name, Date, Note string }](ctx, l.DB, `
		SELECT coalesce(pe.name, r.free_text, '?') AS name, r.date, r.note
		FROM recommendations r LEFT JOIN people pe ON pe.id = r.person_id AND pe.deleted_at IS NULL
		WHERE r.entry_id = ? AND r.deleted_at IS NULL ORDER BY r.id`, e.EntryID)
	if err != nil {
		return err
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
	writeField(b, "recommended by", strings.Join(parts, ", "))
	return nil
}

func (l *Library) writeCollections(ctx context.Context, b *strings.Builder, e entryRow) error {
	colls, err := column(ctx, l.DB, `
		SELECT c.name || ' (' || c.kind || ')'
		FROM collection_works cw JOIN collections c ON c.id = cw.collection_id
		WHERE cw.work_id = ? AND c.deleted_at IS NULL AND (c.user_id = ? OR c.user_id IS NULL)
		ORDER BY c.name, c.id`, e.WorkID, l.User.ID)
	if err != nil {
		return err
	}
	writeField(b, "collections", strings.Join(colls, ", "))
	return nil
}

func (l *Library) writeOwned(ctx context.Context, b *strings.Builder, e entryRow) error {
	owned, err := l.ownedOn(ctx, []string{e.EntryID})
	writeField(b, "owned on", owned[e.EntryID])
	return err
}

func (l *Library) writeActivity(ctx context.Context, b *strings.Builder, e entryRow) error {
	acts, err := column(ctx, l.DB, `
		SELECT DISTINCT date FROM activity
		WHERE entry_id = ?1 AND deleted_at IS NULL AND (coalesce(note, '') <> '' OR year NOT IN (
			SELECT year FROM v_entry_years WHERE entry_id = ?1 AND via IN ('started', 'finished', 'play')))
		ORDER BY date`, e.EntryID)
	if err != nil {
		return err
	}
	writeField(b, "also counted in", strings.Join(acts, ", "))
	return nil
}

func (l *Library) writePlays(ctx context.Context, b *strings.Builder, e entryRow) error {
	plays, err := scan[struct{ Count, First, Last string }](ctx, l.DB,
		`SELECT count(*) AS count, min(date) AS first, max(date) AS last FROM plays WHERE entry_id = ? AND deleted_at IS NULL`, e.EntryID)
	if err != nil {
		return err
	}
	if p := plays[0]; p.Count != "0" {
		writeField(b, "plays", p.Count+" ("+span(p.First, p.Last)+")")
	}
	return nil
}

func (l *Library) writeSeasons(ctx context.Context, b *strings.Builder, e entryRow) error {
	if e.Type != "show" {
		return nil
	}
	seasons, err := scan[struct{ SortIndex, Title, Released, Episodes, Aired, Minutes string }](ctx, l.DB, `
		SELECT sort_index, title, release_date AS released, episodes, aired_episodes AS aired, minutes
		FROM works WHERE parent_id = ? AND deleted_at IS NULL ORDER BY sort_index, id`, e.WorkID)
	if err != nil || len(seasons) == 0 {
		return err
	}
	out := make([][]string, len(seasons))
	for i, s := range seasons {
		out[i] = []string{s.SortIndex, s.Title, s.Released, episodesText(s.Episodes, s.Aired), s.Minutes}
	}
	b.WriteString("seasons:\n")
	table(b, []string{"season", "title", "released", "episodes", "minutes aired"}, out)
	return nil
}

// episodesText is how many episodes there are and how many are out:
// "12", "8 of 12 out", "5 out" (no total known).
func episodesText(episodes, aired string) string {
	switch {
	case aired == "" || aired == episodes:
		return episodes
	case episodes == "":
		return aired + " out"
	}
	return aired + " of " + episodes + " out"
}

func (l *Library) writePasses(ctx context.Context, b *strings.Builder, e entryRow) error {
	type pass struct {
		ID, SortIndex, Status, Ongoing, IsRepeat, Started, Finished, Score, Declined string
		Companions, Format, Service, Platform, Completion, Hours, Progress           string
		Details, Notes                                                               string
	}
	passes, err := scan[pass](ctx, l.DB, `
		SELECT p.id, s.sort_index, p.status, p.ongoing, p.is_repeat, p.started, p.finished, p.score, p.score_declined AS declined,
		  (SELECT group_concat(name, ', ') FROM (SELECT pe.name FROM pass_people pp JOIN people pe ON pe.id = pp.person_id
		     WHERE pp.pass_id = p.id AND pe.deleted_at IS NULL ORDER BY pe.name, pe.id)) AS companions,
		  p.format, p.service, p.platform, p.completion, p.hours, p.progress, p.details, p.notes
		FROM v_passes p LEFT JOIN works s ON s.id = p.season_work_id
		WHERE p.entry_id = ?
		ORDER BY s.sort_index NULLS FIRST, coalesce(p.started, p.finished) NULLS LAST, p.id`, e.EntryID)
	if err != nil || len(passes) == 0 {
		return err
	}
	out := make([][]string, len(passes))
	for i, p := range passes {
		st := status(p.Status, p.Ongoing)
		if p.IsRepeat == "1" {
			st += " (repeat)"
		}
		if p.Declined == "1" {
			p.Score = "no score"
		}
		var det []string
		for _, kv := range [][2]string{{"format", p.Format}, {"service", p.Service}, {"platform", p.Platform}, {"completion", p.Completion},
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
	table(b, []string{"pass", "season", "status", "started", "finished", "score", "with", "details", "notes"}, out)
	return nil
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
