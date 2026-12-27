package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/kit/mcp"
)

// maxOwned is how many games one set_owned call takes.
const maxOwned = 200

func (t *toolset) setOwned(ctx context.Context, raw json.RawMessage) (string, error) {
	var args struct {
		Store, Platform string
		Titles          []string
		EntryIDs        []string `json:"entry_ids"`
		DryRun          bool     `json:"dry_run"`
	}
	if err := mcp.DecodeArgs(raw, &args); err != nil {
		return "", err
	}
	if !slices.Contains(store.Services, args.Store) {
		return "", fmt.Errorf("store must be one of %s", strings.Join(store.Services, ", "))
	}
	if n := len(args.Titles) + len(args.EntryIDs); n == 0 || n > maxOwned {
		return "", fmt.Errorf("give 1 to %d games, as titles or entry_ids", maxOwned)
	}
	edit := store.OwnedEdit{Add: []string{args.Store}}
	if platform := strings.TrimSpace(args.Platform); platform != "" {
		if args.Store != store.ServicePhysical {
			return "", errors.New("platform is only for store physical")
		}
		edit.Platform = &platform
	}
	var b strings.Builder
	games, err := t.games(ctx, args.Titles, args.EntryIDs, &b)
	if err != nil {
		return "", err
	}
	var ids []int64
	for _, e := range games {
		ids = append(ids, e.ID)
	}
	have, err := t.st().OwnedOf(ctx, t.g.UserID, ids)
	if err != nil {
		return "", err
	}
	name := serviceName(t.p, args.Store)
	games = slices.DeleteFunc(games, func(e store.Entry) bool {
		i := slices.IndexFunc(have[e.ID], func(o store.Owned) bool { return o.Service == args.Store })
		if i < 0 || edit.Platform != nil && !have[e.ID][i].Says(*edit.Platform) {
			return false
		}
		fmt.Fprintf(&b, "already owned on %s: %s\n", name, e.Work.Shown())
		return true
	})
	if args.DryRun || len(games) == 0 {
		for _, e := range games {
			i := slices.IndexFunc(have[e.ID], func(o store.Owned) bool { return o.Service == args.Store })
			if i >= 0 && slices.Contains([]string{"", *edit.Platform}, have[e.ID][i].Platform) {
				fmt.Fprintf(&b, "would set the console of %s (entry %s) to %s\n", e.Work.Shown(), t.a.s.IDs.Encode(e.ID), *edit.Platform)
				continue
			}
			if i >= 0 {
				fmt.Fprintf(&b, "would change the console of %s (entry %s) from %s to %s\n", e.Work.Shown(), t.a.s.IDs.Encode(e.ID), have[e.ID][i].Platform, *edit.Platform)
				continue
			}
			fmt.Fprintf(&b, "would mark %s (entry %s) as owned on %s\n", e.Work.Shown(), t.a.s.IDs.Encode(e.ID), name)
		}
		if !args.DryRun {
			b.WriteString("Nothing changed.")
		}
		return strings.TrimSpace(b.String()), nil
	}
	out, err := t.record(ctx, "set_owned", func(ctx context.Context) (string, error) {
		for _, e := range games {
			if err := t.st().SetOwned(ctx, t.g.UserID, e.ID, edit); err != nil {
				return "", fmt.Errorf("%s: %w", e.Work.Shown(), err)
			}
		}
		return args.Store, nil
	})
	if err != nil {
		return "", err
	}
	return b.String() + out, nil
}

// games are the user's games by title or id, each once; the titles that
// name none, or several, are told in b.
func (t *toolset) games(ctx context.Context, names, rawIDs []string, b *strings.Builder) ([]store.Entry, error) {
	all, err := t.st().EntriesOfType(ctx, t.g.UserID, "game")
	if err != nil {
		return nil, err
	}
	var out []store.Entry
	add := func(e store.Entry) {
		if !slices.ContainsFunc(out, func(x store.Entry) bool { return x.ID == e.ID }) {
			out = append(out, e)
		}
	}
	for _, raw := range rawIDs {
		id, err := t.id(raw, "entry")
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(all, func(e store.Entry) bool { return e.ID == id })
		if i < 0 {
			return nil, fmt.Errorf("entry %s isn't a game in the library", raw)
		}
		add(all[i])
	}
	byTitle := newShelf(all)
	for _, title := range names {
		switch found := byTitle[titleKey(title)]; len(found) {
		case 0:
			fmt.Fprintf(b, "not in the library: %s\n", title)
		case 1:
			add(*found[0])
		default:
			fmt.Fprintf(b, "several games are called %s:", title)
			for _, e := range found {
				fmt.Fprintf(b, " entry %s (%s)", t.a.s.IDs.Encode(e.ID), e.Work.ReleaseDate)
			}
			b.WriteString("\n")
		}
	}
	return out, nil
}
