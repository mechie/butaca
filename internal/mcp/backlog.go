package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/kit/mcp"
)

func (l *Library) backlog(ctx context.Context, raw json.RawMessage) (string, error) {
	var a struct {
		Type       string   `json:"type"`
		MaxMinutes int      `json:"max_minutes"`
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
	if err := checkEnum("type", a.Type, workTypes); err != nil {
		return "", err
	}
	if a.MaxMinutes < 0 {
		return "", errors.New("max_minutes must be positive")
	}
	on, err := ownedArg(a.OwnedOn)
	if err != nil {
		return "", err
	}
	type row struct {
		Pos, EntryID, Title, Type, ReleaseYear, Status, Ongoing, Recommenders, Added, Minutes, Total string
	}
	rows, err := scan[row](ctx, l.DB, `
		SELECT row_number() OVER (ORDER BY l.backlog_rank, l.entry_id) AS pos, l.entry_id, `+l.title()+` AS title, l.type, l.release_year,
		  l.status, l.ongoing, l.recommenders, substr(l.added_at, 1, 10) AS added, `+store.SittingSQL("w")+` AS minutes, count(*) OVER () AS total
		FROM v_library l JOIN works w ON w.id = l.work_id
		WHERE l.user_id = ?1 AND l.in_backlog = 1 AND (?2 = '' OR l.type = ?2) AND (?4 = 0 OR `+store.SittingSQL("w")+` <= ?4 AND `+store.OutSQL("w", "date('now')")+`)
		  AND `+ownedWhere+`
		ORDER BY l.backlog_rank, l.entry_id
		LIMIT ?3`, l.User.ID, a.Type, limit, a.MaxMinutes, on, l.User.ID, on, on, l.User.ID)
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		if a.Type != "" || a.MaxMinutes > 0 || len(a.OwnedOn) > 0 {
			return "Nothing in the backlog matches.", nil
		}
		return "The backlog is empty.", nil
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
		st := ""
		if r.Status != "" {
			st = status(r.Status, r.Ongoing)
		}
		out[i] = []string{r.Pos, l.shown(r.EntryID), r.Title, r.Type, r.ReleaseYear, st, r.Recommenders, r.Added, r.Minutes, owned[r.EntryID]}
	}
	var b strings.Builder
	table(&b, []string{"#", "entry", "title", "type", "released", "status", "recommended by", "added", "minutes", "owned on"}, out)
	footer(&b, len(rows), rows[0].Total, "in the backlog")
	return b.String(), nil
}
