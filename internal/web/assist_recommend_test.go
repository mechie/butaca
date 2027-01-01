package web

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

// recommended is who recommended an entry, each with their date and note.
func (rig assistantRig) recommended(t *testing.T, entry int64) []string {
	t.Helper()
	recs, err := rig.st.Recommendations(t.Context(), rig.u.ID, entry)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range recs {
		out = append(out, strings.TrimSpace(fmt.Sprintf("%s %s %s", r.PersonName, r.Date, r.Note)))
	}
	return out
}

// person adds someone to the rig's library.
func (rig assistantRig) person(t *testing.T, name string, aliases ...string) {
	t.Helper()
	id, err := rig.st.AddPerson(t.Context(), rig.u.ID, name)
	if err == nil {
		err = rig.st.UpdatePerson(t.Context(), rig.u.ID, id, name, "", aliases)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// refused checks a call fails, saying want, and writes nothing.
func (rig assistantRig) refused(t *testing.T, name, args string, want ...string) {
	t.Helper()
	count := func() (n int) {
		rig.d.QueryRow(`SELECT count(*) FROM change_log`).Scan(&n)
		return n
	}
	before := count()
	out, err := rig.call(name, args)
	if err == nil {
		t.Errorf("%s %s went through:\n%s", name, args, out)
		return
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("%s %s: %q lacks %q", name, args, err, w)
		}
	}
	if after := count(); after != before {
		t.Errorf("%s %s: refused, but wrote %d changes", name, args, after-before)
	}
}

// An assistant notes who recommended a title in the library, and can take
// it back.
func TestAssistantAddRecommender(t *testing.T) {
	t.Parallel()
	rig := newAssistantRig(t)
	ctx := t.Context()
	film, err := rig.st.AddEntry(ctx, rig.u.ID, store.NewEntry{Type: "movie", Title: "Paper Moons"})
	if err != nil {
		t.Fatal(err)
	}
	rig.refused(t, "add_recommender", `{"title":"Paper Moons","recommended_by":["Sam"]}`, "not people in the library: Sam. Nothing changed. Only the user can add people, in Butaca")
	rig.person(t, "Sam")
	rig.person(t, "Zoë", "the book club")
	rig.person(t, "Jordan", "the book club")

	out := rig.ok("add_recommender", `{"title":"paper moons","recommended_by":["sam"],"note":" See it big. ","date":"2026-10"}`,
		"Noted who recommended Paper Moons", "Recommended by Sam", "Note: See it big.", "Date: Oct 2026", "undo_action undoes it")
	if strings.Contains(out, "Already") {
		t.Errorf("the first time:\n%s", out)
	}
	// Again, someone else too: theirs is added, Sam's stays as it was. No
	// date said, none kept.
	out = rig.ok("add_recommender", `{"entry_id":"`+rig.a.s.IDs.Encode(film)+`","recommended_by":["Sam","zoe"],"note":"Twice."}`,
		"Already recommended by Sam: left as it was", "Recommended by Zoë")
	if got := rig.recommended(t, film); !slices.Equal(got, []string{"Sam 2026-10 See it big.", "Zoë  Twice."}) {
		t.Errorf("recommended by %q", got)
	}
	rig.ok("add_recommender", `{"title":"Paper Moons","recommended_by":["Sam","Zoë"]}`, "Already recommended by Sam, Zoë:", "Nothing changed")
	rig.ok("undo_action", `{"action_id":"`+actionID(out)+`"}`, "Undone: Noted who recommended Paper Moons")
	if got := rig.recommended(t, film); !slices.Equal(got, []string{"Sam 2026-10 See it big."}) {
		t.Errorf("after the undo, by %q", got)
	}
	// An alias several people share names them all; someone named twice is
	// noted once.
	rig.ok("add_recommender", `{"title":"Paper Moons","recommended_by":["The Book Club","Jordan"]}`, "Recommended by Jordan", "Recommended by Zoë")
	if got := rig.recommended(t, film); len(got) != 3 {
		t.Errorf("with the club, by %q", got)
	}

	rig.refused(t, "add_recommender", `{"title":"Paper Moons","recommended_by":["Casey","Sam"]}`, "not people in the library: Casey. Known: Jordan, Sam, Zoë. Nothing changed.")
	rig.refused(t, "add_recommender", `{"title":"Paper Moons","recommended_by":["Zo"]}`, "not people in the library: Zo.")
	rig.refused(t, "add_recommender", `{"title":"Paper Moons","recommended_by":["!"]}`, "not people in the library: !.")
	rig.refused(t, "add_recommender", `{"title":"Paper Moons","recommended_by":[]}`, "recommended_by")
	rig.refused(t, "add_recommender", `{"title":"Low Tide","recommended_by":["Sam"]}`, "no entry titled")
	rig.refused(t, "add_recommender", `{"recommended_by":["Sam"]}`, "give entry_id or title")
	rig.refused(t, "add_recommender", `{"title":"Paper Moons","recommended_by":["Sam"],"date":"last week"}`, "want YYYY")
	rig.refused(t, "add_recommender", `{"title":"Paper Moons","recommended_by":["Sam"],"note":"`+strings.Repeat("a", store.MaxNotes+1)+`"}`, "(note)")
	var people int
	if rig.d.QueryRow(`SELECT count(*) FROM people`).Scan(&people); people != 3 {
		t.Errorf("%d people, want the 3 the user added", people)
	}
}

// add_work says who recommended the work it adds, in the same action.
func TestAssistantAddWorkRecommended(t *testing.T) {
	t.Parallel()
	rig := newAssistantRig(t)
	ctx := t.Context()
	rig.person(t, "Sam")
	rig.person(t, "Jordan")
	const show = `"source":"tmdb","type":"show","id":"201"`
	rig.refused(t, "add_work", `{`+show+`,"recommended_by":["Casey"]}`, "not people in the library: Casey.")
	rig.refused(t, "add_work", `{`+show+`,"recommendation_note":"Lovely."}`, "recommended_by")

	out := rig.ok("add_work", `{`+show+`,"recommended_by":["Sam"],"recommendation_note":" Lovely. "}`,
		"Added Paper Moons", "Put in the backlog", "Recommended by Sam", "Note: Lovely.")
	if strings.Contains(out, "Already") || strings.Count(out, "Action ") != 1 {
		t.Errorf("adding it:\n%s", out)
	}
	entries, err := rig.st.EntriesOfType(ctx, rig.u.ID, "show")
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries %v, %v", entries, err)
	}
	e := entries[0].ID
	if got := rig.recommended(t, e); !slices.Equal(got, []string{"Sam  Lovely."}) {
		t.Errorf("recommended by %q", got)
	}

	// In the library already: only who recommended it is new.
	out = rig.ok("add_work", `{`+show+`,"recommended_by":["Sam","Jordan"]}`,
		"Already in the library", "Already recommended by Sam:", "Noted who recommended Paper Moons", "Recommended by Jordan")
	if strings.Contains(out, "Added") {
		t.Errorf("said it was added again:\n%s", out)
	}
	rig.ok("add_work", `{`+show+`,"recommended_by":["Jordan"]}`, "Already in the library", "Already recommended by Jordan:", "Nothing changed")
	if out := rig.ok("add_work", `{`+show+`}`, "Already in the library"); strings.Contains(out, "\n") {
		t.Errorf("with nothing to change:\n%s", out)
	}
	// Off the backlog: put back on it, with who recommended it now.
	rig.ok("take_off_backlog", `{"title":"Paper Moons"}`, "off the backlog")
	rig.person(t, "Riley")
	rig.ok("add_work", `{`+show+`,"backlog":false,"recommended_by":["Riley"]}`, "Noted who recommended Paper Moons", "Recommended by Riley")
	if entry, err := rig.st.Entry(ctx, rig.u.ID, e); err != nil || entry.InBacklog {
		t.Errorf("put on the backlog unasked: %v", err)
	}
	rig.person(t, "Kim")
	rig.ok("add_work", `{`+show+`,"recommended_by":["Kim"]}`, "Put in the backlog", "Recommended by Kim")
	if entry, err := rig.st.Entry(ctx, rig.u.ID, e); err != nil || !entry.InBacklog {
		t.Errorf("not put back on the backlog: %v", err)
	}
	if got := rig.recommended(t, e); len(got) != 4 {
		t.Errorf("recommended by %q", got)
	}
}

// racedSource answers a fetch after the user has added the work themselves.
type racedSource struct {
	*fakeSource
	before func()
}

func (s racedSource) Fetch(ctx context.Context, typ, id string) (*provider.Work, error) {
	s.before()
	return s.fakeSource.Fetch(ctx, typ, id)
}

// A work the user adds while add_work looks it up isn't said to be added
// by the assistant: only what's new is.
func TestAssistantAddWorkMeanwhile(t *testing.T) {
	t.Parallel()
	rig := newAssistantRig(t)
	ctx := t.Context()
	rig.person(t, "Sam")
	count := func(from string) (n int) {
		t.Helper()
		if err := rig.d.QueryRow(`SELECT count(*) FROM ` + from).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	var entry int64
	rig.a.s.Sources = []provider.Source{racedSource{&fakeSource{}, func() {
		w, err := (&fakeSource{}).Fetch(ctx, "show", "201")
		if err != nil {
			t.Fatal(err)
		}
		w.Seasons = nil // which the assistant's call then fills in
		added, err := rig.st.AddFromCatalog(ctx, rig.u.ID, store.CatalogFrom("show", "tmdb", w), false)
		if err != nil {
			t.Fatal(err)
		}
		entry = added.EntryID
	}}}
	// Refused, it keeps nothing, the seasons it brings included.
	if out, err := rig.call("add_work", `{"source":"tmdb","type":"show","id":"201","recommended_by":["Sam"],"recommendation_note":"`+strings.Repeat("a", store.MaxNotes+1)+`"}`); err == nil {
		t.Fatalf("a note too long went through:\n%s", out)
	}
	if n, actions := count(`works WHERE parent_id IS NOT NULL`), count(`agent_actions`); n != 0 || actions != 0 {
		t.Errorf("refused, but kept %d seasons and %d actions", n, actions)
	}
	if err := rig.st.TrashEntry(ctx, rig.u.ID, entry); err != nil {
		t.Fatal(err)
	}
	// One write, for all of it: the last one left this minute, after the
	// one refused.
	if err := rig.a.budgets.take(rig.grant, writesLimit, writesLimit.perMinute-2); err != nil {
		t.Fatal(err)
	}
	out := rig.ok("add_work", `{"source":"tmdb","type":"show","id":"201","recommended_by":["Sam"]}`,
		"Already in the library", "Put in the backlog", "Recommended by Sam")
	if got := rig.recommended(t, entry); !slices.Equal(got, []string{"Sam"}) || strings.Count(out, "Action ") != 1 {
		t.Errorf("recommended by %q:\n%s", got, out)
	}
	if n, actions := count(`works WHERE parent_id IS NOT NULL`), count(`agent_actions`); n == 0 || actions != 1 {
		t.Errorf("%d seasons and %d actions, want some and 1", n, actions)
	}
	action, _ := rig.a.s.IDs.Decode(actionID(out))
	if err := rig.st.UndoAction(ctx, rig.u.ID, action, store.UndoneByUser); err != nil {
		t.Errorf("undoing it: %v", err)
	}
	if e, err := rig.st.Entry(ctx, rig.u.ID, entry); err != nil || e.InBacklog || len(rig.recommended(t, entry)) != 0 {
		t.Errorf("after the undo: %+v, %v", e, err)
	}
}

// What a call finds done already isn't told as its own: neither the
// seasons the work brings, nor what the user changes while it runs.
func TestAssistantTellsOnlyWhatItDid(t *testing.T) {
	t.Parallel()
	const call = `{"source":"tmdb","type":"show","id":"201"`
	for _, c := range []struct {
		name      string
		here      bool // added before the call and put on the backlog during it; else added while it looks the work up
		backlog   bool // added on the backlog
		noted     bool // Sam's recommendation is there
		by        string
		tool      string // what it records
		says, not []string
	}{
		{"nothing new", false, true, true, `,"recommended_by":["Sam"]`, "", []string{"Already recommended by Sam:", "Nothing changed"}, []string{"Noted", "Added"}},
		{"nothing asked but the work", false, true, false, ``, "", []string{"Nothing changed"}, []string{"Added"}},
		{"only Sam new", false, true, false, `,"recommended_by":["Sam"]`, "add_recommender", []string{"Noted who recommended Paper Moons", "Recommended by Sam"}, []string{"Added", "Season"}},
		{"put on the backlog by the user just before", true, false, false, `,"recommended_by":["Sam"]`, "add_recommender", []string{"Noted who recommended Paper Moons"}, []string{"Added"}},
		{"only the backlog new", false, false, false, ``, "add_work", []string{"Added Paper Moons", "Put in the backlog"}, []string{"Season", "Nothing changed"}},
		{"the backlog and Sam new", false, false, false, `,"recommended_by":["Sam"]`, "add_work", []string{"Added Paper Moons", "Put in the backlog", "Recommended by Sam"}, []string{"Season"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			rig := newAssistantRig(t)
			ctx := t.Context()
			rig.person(t, "Sam")
			add := func() {
				w, err := (&fakeSource{}).Fetch(ctx, "show", "201")
				if err != nil {
					t.Fatal(err)
				}
				w.Seasons = nil // which the assistant's call then fills in
				added, err := rig.st.AddFromCatalog(ctx, rig.u.ID, store.CatalogFrom("show", "tmdb", w), c.backlog)
				if err == nil && c.noted {
					err = rig.st.AddRecommendation(ctx, rig.u.ID, added.EntryID, "Sam", "", "", "")
				}
				if err != nil {
					t.Fatal(err)
				}
				if c.here {
					// The write's budget is taken after the entry is read.
					taken := 0
					rig.a.budgets.now = func() time.Time {
						if taken++; taken == 2 {
							if err := rig.st.SetBacklog(ctx, rig.u.ID, added.EntryID, true); err != nil {
								t.Error(err)
							}
						}
						return testNow()
					}
				}
			}
			if c.here {
				add()
			} else {
				rig.a.s.Sources = []provider.Source{racedSource{&fakeSource{}, add}}
			}
			out := rig.ok("add_work", call+c.by+`}`, append(c.says, "Already in the library")...)
			for _, n := range c.not {
				if strings.Contains(out, n) {
					t.Errorf("says %q:\n%s", n, out)
				}
			}
			actions, _, err := rig.st.Actions(ctx, rig.u.ID, rig.grant, store.Window{})
			if err != nil || len(actions) > 1 || (len(actions) == 1) != (c.tool != "") || len(actions) == 1 && actions[0].Tool != c.tool {
				t.Errorf("recorded %+v (%v), want %q", actions, err, c.tool)
			}
		})
	}
}

// actionID is the action a tool's answer names.
func actionID(out string) string {
	id := out[strings.LastIndex(out, "Action ")+len("Action "):]
	return id[:strings.Index(id, ":")]
}

// The connection's page says who was credited, whatever else was noted.
func TestActionsNameRecommenders(t *testing.T) {
	t.Parallel()
	rig := newAssistantRig(t)
	rig.person(t, "Sam")
	rig.person(t, "Jordan")
	rig.ok("add_work", `{"source":"tmdb","type":"show","id":"201","recommended_by":["Sam"],"recommendation_note":"Lovely."}`)
	rig.ok("add_recommender", `{"title":"Paper Moons","recommended_by":["Jordan"]}`)
	c := newApp(t, rig.d)
	_, page, _ := strings.Cut(c.get("/settings/connections/"+c.id(rig.grant)), `<div class="history-details">`)
	var got []string
	for _, m := range regexp.MustCompile(`<p class="meta">(.*?)</p>`).FindAllStringSubmatch(page, -1) {
		got = append(got, m[1])
	}
	if want := []string{"Recommended by Jordan", "Put in the backlog", "Recommended by Sam", "Note: Lovely."}; !slices.Equal(got, want) {
		t.Errorf("details %q, want %q", got, want)
	}
}

// Undoing what add_work did takes the work and its recommender away.
func TestAssistantUndoesAddWorkRecommended(t *testing.T) {
	t.Parallel()
	rig := newAssistantRig(t)
	rig.person(t, "Sam")
	out := rig.ok("add_work", `{"source":"tmdb","type":"show","id":"201","recommended_by":["Sam"]}`, "Recommended by Sam")
	rig.ok("undo_action", `{"action_id":"`+actionID(out)+`"}`, "Undone: Added Paper Moons")
	people, err := rig.st.People(t.Context(), rig.u.ID)
	if err != nil || len(people) != 1 || people[0].Recommended != 0 {
		t.Errorf("people after the undo: %+v, %v", people, err)
	}
}

func TestCalled(t *testing.T) {
	t.Parallel()
	p := func(id int64, name string, aliases ...string) store.PersonSummary {
		return store.PersonSummary{Person: store.Person{ID: id, Name: name, Aliases: aliases}}
	}
	all := []store.PersonSummary{p(1, "Alex", "Café crew"), p(2, "José", "Pep"), p(3, "Josè"), p(4, "Martí", "Màrti"), p(5, "Sam", "Café crew"), p(6, "sam", "Sammy"), p(7, "Zoë"), p(8, "Zoe Hart", "zoë"), p(9, "Jean-Luc")}
	for _, c := range []struct {
		name    string
		ids     []int64
		several []string
	}{
		{"alex", []int64{1}, nil},
		{"SAM", nil, []string{"Sam (also Café crew)", "sam (also Sammy)"}}, // two people
		{"sám", nil, []string{"Sam (also Café crew)", "sam (also Sammy)"}},
		{"sammy", []int64{6}, nil},
		{"café crew", []int64{1, 5}, nil},
		{"cafe  crew!", []int64{1, 5}, nil},
		{"zoë", []int64{8}, nil}, // an alias before a name
		{" Alex ", []int64{1}, nil},
		{"marti", []int64{4}, nil}, // two ways to write one person
		{"jose", nil, []string{"José", "Josè"}},
		{"Zoe Har", nil, nil},
		{"jean luc", []int64{9}, nil}, // a hyphen is a space
		{"jeanluc", nil, nil},
		{"?", nil, nil},
		{"", nil, nil},
	} {
		if ids, several := called(all, c.name); !slices.Equal(ids, c.ids) || !slices.Equal(several, c.several) {
			t.Errorf("%q: %v, %q; want %v, %q", c.name, ids, several, c.ids, c.several)
		}
	}
}

// A pass's companions are found as recommenders are, and a name several
// people could have is asked about.
func TestAssistantCompanionsByAnySpelling(t *testing.T) {
	t.Parallel()
	rig := newAssistantRig(t)
	ctx := t.Context()
	film, err := rig.st.AddEntry(ctx, rig.u.ID, store.NewEntry{Type: "movie", Title: "Paper Moons"})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Zoë", "José", "Josè"} {
		rig.person(t, name)
	}
	rig.refused(t, "start_pass", `{"title":"Paper Moons","with":["Jose"]}`, `"Jose" could be any of these: Josè; José. Nothing changed. Ask the user which`)
	rig.person(t, "Kim")
	rig.person(t, "Kim", "Kimmy")
	rig.refused(t, "start_pass", `{"title":"Paper Moons","with":["kim"]}`, `"kim" could be any of these: Kim; Kim (also Kimmy).`, "the user can give them one in Butaca")
	with := func(want ...string) {
		t.Helper()
		passes, err := rig.st.Passes(ctx, rig.u.ID, film)
		if err != nil || len(passes) != 1 {
			t.Fatalf("passes %+v, %v", passes, err)
		}
		var got []string
		for _, c := range passes[0].Companions {
			got = append(got, c.Name)
		}
		if !slices.Equal(got, want) {
			t.Errorf("with %q, want %q", got, want)
		}
	}
	rig.ok("start_pass", `{"title":"Paper Moons","date":"2026-10","with":["zoe"]}`)
	with("Zoë")
	rig.ok("finish_pass", `{"title":"Paper Moons","date":"2026-10-20","with":["José","zoe!"]}`)
	with("José", "Zoë")
	passes, _ := rig.st.Passes(ctx, rig.u.ID, film)
	pid := rig.a.s.IDs.Encode(passes[0].ID)
	rig.ok("edit_pass", `{"pass_id":"`+pid+`","notes":"Quiet."}`)
	with("José", "Zoë")
	rig.ok("edit_pass", `{"pass_id":"`+pid+`","with":["ZOE"]}`)
	with("Zoë")
	rig.ok("edit_pass", `{"pass_id":"`+pid+`","with":[]}`)
	with()
	// An alias saved with two spaces is still its people's, not a new
	// person's name.
	rig.person(t, "Sam", "book  club")
	rig.ok("edit_pass", `{"pass_id":"`+pid+`","with":["book club"]}`)
	with("Sam")
	rig.ok("edit_pass", `{"pass_id":"`+pid+`","with":["zoe"`+strings.Repeat(`,"zoe"`, store.MaxPeople-1)+`]}`)
	with("Zoë")
	rig.refused(t, "edit_pass", `{"pass_id":"`+pid+`","with":["zoe"`+strings.Repeat(`,"zoe"`, store.MaxPeople)+`]}`, "at most 100 people")
	if people, err := rig.st.People(ctx, rig.u.ID); err != nil || len(people) != 6 {
		t.Errorf("%d people (%v), want the 6 the user added", len(people), err)
	}
}
