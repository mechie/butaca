package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/kit/mcp"
)

// entryArgs names an entry, as entryProps describes it.
type entryArgs struct {
	EntryID string `json:"entry_id"`
	Title   string
}

func (t *toolset) startPass(ctx context.Context, raw json.RawMessage) (string, error) {
	var args struct {
		entryArgs
		Season       int
		Date, Format string
		With         []string
	}
	if err := mcp.DecodeArgs(raw, &args); err != nil {
		return "", err
	}
	e, err := t.entry(ctx, args.EntryID, args.Title)
	if err != nil {
		return "", err
	}
	if e.Work.Type == "live_event" {
		return "", errors.New("a live event isn't started: finish_pass logs it")
	}
	in := store.PassInput{Status: "in_progress", Format: args.Format}
	if in.SeasonID, err = seasonNumbered(e, args.Season); err != nil {
		return "", err
	}
	if in.Started, err = t.date(args.Date); err != nil {
		return "", err
	}
	if in.Companions, err = t.people(ctx, args.With); err != nil {
		return "", err
	}
	return t.record(ctx, "start_pass", func(ctx context.Context) (string, error) {
		// Again in the write: someone renamed or trashed meanwhile would be made anew.
		if _, err := t.people(ctx, in.Companions); err != nil {
			return "", err
		}
		// Idempotent: the same start again changes nothing. Checked in the
		// write, so two calls at once can't both add it.
		passes, err := t.st().Passes(ctx, t.g.UserID, e.ID)
		if err != nil || slices.ContainsFunc(passes, func(p store.Pass) bool {
			return p.Status == "in_progress" && p.SeasonID == in.SeasonID && p.Started == in.Started
		}) {
			return "", err
		}
		owned, err := t.st().OwnedOn(ctx, t.g.UserID, e.ID)
		if err != nil {
			return "", err
		}
		on := startsOn(owned)
		in.Service, in.Platform = on.Service, on.Platform
		_, err = t.st().AddPass(ctx, t.g.UserID, e.ID, in)
		return e.Work.Shown(), err
	})
}

func (t *toolset) finishPass(ctx context.Context, raw json.RawMessage) (string, error) {
	var args struct {
		entryArgs
		Season      int
		PassID      string `json:"pass_id"`
		Date, Notes string
		Score       int
		NoScore     bool `json:"no_score"`
		With        []string
	}
	if err := mcp.DecodeArgs(raw, &args); err != nil {
		return "", err
	}
	e, err := t.entry(ctx, args.EntryID, args.Title)
	if err != nil {
		return "", err
	}
	seasonID, err := seasonNumbered(e, args.Season)
	if err != nil {
		return "", err
	}
	finished, err := t.date(args.Date)
	if err != nil {
		return "", err
	}
	with, err := t.people(ctx, args.With)
	if err != nil {
		return "", err
	}
	var passID int64
	if args.PassID != "" {
		if passID, err = t.id(args.PassID, "pass"); err != nil {
			return "", err
		}
	}
	// Chosen in the write, from the passes as they are then; a retry
	// changes nothing and records nothing.
	return t.record(ctx, "finish_pass", func(ctx context.Context) (string, error) {
		// Again in the write: someone renamed or trashed meanwhile would be made anew.
		if _, err := t.people(ctx, with); err != nil {
			return "", err
		}
		passes, err := t.st().Passes(ctx, t.g.UserID, e.ID)
		if err != nil {
			return "", err
		}
		plan, err := planFinish(passes, seasonID, args.Season != 0, passID, finished)
		switch {
		case err != nil:
			return "", err
		case plan.retry:
			return "", nil
		case len(plan.several) > 0:
			var b strings.Builder
			b.WriteString("several passes are in progress; call again with pass_id:\n")
			for _, p := range plan.several {
				fmt.Fprintf(&b, "%s\tstarted %s\t%s\n", t.a.s.IDs.Encode(p.ID), p.Started, p.SeasonTitle)
			}
			return "", errors.New(strings.TrimSpace(b.String()))
		case plan.pass == nil:
			_, err := t.st().AddPass(ctx, t.g.UserID, e.ID, store.PassInput{
				SeasonID: seasonID, Status: "done", Finished: finished, Score: args.Score, ScoreDeclined: args.NoScore, Notes: args.Notes, Companions: with,
			})
			return e.Work.Shown(), err
		}
		in := plan.pass.Input()
		in.Status, in.Ongoing, in.Finished = "done", false, finished
		if args.Score != 0 || args.NoScore {
			in.Score, in.ScoreDeclined = args.Score, args.NoScore
		}
		if args.Notes != "" {
			in.Notes = args.Notes
		}
		in.Companions, in.KeepCompanions = with, args.With == nil
		return e.Work.Shown(), t.st().UpdatePass(ctx, t.g.UserID, plan.pass.ID, in)
	})
}

// finishPlan is what finish_pass does with an entry's passes: finish
// pass, or add a finished one if nil; nothing if retry (the same call
// again); or ask which of several in progress.
type finishPlan struct {
	pass    *store.Pass
	retry   bool
	several []store.Pass
}

// planFinish chooses the pass to finish: the one named, else the one in
// progress in the season named, or in any season if none is.
func planFinish(passes []store.Pass, season int64, seasonNamed bool, passID int64, finished fuzzy.Date) (finishPlan, error) {
	isOpen := func(p store.Pass) bool { return p.Status == "in_progress" || p.Status == "paused" }
	done := func(p store.Pass) bool { return p.Status == "done" && p.Finished == finished }
	if passID != 0 {
		i := slices.IndexFunc(passes, func(p store.Pass) bool { return p.ID == passID })
		switch {
		case i < 0 || seasonNamed && passes[i].SeasonID != season:
			return finishPlan{}, errors.New("that pass isn't one of this entry's (and season's)")
		case done(passes[i]):
			return finishPlan{retry: true}, nil
		case !isOpen(passes[i]):
			return finishPlan{}, errors.New("that pass isn't in progress: edit_pass changes it")
		}
		return finishPlan{pass: &passes[i]}, nil
	}
	inSeason := func(p store.Pass) bool { return !seasonNamed || p.SeasonID == season }
	var open []store.Pass
	for _, p := range passes {
		if inSeason(p) && isOpen(p) {
			open = append(open, p)
		}
	}
	switch {
	case len(open) > 1:
		return finishPlan{several: open}, nil
	case len(open) == 1:
		return finishPlan{pass: &open[0]}, nil
	}
	return finishPlan{retry: slices.ContainsFunc(passes, func(p store.Pass) bool { return inSeason(p) && done(p) })}, nil
}

func (t *toolset) pass(ctx context.Context, raw string) (store.Pass, store.Entry, error) {
	id, err := t.id(raw, "pass")
	if err != nil {
		return store.Pass{}, store.Entry{}, err
	}
	p, err := t.st().Pass(ctx, t.g.UserID, id)
	if err != nil {
		return p, store.Entry{}, t.explain(err)
	}
	e, err := t.st().Entry(ctx, t.g.UserID, p.EntryID)
	return p, e, err
}

func (t *toolset) editPass(ctx context.Context, raw json.RawMessage) (string, error) {
	var args struct {
		PassID                                   string `json:"pass_id"`
		Status, Started, Finished, Notes, Format *string
		Score                                    *int
		NoScore                                  *bool `json:"no_score"`
		With                                     []string
	}
	if err := mcp.DecodeArgs(raw, &args); err != nil {
		return "", err
	}
	p, e, err := t.pass(ctx, args.PassID)
	if err != nil {
		return "", err
	}
	if e.Work.Type == "live_event" && args.Status != nil && *args.Status != "done" {
		return "", errors.New("a live event's pass is done")
	}
	// Check what was asked first; apply it to the pass as it is inside
	// the write, so a field the user just saved and the call leaves out
	// stays.
	var dates [2]*fuzzy.Date
	for i, v := range []*string{args.Started, args.Finished} {
		if v == nil {
			continue
		}
		d := fuzzy.Date("")
		if *v != "" {
			if d, err = t.date(*v); err != nil {
				return "", err
			}
		}
		dates[i] = &d
	}
	var with []string
	if args.With != nil {
		if with, err = t.people(ctx, args.With); err != nil {
			return "", err
		}
		if with == nil {
			with = []string{}
		}
	}
	return t.record(ctx, "edit_pass", func(ctx context.Context) (string, error) {
		// Again in the write: someone renamed or trashed meanwhile would be made anew.
		if _, err := t.people(ctx, with); err != nil {
			return "", err
		}
		now, err := t.st().Pass(ctx, t.g.UserID, p.ID)
		if err != nil {
			return "", err
		}
		in := now.Input()
		for dst, v := range map[*string]*string{&in.Status: args.Status, &in.Notes: args.Notes, &in.Format: args.Format} {
			if v != nil {
				*dst = *v
			}
		}
		if dates[0] != nil {
			in.Started = *dates[0]
		}
		if dates[1] != nil {
			in.Finished = *dates[1]
		}
		if args.Score != nil {
			in.Score, in.ScoreDeclined = *args.Score, false
		}
		if args.NoScore != nil {
			in.ScoreDeclined = *args.NoScore
			if *args.NoScore && args.Score == nil {
				in.Score = 0
			}
		}
		in.Companions, in.KeepCompanions = with, with == nil
		return e.Work.Shown(), t.st().UpdatePass(ctx, t.g.UserID, p.ID, in)
	})
}

func (t *toolset) deletePass(ctx context.Context, raw json.RawMessage) (string, error) {
	var args struct {
		PassID string `json:"pass_id"`
	}
	if err := mcp.DecodeArgs(raw, &args); err != nil {
		return "", err
	}
	p, e, err := t.pass(ctx, args.PassID)
	if err != nil {
		return "", err
	}
	return t.record(ctx, "delete_pass", func(ctx context.Context) (string, error) {
		return e.Work.Shown(), t.st().TrashPass(ctx, t.g.UserID, p.ID)
	})
}

func (t *toolset) takeOffBacklog(ctx context.Context, raw json.RawMessage) (string, error) {
	var args entryArgs
	if err := mcp.DecodeArgs(raw, &args); err != nil {
		return "", err
	}
	e, err := t.entry(ctx, args.EntryID, args.Title)
	if err != nil {
		return "", err
	}
	if !e.InBacklog {
		return "Nothing changed: it isn't on the backlog.", nil
	}
	return t.record(ctx, "take_off_backlog", func(ctx context.Context) (string, error) {
		return e.Work.Shown(), t.st().SetBacklog(ctx, t.g.UserID, e.ID, false)
	})
}
