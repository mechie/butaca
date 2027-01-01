package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
)

// ownedRig is the app with a user who owns some games.
type ownedRig struct {
	*client
	t  *testing.T
	st *store.Store
	u  int64
}

func newOwnedRig(t *testing.T) ownedRig {
	t.Helper()
	d := dbtest.Migrated(t)
	u, err := (&store.Shared{DB: d}).EnsureUser(t.Context(), alex, "")
	if err != nil {
		t.Fatal(err)
	}
	return ownedRig{newApp(t, d), t, &store.Store{DB: d}, u.ID}
}

func (r ownedRig) do(err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r ownedRig) game(title string, stores ...string) int64 {
	r.t.Helper()
	id, err := r.st.AddEntry(r.t.Context(), r.u, store.NewEntry{Type: "game", Title: title, Backlog: true})
	r.do(err)
	r.do(r.st.SetOwned(r.t.Context(), r.u, id, store.OwnedEdit{Add: stores}))
	return id
}

func (r ownedRig) owned(entry int64) string {
	r.t.Helper()
	owned, err := r.st.OwnedOn(r.t.Context(), r.u, entry)
	r.do(err)
	return strings.Join(store.Stores(owned), " ")
}

// leftToast is the message and title of the toast a response left.
func leftToast(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	v := toastValues(t, w)
	return strings.TrimSpace(v.Get("m") + " " + v.Get("t"))
}

func TestOwnedForm(t *testing.T) {
	t.Parallel()
	r := newOwnedRig(t)
	ctx := t.Context()
	id := r.game("Lantern Keep")
	here := "/entries/" + r.id(id)
	contains(t, "owned nowhere", r.get(here), `<summary class="chip add">&#43; Owned on</summary>`, `value="gog">`)

	was := func(stores ...string) string {
		b, _ := json.Marshal(url.Values{"store": stores, "platform": {""}})
		return string(b)
	}
	if got := leftToast(t, r.req(http.MethodPost, here+"/owned", form("store", "gog", "store", "physical", "platform", "Switch", "was", was()))); got != "toast.owned Lantern Keep" {
		t.Errorf("toast %q", got)
	}
	if got := r.owned(id); got != "gog physical" {
		t.Errorf("owned on %q", got)
	}
	contains(t, "owned on two", r.get(here), `title="GOG"`, `value="gog" checked>`, `value="Switch" list="owned-platforms"`)

	// A form left open: only what it changed is.
	r.do(r.st.SetOwned(ctx, r.u, id, store.OwnedEdit{Add: []string{"epic"}}))
	r.post(here+"/owned", form("store", "physical", "platform", "Switch", "was", `{"store":["gog","physical"],"platform":["Switch"]}`))
	if got := r.owned(id); got != "epic physical" {
		t.Errorf("after a form left open: owned on %q", got)
	}
	if got := leftToast(t, r.req(http.MethodPost, here+"/owned", form("store", "epic", "store", "physical", "was", was("epic", "physical")))); got != "" {
		t.Errorf("nothing changed, and a toast %q", got)
	}

	// Steam's own word is locked, and outside what the form was filled with.
	steam, err := r.st.AddEntry(ctx, r.u, store.NewEntry{Type: "game", Title: "Tidebound", ExternalIDs: map[string]any{"steam": "7"}})
	r.do(err)
	r.do(r.st.SetSteamID(ctx, r.u, "76561190000000001"))
	r.do(r.st.SaveSteamGames(ctx, r.u, []store.SteamOwned{{AppID: 7, Name: "Tidebound"}}, time.Now()))
	page := r.get("/entries/" + r.id(steam))
	contains(t, "on Steam", page, `value="steam" checked disabled>`, "<small>From Steam</small>", `name="was" value="{&#34;platform&#34;:[&#34;&#34;]}"`)

	// Refused, it stays ticked, though a browser doesn't send it.
	w := r.req(http.MethodPost, "/entries/"+r.id(steam)+"/owned", form("store", "corner shop", "was", `{"store":["epic"]}`))
	contains(t, "refused", w.Body.String(), `value="steam" checked disabled>`, `value="gog">`, `name="was" value="{&#34;store&#34;:[&#34;epic&#34;]}"`)

	film, err := r.st.AddEntry(ctx, r.u, store.NewEntry{Type: "movie", Title: "Northbound"})
	r.do(err)
	if strings.Contains(r.get("/entries/"+r.id(film)), `data-hook="owned"`) {
		t.Error("a film asks where it's owned")
	}
	if w := r.req(http.MethodPost, "/entries/"+r.id(film)+"/owned", form("store", "gog")); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("a film owned: %d", w.Code)
	}
}

func TestOwnedEdit(t *testing.T) {
	t.Parallel()
	const was = `{"store":["physical"],"platform":["Switch"]}`
	if e := ownedEdit(form("store", "physical", "was", was)); e.Platform != nil || len(e.Add)+len(e.Remove) != 0 {
		t.Errorf("no console sent: %+v", e)
	}
	if e := ownedEdit(form("store", "physical", "platform", "", "was", was)); e.Platform == nil || *e.Platform != "" {
		t.Errorf("the console cleared: %+v", e)
	}
}

// Logging a playthrough somewhere new says the game is now owned there.
func TestLogSaysOwned(t *testing.T) {
	t.Parallel()
	r := newOwnedRig(t)
	id := r.game("Lantern Keep", "gog")
	here := "/entries/" + r.id(id)
	for _, x := range []struct{ path, service, want string }{
		{"/start", "itch", "toast.started_owned itch.io"}, {"/start", "itch", ""}, {"/start", "gog", ""}, {"/start", "", ""}, {"/start", "other", ""},
		{"/log", "epic", "toast.logged_owned Epic Games"}, {"/log", "physical", "toast.logged_owned_physical"},
	} {
		w := r.req(http.MethodPost, here+x.path, form("status", "done", "started_y", "2025", "service", x.service))
		if got := leftToast(t, w); w.Code != http.StatusSeeOther || got != x.want {
			t.Errorf("%s on %q: %d, toast %q, want %q", x.path, x.service, w.Code, got, x.want)
		}
	}
}

// Undo takes back all that logging it did, who recommended it too.
func TestLogOwnedUndo(t *testing.T) {
	t.Parallel()
	r := newOwnedRig(t)
	id := r.game("Lantern Keep")
	here := "/entries/" + r.id(id)
	w := r.req(http.MethodPost, here+"/start", form("started_y", "2025", "service", "gog", "recommender", "Sam"))
	if got := leftToast(t, w); got != "toast.started_owned GOG" {
		t.Fatalf("toast %q", got)
	}
	recs := func() int {
		t.Helper()
		list, err := r.st.Recommendations(t.Context(), r.u, id)
		r.do(err)
		return len(list)
	}
	if recs() != 1 {
		t.Fatalf("%d recommendations", recs())
	}
	v := toastValues(t, w)
	r.post(here+"/undo", form("from", v.Get("f"), "to", v.Get("to")))
	if n := recs(); n != 0 || r.owned(id) != "" {
		t.Errorf("after Undo: %d recommendations, owned on %q", n, r.owned(id))
	}
}

func TestStartsOnOwned(t *testing.T) {
	t.Parallel()
	r := newOwnedRig(t)
	one, two, none := r.game("One", "gog"), r.game("Two", "gog", "epic"), r.game("None")
	disc := r.game("Disc", "physical")
	console := "Switch"
	r.do(r.st.SetOwned(t.Context(), r.u, disc, store.OwnedEdit{Platform: &console}))
	start := func(id int64, form string) string { return r.get("/entries/" + r.id(id) + form) }

	page := start(one, "/start")
	contains(t, "owned on one", page, `<p class="group">Owned on</p>`, `<p class="group">Other stores</p>`, `value="gog" checked>`)
	if strings.Count(page, `name="service" value="gog"`) != 1 {
		t.Error("GOG is offered twice")
	}
	contains(t, "logging it", start(one, "/log?status=done"), `name="service" value="" checked>`)
	contains(t, "owned on two", start(two, "/start"), `name="service" value="" checked>`, `<p class="group">Owned on</p>`)
	if page := start(none, "/start"); strings.Contains(page, `class="group"`) || !strings.Contains(page, `name="service" value="" checked>`) {
		t.Error("owned nowhere: the stores are in groups, or one is picked")
	}
	contains(t, "a disc", start(disc, "/start"), `value="physical" checked>`, `name="platform" value="Switch"`)
	contains(t, "a disc, on a console given", start(disc, "/start?platform=PS5"), `value="physical" checked>`, `name="platform" value="PS5"`)
}

func TestStartsOn(t *testing.T) {
	t.Parallel()
	gog, steam := store.Owned{Service: "gog"}, store.Owned{Service: "steam"}
	synced := store.Owned{Service: "steam", Synced: true}
	for _, x := range []struct {
		owned []store.Owned
		want  string
	}{{nil, ""}, {[]store.Owned{gog}, "gog"}, {[]store.Owned{steam, gog}, ""}, {[]store.Owned{gog, synced}, "steam"}} {
		if got := startsOn(x.owned).Service; got != x.want {
			t.Errorf("%v: %q, want %q", x.owned, got, x.want)
		}
	}
}

func TestLibraryOwned(t *testing.T) {
	t.Parallel()
	r := newOwnedRig(t)
	r.game("Both", "gog", "epic")
	r.game("Cartridge", "nintendo")
	r.game("Nowhere")
	page := r.get("/library?type=game&owned=gog&owned=nintendo")
	contains(t, "on either", page, ">Both</a>", ">Cartridge</a>", "Owned on: GOG or Nintendo eShop", `name="owned" value="gog" checked>`, `name="owned" value="epic">`,
		`name="query" value="owned=gog&amp;owned=nintendo&amp;type=game"`)
	const none = `name="owned" value="none"`
	if bare := newClient(t); strings.Contains(bare.get("/library"), none) {
		t.Error("nothing is owned, and the filter is there")
	} else {
		contains(t, "nothing owned, by it", bare.get("/library?owned=none"), none+" checked>")
	}
	if strings.Contains(page, ">Nowhere</a>") {
		t.Error("one owned nowhere is listed")
	}
	page = r.get("/library?owned=none")
	if contains(t, "nowhere", page, ">Nowhere</a>", "Not owned anywhere"); strings.Contains(page, ">Both</a>") {
		t.Error("an owned one is listed")
	}
	// One no longer used stays in the form; one unknown, or for films, is no filter.
	contains(t, "unused", r.get("/library?owned=ubisoft"), `name="owned" value="ubisoft" checked>`)
	for _, q := range []string{"?owned=corner+shop", "?type=movie&owned=gog"} {
		if strings.Contains(r.get("/library"+q), "<span class=\"clip\">Owned on") {
			t.Errorf("%s filters", q)
		}
	}

	page = r.get("/backlog")
	if n := strings.Count(page, `data-hook="play-on"`); n != 2 {
		t.Errorf("%d backlog rows say where they're owned, want 2", n)
	}
}

func TestOwnedLabel(t *testing.T) {
	t.Parallel()
	p := i18n.For("en")
	for want, on := range map[string][]string{
		"Owned on: GOG":                           {"gog"},
		"Owned on: Steam or GOG":                  {"gog", "steam"},
		"Owned on any of 3 stores":                {"gog", "steam", "epic"},
		"Owned on any of 3 stores, or nowhere":    {"gog", "steam", "epic", "none"},
		"Owned on: GOG or Epic Games, or nowhere": {"gog", "epic", "none"},
		"Owned on: GOG, or nowhere":               {"none", "gog"},
		"Not owned anywhere":                      {"none"},
	} {
		if got := ownedLabel(p, on); got != want {
			t.Errorf("%v: %q, want %q", on, got, want)
		}
	}
}

func TestHealthNoStore(t *testing.T) {
	t.Parallel()
	r := newOwnedRig(t)
	pass := func(entry int64, service string) int64 {
		t.Helper()
		id, err := r.st.AddPass(t.Context(), r.u, entry, store.PassInput{Status: "done", Finished: "2024", Service: service})
		r.do(err)
		return id
	}
	service := func(id int64) string {
		t.Helper()
		p, err := r.st.Pass(t.Context(), r.u, id)
		r.do(err)
		return p.Service
	}
	one, also := pass(r.game("One", "gog"), ""), pass(r.game("Also", "epic"), "")
	two := pass(r.game("Two", "gog", "epic"), "")
	pass(r.game("Elsewhere", "gog"), "other")
	unnamed := pass(r.game("Unnamed", "other"), "")

	page := r.get("/health")
	contains(t, "health", page, `href="/health?show=no_store">No store <span class="n">4</span>`, "2 playthroughs of games you own on just one store",
		`action="/passes/`+r.id(one)+`/service"`, `href="/passes/`+r.id(two)+`/edit?back=%2fhealth"`)
	if strings.Contains(page, "Elsewhere") {
		t.Error("one on another store counts as none")
	}
	contains(t, "the check alone", r.get("/health?show=no_store"), `href="/passes/`+r.id(unnamed)+`/edit?`, `/edit?back=%2fhealth%3fshow%3dno_store%26n%3d50"`)

	fill := func(id int64, on string) *httptest.ResponseRecorder {
		return r.req(http.MethodPost, "/passes/"+r.id(id)+"/service", form("service", on, "show", "no_store"))
	}
	w := fill(one, "gog")
	if got := leftToast(t, w); got != "toast.store_filled One" || w.Header().Get("Location") != "/health?show=no_store" || service(one) != "gog" {
		t.Errorf("filled in: toast %q, to %q, on %q", got, w.Header().Get("Location"), service(one))
	}
	if w := fill(one, "gog"); w.Code != http.StatusSeeOther || leftToast(t, w) != "" {
		t.Errorf("pressed twice: %d, toast %q", w.Code, leftToast(t, w))
	}
	if w := fill(two, "steam"); w.Code != http.StatusSeeOther || service(two) != "" {
		t.Errorf("a store it isn't owned on: %d, %q", w.Code, service(two))
	}
	w = r.req(http.MethodPost, "/health/stores", nil)
	if got := leftToast(t, w); got != "toast.stores_filled 1 playthrough" || service(also) != "epic" || service(two) != "" {
		t.Errorf("all filled in: toast %q, %q and %q", got, service(also), service(two))
	}
	if w = r.req(http.MethodPost, "/health/stores", nil); leftToast(t, w) != "" {
		t.Errorf("nothing left: toast %q", leftToast(t, w))
	}
	r.post("/health/dismiss", form("check", "no_store", "a", r.id(two)))
	contains(t, "dismissed", r.get("/health?dismissed=1"), ">Two</a>", `action="/health/restore"`)
}

func TestAssistantSetOwned(t *testing.T) {
	t.Parallel()
	rig := newAssistantRig(t)
	ctx := t.Context()
	game := func(title string) int64 {
		t.Helper()
		id, err := rig.st.AddEntry(ctx, rig.u.ID, store.NewEntry{Type: "game", Title: title})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	owned := func(id int64) string {
		t.Helper()
		o, err := rig.st.OwnedOn(ctx, rig.u.ID, id)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(store.Stores(o), " ")
	}
	keep, tide := game("Lantern Keep"), game("Tidebound")
	twin, twin2 := game("Echo"), game("Echo")
	key := rig.a.s.IDs.Encode
	args := `{"store":"nintendo","titles":["lantern keep","Tidebound","Tidebound","Echo","Nowhere Land"]`
	ok := []string{"not in the library: Nowhere Land", "several games are called Echo:", "entry " + key(twin), "entry " + key(twin2)}
	rig.ok("set_owned", args+`,"dry_run":true}`, append(ok, "would mark Lantern Keep (entry "+key(keep)+") as owned on Nintendo eShop")...)
	if owned(keep) != "" {
		t.Error("a dry run changed something")
	}
	out := rig.ok("set_owned", args+`}`, append(ok, "Marked 2 games as owned on Nintendo eShop", "Owned on: Nintendo eShop")...)
	if owned(keep) != "nintendo" || owned(tide) != "nintendo" || owned(twin) != "" {
		t.Errorf("owned on %q, %q and %q", owned(keep), owned(tide), owned(twin))
	}
	rig.ok("set_owned", args+`}`, "already owned on Nintendo eShop: Tidebound", "Nothing changed.")
	_, action, _ := strings.Cut(out, "Action ")
	action, _, _ = strings.Cut(action, ":")
	rig.ok("undo_action", `{"action_id":"`+action+`"}`, "Undone: Marked 2 games as owned on Nintendo eShop")
	if owned(keep) != "" || owned(tide) != "" {
		t.Error("not undone")
	}
	rig.ok("set_owned", `{"store":"physical","platform":"Switch","entry_ids":["`+key(twin)+`"]}`, "Marked 1 game as owned: Physical copy", "Platform: Switch")
	rig.ok("set_owned", `{"store":"physical","platform":"Switch","entry_ids":["`+key(twin)+`"]}`, "already owned")
	rig.ok("set_owned", `{"store":"physical","entry_ids":["`+key(twin)+`"]}`, "already owned")
	rig.ok("set_owned", `{"store":"physical","platform":"PS5","dry_run":true,"entry_ids":["`+key(twin)+`"]}`, "would change the console of Echo (entry "+key(twin)+") from Switch to PS5")
	rig.ok("set_owned", `{"store":"physical","platform":"PS5","entry_ids":["`+key(twin)+`"]}`, "Platform: PS5")
	rig.ok("start_pass", `{"entry_id":"`+key(twin)+`"}`, "Started Echo")
	if ps, err := rig.st.Passes(ctx, rig.u.ID, twin); err != nil || len(ps) != 1 || ps[0].Service != "physical" || ps[0].Platform != "PS5" {
		t.Errorf("started %+v, %v", ps, err)
	}

	// A playthrough's console, said by the user, stays theirs.
	played := game("Fog Lamp")
	play := func(platform string) {
		t.Helper()
		if _, err := rig.st.AddPass(ctx, rig.u.ID, played, store.PassInput{Status: "done", Service: "physical", Platform: platform}); err != nil {
			t.Fatal(err)
		}
	}
	play("PS5")
	said := `{"store":"physical","platform":"PS5","entry_ids":["` + key(played) + `"]`
	rig.ok("set_owned", said+`,"dry_run":true}`, "would set the console of Fog Lamp (entry "+key(played)+") to PS5")
	rig.ok("set_owned", said+`}`, "Marked 1 game", "Platform: PS5")
	rig.ok("set_owned", said+`}`, "already owned")
	play("A PS4")
	if o, err := rig.st.OwnedOn(ctx, rig.u.ID, played); err != nil || len(o) != 1 || o[0].Platform != "PS5" {
		t.Errorf("after one on another console: %+v, %v", o, err)
	}

	// The first in the library, by its id with another by title; and as
	// many as may be.
	rig.ok("set_owned", `{"store":"gog","titles":["Tidebound"],"entry_ids":["`+key(keep)+`"]}`, "Marked 2 games as owned on GOG")
	rig.ok("set_owned", `{"store":"gog","titles":["x"`+strings.Repeat(`,"x"`, 199)+`]}`, "not in the library: x")

	// One with no console known gets it: nothing is replaced.
	rig.ok("set_owned", `{"store":"physical","entry_ids":["`+key(tide)+`"]}`, "Marked 1 game")
	rig.ok("set_owned", `{"store":"physical","platform":"PS5","dry_run":true,"entry_ids":["`+key(tide)+`"]}`, "would set the console of Tidebound (entry "+key(tide)+") to PS5")

	film, err := rig.st.AddEntry(ctx, rig.u.ID, store.NewEntry{Type: "movie", Title: "Northbound"})
	if err != nil {
		t.Fatal(err)
	}
	for args, want := range map[string]string{
		`{"store":"corner shop","titles":["Echo"]}`: "store must be one of",
		`{"store":"gog"}`: "give 1 to 200 games",
		`{"store":"gog","platform":"PC","titles":["Echo"]}`:                "only for store physical",
		`{"store":"gog","entry_ids":["` + key(film) + `"]}`:                "isn't a game",
		`{"store":"gog","entry_ids":["zzz"]}`:                              "no such entry id",
		`{"store":"gog","titles":["` + strings.Repeat(`x","`, 200) + `"]}`: "give 1 to 200 games",
	} {
		if _, err := rig.call("set_owned", args); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.60s: %v, want %q", args, err, want)
		}
	}
}

// A toast's Undo leaves what another request changed while its own change
// was being saved.
func TestUndoToastAlone(t *testing.T) {
	t.Parallel()
	rig := newAssistantRig(t)
	ctx, u, s := t.Context(), rig.u.ID, rig.a.s
	id, err := rig.st.AddEntry(ctx, u, store.NewEntry{Type: "game", Title: "Lantern Keep"})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(context.WithValue(ctx, reqKey{}, &reqContext{user: rig.u, printer: i18n.For("en")}), http.MethodPost, "/", nil)
	before, err := rig.st.LastChange(ctx, u, id)
	if err != nil {
		t.Fatal(err)
	}
	other := make(chan error, 1)
	toast, err := s.undoToast(r, id, "toast.owned", func(ctx context.Context) error {
		saved := make(chan struct{})
		go func() {
			other <- rig.st.SetBacklog(t.Context(), u, id, true)
			close(saved)
		}()
		select {
		case <-saved:
		case <-time.After(300 * time.Millisecond): // it waits for this one
		}
		return rig.st.SetOwned(ctx, u, id, store.OwnedEdit{Add: []string{"gog"}})
	})
	if err != nil {
		t.Fatal(err)
	}
	if toast.From != before+1 {
		t.Errorf("Undo starts at change %d, want %d", toast.From, before+1)
	}
	if err := <-other; err != nil {
		t.Fatal(err)
	}
	if err := rig.st.UndoChanges(ctx, u, id, toast.From, toast.To); err != nil {
		t.Fatal(err)
	}
	e, err := rig.st.Entry(ctx, u, id)
	if err != nil {
		t.Fatal(err)
	}
	if o, err := rig.st.OwnedOn(ctx, u, id); err != nil || len(o) != 0 || !e.InBacklog {
		t.Errorf("undone: owned %+v, on the backlog %v, %v", o, e.InBacklog, err)
	}
}
