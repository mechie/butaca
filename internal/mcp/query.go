package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/mechie/butaca/docs"
	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/kit/mcp"
	"github.com/ncruces/go-sqlite3"
)

func (l *Library) schema(_ context.Context, raw json.RawMessage) (string, error) {
	var a struct{}
	if err := mcp.DecodeArgs(raw, &a); err != nil {
		return "", err
	}
	return fmt.Sprintf("Your user_id is %d: use it where the examples say user_id = 1.\n\n%s", l.User.ID, docs.Schema), nil
}

func (l *Library) query(ctx context.Context, raw json.RawMessage) (string, error) {
	var a struct {
		SQL   string `json:"sql"`
		Limit int    `json:"limit"`
	}
	if err := mcp.DecodeArgs(raw, &a); err != nil {
		return "", err
	}
	limit := a.Limit
	switch {
	case limit == 0:
		limit = defaultSQLRows
	case limit < 0 || limit > maxSQLRows:
		return "", fmt.Errorf("limit must be between 1 and %d", maxSQLRows)
	}
	if strings.TrimSpace(a.SQL) == "" {
		return "", errors.New("sql is required")
	}
	res, err := db.QueryLimit(ctx, l.DB, a.SQL, limit)
	if errors.Is(err, sqlite3.AUTH) || errors.Is(err, db.ErrNotReadOnly) {
		return "", fmt.Errorf("refused: this connection only reads (no writes, ATTACH or setting pragmas): %w", err)
	}
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(strings.Join(res.Columns, "\t"))
	b.WriteByte('\n')
	shown := 0
	for _, row := range res.Rows {
		if b.Len() > maxOutput {
			break
		}
		for i, v := range row {
			if i > 0 {
				b.WriteByte('\t')
			}
			b.WriteString(cut(db.CellText(v), maxSQLCell))
		}
		b.WriteByte('\n')
		shown++
	}
	switch {
	case shown < len(res.Rows):
		fmt.Fprintf(&b, "(first %d rows: output too large; select fewer columns or rows)\n", shown)
	case res.More:
		fmt.Fprintf(&b, "(first %d rows; more exist: narrow the query or raise limit)\n", shown)
	default:
		fmt.Fprintf(&b, "(%d rows)\n", shown)
	}
	return b.String(), nil
}
