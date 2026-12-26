package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/mechie/butaca/internal/store"
)

// ownedProp is the owned_on argument of the tools that list entries.
var ownedProp = map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": append(slices.Clone(store.Services), store.None)},
	"description": "Only games owned on any of these stores; none: games not known to be owned anywhere."}

// ownedWhere is the condition for a v_library row l owned on any of the
// stores; true with none given. It takes on (ownedArg), the user, on
// twice, and the user again.
const ownedWhere = `(? = '[]' OR l.entry_id IN (SELECT entry_id FROM v_owned WHERE user_id = ? AND service IN (SELECT value FROM json_each(?)))
	OR 'none' IN (SELECT value FROM json_each(?)) AND l.type = 'game' AND l.entry_id NOT IN (SELECT entry_id FROM v_owned WHERE user_id = ?))`

// ownedArg checks an owned_on argument and writes it for ownedWhere.
func ownedArg(on []string) (string, error) {
	for _, v := range on {
		if v != store.None && !slices.Contains(store.Services, v) {
			return "", fmt.Errorf("owned_on must be any of %s, none", strings.Join(store.Services, ", "))
		}
	}
	b, err := json.Marshal(append([]string{}, on...))
	return string(b), err
}

// ownedOn is where the user owns each of the entries owned anywhere:
// "gog, steam". A physical copy's console is the one the user said, else
// a playthrough's, as on its page.
func (l *Library) ownedOn(ctx context.Context, entries []string) (map[string]string, error) {
	ids, err := json.Marshal(entries)
	if err != nil {
		return nil, err
	}
	rows, err := scan[struct{ EntryID, Service, Platform string }](ctx, l.DB, `
		SELECT entry_id, service, CASE WHEN max(via = 'hand') THEN max(CASE via WHEN 'hand' THEN platform END) ELSE min(platform) END AS platform FROM v_owned
		WHERE user_id = ? AND entry_id IN (SELECT CAST(value AS INTEGER) FROM json_each(?)) GROUP BY entry_id, service ORDER BY entry_id, service`, l.User.ID, string(ids))
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, r := range rows {
		on := r.Service
		if r.Platform != "" {
			on += " (" + r.Platform + ")"
		}
		if had := out[r.EntryID]; had != "" {
			on = had + ", " + on
		}
		out[r.EntryID] = on
	}
	return out, nil
}
