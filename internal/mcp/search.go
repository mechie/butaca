package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/mechie/butaca/kit/mcp"
)

func (l *Library) searchLibrary(ctx context.Context, raw json.RawMessage) (string, error) {
	var a struct {
		Title      string   `json:"title"`
		Type       string   `json:"type"`
		Status     string   `json:"status"`
		Year       int      `json:"year"`
		MinScore   int      `json:"min_score"`
		Tag        string   `json:"tag"`
		InBacklog  *bool    `json:"in_backlog"`
		MaxMinutes int      `json:"max_minutes"`
		Sort       string   `json:"sort"`
		Limit      int      `json:"limit"`
		OwnedOn    []string `json:"owned_on"`
	}
	if err := mcp.DecodeArgs(raw, &a); err != nil {
		return "", err
	}
	limit, err := listLimit(a.Limit)
	if err != nil {
		return "", err
	}
	if err := errors.Join(checkEnum("type", a.Type, workTypes), checkEnum("status", a.Status, statuses),
		checkEnum("sort", a.Sort, searchSort)); err != nil {
		return "", err
	}
	where := []string{"l.user_id = ?"}
	args := []any{l.User.ID}
	add := func(cond string, v ...any) {
		where = append(where, cond)
		args = append(args, v...)
	}
	if t := strings.TrimSpace(a.Title); t != "" {
		p := likePattern(t)
		add(titleLike, p, p, p)
	}
	if a.Type != "" {
		add("l.type = ?", a.Type)
	}
	switch a.Status {
	case "":
	case "none":
		add("l.status IS NULL")
	default:
		add("l.status = ?", a.Status)
	}
	if a.Year != 0 {
		add("l.entry_id IN (SELECT entry_id FROM v_entry_years WHERE user_id = ? AND year = ?)", l.User.ID, a.Year)
	}
	if a.MinScore != 0 {
		add("l.score >= ?", a.MinScore)
	}
	if a.Tag != "" {
		add(`EXISTS (SELECT 1 FROM entry_tags et JOIN tags t ON t.id = et.tag_id
			WHERE et.entry_id = l.entry_id AND t.deleted_at IS NULL AND t.user_id = l.user_id AND t.name = ?)`, a.Tag)
	}
	if a.InBacklog != nil {
		add("l.in_backlog = ?", *a.InBacklog)
	}
	if a.MaxMinutes < 0 {
		return "", errors.New("max_minutes must be positive")
	}
	if a.MaxMinutes > 0 {
		add("w.minutes <= ?", a.MaxMinutes)
	}
	if len(a.OwnedOn) > 0 {
		on, err := ownedArg(a.OwnedOn)
		if err != nil {
			return "", err
		}
		add(ownedWhere, on, l.User.ID, on, on, l.User.ID)
	}
	order := "l.score DESC NULLS LAST, " + l.title() + " COLLATE NOCASE, l.entry_id"
	switch a.Sort {
	case "title":
		order = l.title() + " COLLATE NOCASE, l.entry_id"
	case "recent":
		order = "l.last_year DESC NULLS LAST, l.last_finished DESC NULLS LAST, " + l.title() + " COLLATE NOCASE, l.entry_id"
	case "added":
		order = "l.added_at DESC, l.entry_id DESC"
	case "length":
		order = "w.minutes NULLS LAST, " + l.title() + " COLLATE NOCASE, l.entry_id"
	}
	type row struct {
		EntryID, Title, Type, ReleaseYear, Status, Ongoing, Score string
		FirstYear, LastYear, InBacklog, Minutes, Total            string
	}
	rows, err := scan[row](ctx, l.DB, `
		SELECT l.entry_id, `+l.title()+` AS title, l.type, l.release_year, l.status, l.ongoing, l.score,
		       l.first_year, l.last_year, l.in_backlog, w.minutes, count(*) OVER () AS total
		FROM v_library l JOIN works w ON w.id = l.work_id
		WHERE `+strings.Join(where, " AND ")+`
		ORDER BY `+order+`
		LIMIT ?`, append(args, limit)...)
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return "No entries match.", nil
	}
	var ids []string
	for _, r := range rows {
		ids = append(ids, r.EntryID)
	}
	owned, err := l.ownedOn(ctx, ids)
	if err != nil {
		return "", err
	}
	out := make([][]string, len(rows))
	for i, r := range rows {
		backlog := ""
		if r.InBacklog == "1" {
			backlog = "yes"
		}
		out[i] = []string{l.shown(r.EntryID), r.Title, r.Type, r.ReleaseYear, status(r.Status, r.Ongoing), r.Score, span(r.FirstYear, r.LastYear), backlog, r.Minutes, owned[r.EntryID]}
	}
	var b strings.Builder
	table(&b, []string{"entry", "title", "type", "released", "status", "score", "consumed", "backlog", "minutes", "owned on"}, out)
	footer(&b, len(rows), rows[0].Total, "entries")
	return b.String(), nil
}
