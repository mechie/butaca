package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/mechie/butaca/kit/mcp"
)

func (l *Library) backlog(ctx context.Context, raw json.RawMessage) (string, error) {
	var a struct {
		Type       string `json:"type"`
		MaxMinutes int    `json:"max_minutes"`
		Limit      int    `json:"limit"`
	}
	if err := mcp.DecodeArgs(raw, &a); err != nil {
		return "", err
	}
	limit, err := listLimit(a.Limit)
	if err != nil {
		return "", err
	}
	if err := checkEnum("type", a.Type, workTypes); err != nil {
		return "", err
	}
	if a.MaxMinutes < 0 {
		return "", errors.New("max_minutes must be positive")
	}
	type row struct {
		Pos, EntryID, Title, Type, ReleaseYear, Status, Ongoing, Recommenders, Added, Minutes, Total string
	}
	rows, err := scan[row](ctx, l.DB, `
		SELECT row_number() OVER (ORDER BY l.backlog_rank, l.entry_id) AS pos, l.entry_id, `+l.title()+` AS title, l.type, l.release_year,
		  l.status, l.ongoing, l.recommenders, substr(l.added_at, 1, 10) AS added, w.minutes, count(*) OVER () AS total
		FROM v_library l JOIN works w ON w.id = l.work_id
		WHERE l.user_id = ?1 AND l.in_backlog = 1 AND (?2 = '' OR l.type = ?2) AND (?4 = 0 OR w.minutes <= ?4)
		ORDER BY l.backlog_rank, l.entry_id
		LIMIT ?3`, l.User.ID, a.Type, limit, a.MaxMinutes)
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return "The backlog is empty.", nil
	}
	out := make([][]string, len(rows))
	for i, r := range rows {
		st := ""
		if r.Status != "" {
			st = status(r.Status, r.Ongoing)
		}
		out[i] = []string{r.Pos, l.shown(r.EntryID), r.Title, r.Type, r.ReleaseYear, st, r.Recommenders, r.Added, r.Minutes}
	}
	var b strings.Builder
	table(&b, []string{"#", "entry", "title", "type", "released", "status", "recommended by", "added", "minutes"}, out)
	footer(&b, len(rows), rows[0].Total, "in the backlog")
	return b.String(), nil
}
