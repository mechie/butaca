package web

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/storesync"
)

// fakeAccount is an account at a store that answers as told.
type fakeAccount struct {
	service string
	asked   func() // called as it's looked up, if set
	err     error  // what connecting or reading it ends with
	games   []storesync.Game
	wishes  []storesync.Wish
	wishErr error
	endErr  error
}

func (f *fakeAccount) Service() string {
	if f.asked != nil {
		f.asked()
	}
	return f.service
}

func (f *fakeAccount) Connect(_ context.Context, input string) (storesync.Credentials, error) {
	if f.err != nil {
		return storesync.Credentials{}, f.err
	}
	if input != "s3cret-key" {
		return storesync.Credentials{}, storesync.ErrInput
	}
	return storesync.Credentials{Name: "moss_lantern", Secret: input}, nil
}

func (f *fakeAccount) Games(context.Context, string, func(string) error) ([]storesync.Game, error) {
	return f.games, f.err
}

func (f *fakeAccount) End(context.Context, string) error { return f.endErr }

// fakeWisher is a fakeAccount whose wishlist can be read.
type fakeWisher struct{ *fakeAccount }

func (f fakeWisher) Wishes(context.Context, string, func(string) error) ([]storesync.Wish, error) {
	return f.wishes, f.wishErr
}

// fakeFile reads a game per line.
type fakeFile struct{}

func (fakeFile) Service() string { return "battlenet" }

func (fakeFile) Read(data []byte) ([]storesync.Game, error) {
	var out []storesync.Game
	for l := range strings.Lines(string(data)) {
		if l = strings.TrimSpace(l); strings.HasPrefix(l, "game ") {
			out = append(out, storesync.Game{ID: l, Name: strings.TrimPrefix(l, "game ")})
		}
	}
	if len(out) == 0 {
		return nil, storesync.ErrInput
	}
	return out, nil
}

func newStoresClient(t *testing.T, opts ...func(*Config)) (c *client, gog, epic *fakeAccount, r *jobs.Runner) {
	t.Helper()
	last := time.Date(2026, 10, 20, 21, 0, 0, 0, time.UTC)
	gog = &fakeAccount{service: "gog", games: []storesync.Game{
		{ID: "1", Name: "Marble Monastery", Minutes: 120, LastPlayed: last},
		{ID: "2", Name: "Lantern Drift", IGDBID: 7010},
		{ID: "3", Name: "Vesper Rail"},
	}}
	epic = &fakeAccount{service: "epic", games: []storesync.Game{{ID: "a", Name: "Vesper Rail"}, {ID: "b", Name: "Copper Canyon"}}}
	c = newApp(t, dbtest.Migrated(t), append(opts, withSources(fakeGames{}), func(cfg *Config) {
		cfg.Stores = &storesync.Syncer{Store: &store.Store{DB: cfg.DB}, Shared: &store.Shared{DB: cfg.DB}, Queue: &jobs.Queue{DB: cfg.DB},
			Accounts: []storesync.Account{fakeWisher{gog}, epic}, Files: []storesync.File{fakeFile{}}, Log: cfg.Log, Now: cfg.Now}
		r = &jobs.Runner{Queue: cfg.Stores.Queue, Handlers: cfg.Stores.Handlers(), Log: cfg.Log}
	})...)
	return c, gog, epic, r
}

// storeRow is a store's row in Settings.
func (c *client) storeRow(service string) string {
	c.t.Helper()
	page := c.get("/settings")
	list := page[strings.Index(page, `data-hook="stores"`):]
	for row := range strings.SplitSeq(list[:strings.Index(list, "</ul>")], "</li>") {
		if strings.Contains(row, `href="/settings/stores/`+service+`"`) {
			return row
		}
	}
	c.t.Fatalf("Settings has no row for %s", service)
	return ""
}

func TestStoreConnect(t *testing.T) {
	t.Parallel()
	c, gog, _, r := newStoresClient(t)
	contains(t, "Steam without a key", c.storeRow("steam"), `id="steam"`, "Steam isn&#39;t set up on this server.")
	contains(t, "not connected", c.storeRow("gog"), ">Connect<")
	contains(t, "a file's store", c.storeRow("battlenet"), ">Import<")

	const path = "/settings/stores/gog"
	page := c.get(path)
	contains(t, "form", page, `action="/settings/stores/gog"`, `name="input"`, " required", "data-paste-send", ">Username or profile link\n", "store-hint", `href="/settings#stores"`)
	lacks(t, "form", page, "/disconnect", "/sync", "data-poll")

	for name, tc := range map[string]struct {
		input string
		err   error
		code  int
		says  string
	}{
		"blank":     {" ", nil, http.StatusUnprocessableEntity, "GOG has no such profile"},
		"refused":   {"wr0ng-key", nil, http.StatusUnprocessableEntity, "GOG has no such profile"},
		"no answer": {"s3cret-key", errors.New("down"), http.StatusBadGateway, "GOG isn&#39;t answering. Try again later."},
	} {
		gog.err = tc.err
		w := c.req(http.MethodPost, path, form("input", tc.input))
		if w.Code != tc.code {
			t.Fatalf("%s: %d, want %d", name, w.Code, tc.code)
		}
		page := w.Body.String()
		contains(t, name, page, `role="alert">`+tc.says+"<", `name="input" value="`+strings.TrimSpace(tc.input)+`"`)
		if got := strings.Contains(page, `class="invalid"`); got != (tc.code == http.StatusUnprocessableEntity) {
			t.Errorf("%s: the field marked invalid = %v", name, got)
		}
	}
	gog.err = nil
	contains(t, "nothing saved", c.storeRow("gog"), ">Connect<")

	if to := c.post(path, form("input", " s3cret-key\n")); to != path {
		t.Errorf("connected, to %q", to)
	}
	contains(t, "syncing", c.storeRow("gog"), "status-backlog", "Syncing…", `data-poll="store-list"`)
	page = c.get(path)
	contains(t, "syncing", page, `data-poll="store-connect store-status store-games"`, "data-fallback", "moss_lantern", "/disconnect")
	lacks(t, "syncing", page, `name="input"`, "/sync", " games", "s3cret-key")

	runJobs(t, r)
	contains(t, "synced", c.storeRow("gog"), "status-done", "3 games")
	lacks(t, "synced", c.storeRow("gog"), ">Connect<", "data-poll")
	page = c.get(path)
	contains(t, "synced", page, "Synced 24 Oct 2026", "moss_lantern", `action="/settings/stores/gog/sync"`, "3 not in your library", `href="/inbox?show=unplayed&amp;store=gog"`, "Disconnect")
	lacks(t, "synced", page, `name="input"`, "data-poll", "in your library</a>\n    <a", "/library?type=game", "s3cret-key")

	if to := c.post(path+"/sync", nil); to != path {
		t.Errorf("Sync now, to %q", to)
	}
	contains(t, "syncing again", c.get(path), "data-poll", "3 not in your library")

	// A form sent from a page left open says what's wrong over the account.
	if w := c.req(http.MethodPost, path, form("input", "wr0ng-key")); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `name="input"`) {
		t.Errorf("refused while connected: %d", w.Code)
	}

	if to := c.post(path+"/disconnect", nil); to != "/settings#stores" {
		t.Errorf("disconnected, to %q", to)
	}
	contains(t, "disconnected", c.storeRow("gog"), ">Connect<")
}

// Disconnecting works whatever the store says, and tells when a sign-in
// may go on there.
func TestStoreDisconnectEnds(t *testing.T) {
	t.Parallel()
	for want, err := range map[string]error{"toast.store_disconnected": nil, "toast.store_not_ended": errors.New("down")} {
		c, _, epic, _ := newStoresClient(t)
		epic.endErr = err
		c.post("/settings/stores/epic", form("input", "s3cret-key"))
		// Sent again, as its answer was lost, it still says so.
		key := form("once", c.key("/settings/stores/epic", "/settings/stores/epic/disconnect"))
		for range 2 {
			v := toastValues(t, c.req(http.MethodPost, "/settings/stores/epic/disconnect", key))
			if v.Get("m") != want || v.Get("t") != "Epic Games" {
				t.Errorf("ending it: %v, toast %v", err, v)
			}
		}
		contains(t, want, c.storeRow("epic"), ">Connect<")
	}
	// Each says where to end it by hand, for long enough to read it.
	for service, f := range storeForms {
		if m := (toast{Msg: f.NotEnded}); f.NotEnded != "" && (!slices.Contains(toastMessages, m.Msg) || !m.Stays()) {
			t.Errorf("%s: no toast %q that stays", service, f.NotEnded)
		}
	}
	if !(toast{Msg: "toast.store_not_ended"}).Stays() || (toast{Msg: "toast.store_disconnected"}).Stays() {
		t.Error("the wrong toasts stay")
	}
	if storeForms["itch"].NotEnded != "toast.store_not_revoked" {
		t.Error("itch.io's access isn't a session to sign out of")
	}
}

// What a store's form says is no secret is what backups keep: only the
// others need connecting again after a restore.
func TestBackupsKeepWhatIsNoSecret(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	d := dbtest.Migrated(t)
	st := &store.Store{DB: d}
	u, err := (&store.Shared{DB: d}).EnsureUser(ctx, "alex@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, service := range store.Services {
		if service != store.ServiceSteam {
			if err := st.ConnectStore(ctx, u.ID, service, "alex", "s3cret-key"); err != nil {
				t.Fatal(err)
			}
		}
	}
	path, err := db.Snapshot(ctx, d, t.TempDir(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	snap, err := db.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer snap.Close()
	accounts, err := (&store.Store{DB: snap}).StoreAccounts(ctx, u.ID)
	if err != nil || len(accounts) < 4 {
		t.Fatalf("%d accounts, %v", len(accounts), err)
	}
	for _, a := range accounts {
		if public := storeForms[a.Service].Shown; !a.Connected || a.SignedOut == public {
			t.Errorf("%s: its form says it's no secret: %v; the backup has %+v", a.Service, public, a)
		}
	}
}

func TestStoreStates(t *testing.T) {
	t.Parallel()
	c, gog, _, r := newStoresClient(t)
	const path = "/settings/stores/gog"
	c.post(path, form("input", "s3cret-key"))
	runJobs(t, r)
	for _, tc := range []struct {
		name       string
		err        error
		class, row string
		page       []string
		lacks      []string
	}{
		{"failed", errors.New("down"), "status-paused", "Last sync failed", []string{"Synced 24 Oct 2026", "/gog/sync"}, []string{`name="input"`, `role="alert"`}},
		{"private", storesync.ErrPrivate, "status-failed", "Private profile", []string{"Synced 24 Oct 2026", "/gog/sync", `href="https://www.gog.com/account/settings/privacy" target="_blank"`}, []string{`name="input"`, `role="alert"`}},
		{"signed out", storesync.ErrSignedOut, "status-failed", "No longer connected", []string{`role="alert">GOG no longer has this profile<`, `name="input"`, "Synced 24 Oct 2026"}, []string{"/gog/sync"}},
	} {
		gog.err = tc.err
		c.post(path+"/sync", nil)
		runJobs(t, r)
		contains(t, tc.name, c.storeRow("gog"), tc.class, tc.row)
		page := c.get(path)
		contains(t, tc.name, page, append(tc.page, tc.class, "3 not in your library", "/disconnect")...)
		lacks(t, tc.name, page, append(tc.lacks, "data-poll")...)
	}

	// Signed out, the inbox says so; not on tabs that have no games.
	const notice = `href="/settings/stores/gog" data-hook="signed-out"`
	for _, p := range []string{"/inbox", "/inbox?show=played", "/inbox?show=unplayed"} {
		contains(t, p, c.get(p), notice, "GOG no longer has this profile")
	}
	lacks(t, "upcoming", c.get("/inbox?show=coming"), notice)
	if w := c.req(http.MethodPost, path, form("input", "wr0ng-key")); strings.Contains(w.Body.String(), "GOG no longer has this profile") {
		t.Error("a refused form says both what's wrong and that it's signed out")
	}

	// Signed in again.
	gog.err = nil
	c.post(path, form("input", "s3cret-key"))
	runJobs(t, r)
	contains(t, "signed in again", c.storeRow("gog"), "3 games")
	lacks(t, "signed in again", c.get("/inbox"), notice)

	gog.games = nil
	c.post(path+"/sync", nil)
	runJobs(t, r)
	contains(t, "an empty account", c.get(path), "0 games")
}

func TestStoreImport(t *testing.T) {
	t.Parallel()
	c, _, _, _ := newStoresClient(t)
	const path = "/settings/stores/battlenet"
	page := c.get(path)
	contains(t, "form", page, `enctype="multipart/form-data"`, `type="file" name="file" multiple`, ">Import<")
	lacks(t, "form", page, "Import again", " required", "/disconnect")

	send := func(input string, files ...string) *httptest.ResponseRecorder {
		t.Helper()
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		mw.WriteField("input", input)
		for i, f := range files {
			fw, err := mw.CreateFormFile("file", fmt.Sprintf("games-%d.json", i))
			if err != nil {
				t.Fatal(err)
			}
			fw.Write([]byte(f))
		}
		mw.Close()
		req := httptest.NewRequest(http.MethodPost, "https://butaca.example.ts.net"+path, &body)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set(loginHeader, c.login)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		w := httptest.NewRecorder()
		c.h.ServeHTTP(w, req)
		return w
	}
	for name, w := range map[string]*httptest.ResponseRecorder{"nothing": send(""), "another page": send("nonsense-page", "more")} {
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: %d", name, w.Code)
		}
		contains(t, name, w.Body.String(), `role="alert">No games in that.`, `class="invalid"`)
		lacks(t, name, w.Body.String(), "nonsense-page")
	}
	if w := send("game Ember Siege", "game Frost Ladder", "game Tin Regent"); w.Code != http.StatusSeeOther || w.Header().Get("Location") != path {
		t.Fatalf("import: %d to %q", w.Code, w.Header().Get("Location"))
	}
	contains(t, "imported", c.storeRow("battlenet"), "status-done", "Imported 24 Oct 2026")
	page = c.get(path)
	contains(t, "imported", page, "3 not in your library", "Import again", ">Remove<", `name="input"`)
	lacks(t, "imported", page, "/battlenet/sync")
	if w := c.req(http.MethodPost, path+"/sync", nil); w.Code != http.StatusNotFound {
		t.Errorf("syncing a file: %d", w.Code)
	}
	c.post(path+"/disconnect", nil)
	contains(t, "removed", c.storeRow("battlenet"), ">Import<")
}

// Games that came in an export, without the account they're from, can be
// removed, or the account connected.
func TestStoreImportedAccount(t *testing.T) {
	t.Parallel()
	d := dbtest.Migrated(t)
	c := newApp(t, d, func(cfg *Config) {
		cfg.Stores = &storesync.Syncer{Store: &store.Store{DB: cfg.DB}, Shared: &store.Shared{DB: cfg.DB}, Queue: &jobs.Queue{DB: cfg.DB},
			Accounts: []storesync.Account{&fakeAccount{service: "gog"}}, Log: cfg.Log, Now: cfg.Now}
	})
	c.get("/settings")
	if err := (&store.Store{DB: d}).ImportStoreGames(t.Context(), 1, "gog", []store.StoreOwned{{ID: "1", Name: "Vesper Rail"}}, time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	const path = "/settings/stores/gog"
	page := c.get(path)
	contains(t, "before", page, "Imported 24 Oct 2026", `name="input"`, path+"/disconnect", "1 not in your library")
	lacks(t, "before", page, path+"/sync")
	c.post(path, form("input", "s3cret-key"))
	page = c.get(path)
	contains(t, "connected", page, "moss_lantern", path+"/disconnect")
	lacks(t, "connected", page, `name="input"`)
}

// Without IGDB, a game it was matched to is still added with every copy.
func TestStoreGamesWithoutIGDB(t *testing.T) {
	t.Parallel()
	d := dbtest.Migrated(t)
	c := newApp(t, d, func(cfg *Config) {
		cfg.Stores = &storesync.Syncer{Store: &store.Store{DB: cfg.DB}, Shared: &store.Shared{DB: cfg.DB}, Queue: &jobs.Queue{DB: cfg.DB},
			Accounts: []storesync.Account{&fakeAccount{service: "gog"}}, Log: cfg.Log, Now: cfg.Now}
	})
	c.get("/settings")
	s := &store.Store{DB: d}
	if err := s.ImportStoreGames(t.Context(), 1, "gog", []store.StoreOwned{{ID: "1", Name: "Vesper Rail", IGDBID: 7010}, {ID: "2", Name: "Vesper Rail Gold", IGDBID: 7010}}, time.Date(2026, 10, 24, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	games, err := s.UntrackedGames(t.Context(), 1, "")
	if err != nil || len(games) != 1 {
		t.Fatalf("%d games, %v", len(games), err)
	}
	page := c.get("/inbox?show=unplayed&store=gog&q=vesper")
	if list := page[strings.Index(page, `id="games-list"`):]; !strings.Contains(list, `class="chip removable" href="/inbox?`) || !strings.Contains(list, "q=vesper") {
		t.Error("the store's chip isn't drawn with the list")
	}

	// Ignored, it's still one the user has.
	id := "/inbox/games/" + c.ids.Encode(games[0].ID)
	c.post(id+"/ignore", form("ignore", "1"))
	contains(t, "all ignored", c.get("/settings/stores/gog"), "1 game<")
	c.post(id+"/ignore", form("ignore", "0"))

	c.post(id+"/track", form("then", "backlog"))
	if games, err := s.UntrackedGames(t.Context(), 1, ""); err != nil || len(games) != 0 {
		t.Errorf("still offered: %+v, %v", games, err)
	}
}

// A setting still being saved as its page is left gives way to a newer one
// (app.js): one that waits for the database isn't saved once the browser
// has given it up.
func TestSettingGivenUp(t *testing.T) {
	c, gog, _, runner := newStoresClient(t)
	c.post("/settings/stores/gog", form("input", "s3cret-key"))
	const page, ticked = "/settings/stores/gog", `name="wishlist" value="1" checked`
	taken := make(chan *sql.Tx, 1)
	gog.asked = sync.OnceFunc(func() { // the request has got to the save
		tx, err := runner.Queue.DB.BeginTx(t.Context(), nil)
		if err != nil {
			t.Error(err)
		}
		taken <- tx
	})
	ctx, giveUp := context.WithCancel(t.Context())
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "https://butaca.example.ts.net"+page+"/wishlist", strings.NewReader("wishlist=1"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set(loginHeader, c.login)
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.h.ServeHTTP(httptest.NewRecorder(), r)
	}()
	tx := <-taken
	if tx == nil {
		t.FailNow()
	}
	defer tx.Rollback()
	select {
	case <-done:
		t.Fatal("it didn't wait for the database")
	case <-time.After(200 * time.Millisecond):
	}
	giveUp()
	select {
	case <-done: // while the database is still taken
	case <-time.After(4 * time.Second):
		t.Error("it still waits for the database")
	}
	tx.Rollback()
	lacks(t, "given up", c.get(page), ticked)
	c.post(page+"/wishlist", form("wishlist", "1"))
	contains(t, "saved", c.get(page), ticked)
}

func TestStoreUnknown(t *testing.T) {
	t.Parallel()
	c, _, _, _ := newStoresClient(t)
	none := newApp(t, dbtest.Migrated(t))
	for _, x := range []struct {
		c                     *client
		method, path, service string
	}{
		{c, http.MethodGet, "", "itch"}, {c, http.MethodPost, "", "itch"}, {c, http.MethodPost, "/sync", "itch"}, {c, http.MethodPost, "/disconnect", "itch"},
		{c, http.MethodPost, "", "steam"}, {c, http.MethodGet, "", "nonsense"},
		{none, http.MethodGet, "", "gog"}, {none, http.MethodPost, "", "gog"}, {none, http.MethodPost, "/sync", "gog"}, {none, http.MethodPost, "/disconnect", "gog"},
	} {
		if w := x.c.req(x.method, "/settings/stores/"+x.service+x.path, form("input", "s3cret-key")); w.Code != http.StatusNotFound {
			t.Errorf("%s %s%s: %d, want 404", x.method, x.service, x.path, w.Code)
		}
	}
	contains(t, "Steam's page without a key", none.get("/settings/stores/steam"), "Steam isn&#39;t set up on this server.")
}

// A store with no words of its own asks for an account, and what's typed
// may be a secret.
func TestStorePlainForm(t *testing.T) {
	t.Parallel()
	humble := &fakeAccount{service: "humble"}
	var r *jobs.Runner
	c := newApp(t, dbtest.Migrated(t), func(cfg *Config) {
		cfg.Stores = &storesync.Syncer{Store: &store.Store{DB: cfg.DB}, Shared: &store.Shared{DB: cfg.DB}, Queue: &jobs.Queue{DB: cfg.DB},
			Accounts: []storesync.Account{humble}, Log: cfg.Log, Now: cfg.Now}
		r = &jobs.Runner{Queue: cfg.Stores.Queue, Handlers: cfg.Stores.Handlers(), Log: cfg.Log}
	})
	const path = "/settings/stores/humble"
	page := c.get(path)
	contains(t, "form", page, ">Account\n", "data-paste-send")
	lacks(t, "form", page, "store-hint", `target="_blank"`)
	w := c.req(http.MethodPost, path, form("input", "wr0ng-key"))
	contains(t, "refused", w.Body.String(), "Humble doesn&#39;t take that")
	lacks(t, "refused", w.Body.String(), "wr0ng-key")
	humble.err = errors.New("down")
	lacks(t, "no answer", c.req(http.MethodPost, path, form("input", "s3cret-key")).Body.String(), "s3cret-key")
	humble.err = nil
	c.post(path, form("input", "s3cret-key"))
	humble.err = storesync.ErrSignedOut
	runJobs(t, r)
	contains(t, "signed out", c.get(path), `role="alert">You&#39;re signed out of Humble<`)
}

// A store's own words and links take the place of the plain ones.
func TestStoreFormWords(t *testing.T) {
	t.Parallel()
	p := i18n.For("en")
	f := storeForm{Label: "settings.data", Hint: "settings.about", Privacy: "https://gog.example/privacy", Area: true,
		Open: []storeLink{{URL: "https://gog.example/a"}, {URL: "https://gog.example/b", Label: "settings.title"}}}
	got := f.fields(p, "GOG", false, "typed")
	if got.Label != "Your data" || got.Hint != "About" || got.Privacy != f.Privacy || !got.Area || got.File || got.Action != "stores.connect" ||
		got.Open[0].Label != "Open GOG" || got.Open[1].Label != "Settings" {
		t.Errorf("fields: %+v", got)
	}
	if got.Value != "" {
		t.Errorf("a secret comes back: %q", got.Value)
	}
	if got.Sends {
		t.Error("a form with two pages to paste is sent after the first")
	}
	f.Shown, f.Open = true, f.Open[:1]
	if got := f.fields(p, "GOG", true, "typed"); got.Value != "typed" || !got.Sends || !got.File || got.Action != "import.action" {
		t.Errorf("fields: %+v", got)
	}
}

func TestStoreInboxGrows(t *testing.T) {
	t.Parallel()
	c, _, _, r := newStoresClient(t, func(cfg *Config) { cfg.ListBatch = 1 })
	c.post("/settings/stores/epic", form("input", "s3cret-key"))
	runJobs(t, r)
	contains(t, "Epic's", c.get("/inbox?show=unplayed&store=epic"), `href="/inbox?n=2&amp;show=unplayed&amp;store=epic" data-grow="1"`)
	contains(t, "all", c.get("/inbox?show=unplayed"), `href="/inbox?n=2&amp;show=unplayed" data-grow="1"`)
}

var gameForm = regexp.MustCompile(`action="(/inbox/games/[a-z2-7]+)/track"`)

func TestStoreInbox(t *testing.T) {
	t.Parallel()
	c, _, _, r := newStoresClient(t)
	lacks(t, "no store", c.get("/inbox"), `href="/inbox?show=played"`)
	c.post("/settings/stores/gog", form("input", "s3cret-key"))
	c.post("/settings/stores/epic", form("input", "s3cret-key"))
	runJobs(t, r)

	page := c.get("/inbox")
	contains(t, "all", page, "Games you&#39;ve played", "Marble Monastery", "Games <span class=\"n\">1</span>")
	lacks(t, "all", page, "Vesper Rail", "Copper Canyon")
	played := c.get("/inbox?show=played")
	contains(t, "played", played, "Marble Monastery", "2h", "last played 20 Oct 2026", `title="GOG"`)
	lacks(t, "played", played, "Vesper Rail", `show=wishlist`)

	others := c.get("/inbox?show=unplayed")
	contains(t, "others", others, "3 games", "Lantern Drift", "Copper Canyon", "owned-games", `Others <span class="n">3</span>`)
	if n := strings.Count(others, "Vesper Rail</span>"); n != 1 {
		t.Errorf("a game on two stores has %d rows", n)
	}
	lacks(t, "others", others, "Marble Monastery", "chip removable")

	ofEpic := c.get("/inbox?show=unplayed&store=epic&q=e")
	contains(t, "Epic's", ofEpic, "2 games", "Copper Canyon", "Vesper Rail", `class="chip removable" href="/inbox?q=e&amp;show=unplayed"`,
		`name="store" value="epic"`, `href="/inbox?show=played&amp;store=epic"`, `Played <span class="n">0</span>`, `Games <span class="n">1</span>`)
	lacks(t, "Epic's", ofEpic, "Lantern Drift")
	contains(t, "nothing played there", c.get("/inbox?show=played&store=epic"), "Nothing matches.", "chip removable")
	contains(t, "All has every store's", c.get("/inbox?store=epic"), "Marble Monastery")
	contains(t, "an unknown store", c.get("/inbox?show=unplayed&store=nonsense"), "3 games")

	row := func(page, name string) string {
		t.Helper()
		for li := range strings.SplitSeq(page, "<li ") {
			if strings.Contains(li, ">"+name+"<") {
				return gameForm.FindStringSubmatch(li)[1]
			}
		}
		t.Fatalf("no row for %s", name)
		return ""
	}

	// Backlog in one tap, on the page it was tapped on.
	drift := row(others, "Lantern Drift")
	if to := c.post(drift+"/track", form("then", "backlog", "show", "unplayed", "store", "gog", "q", "la")); to != "/inbox?q=la&show=unplayed&store=gog" {
		t.Errorf("backlog went to %q", to)
	}
	contains(t, "backlog", c.get("/backlog"), "Lantern Drift")
	contains(t, "tracked", c.get("/settings/stores/gog"), "1 in your library", `href="/library?type=game&amp;owned=gog"`, "2 not in your library")

	// Finished: the store, its hours and the day last played.
	to := c.post(row(played, "Marble Monastery")+"/track", form("then", "done"))
	if !strings.HasSuffix(to, "/log?date=2026-10-20&hours=2&service=gog&status=done") {
		t.Errorf("finished went to %q", to)
	}
	// On two stores, played on neither: no store to fill in.
	vesper := row(others, "Vesper Rail")
	robin := c.as(robin)
	for _, p := range []string{"/track", "/ignore"} {
		if w := robin.req(http.MethodPost, vesper+p, form("then", "start")); w.Code != http.StatusNotFound {
			t.Errorf("robin's %s: %d", p, w.Code)
		}
	}
	if w := c.req(http.MethodPost, vesper+"/track", form("then", "nonsense")); w.Code != http.StatusNotFound {
		t.Errorf("bad then: %d", w.Code)
	}
	if to := c.post(vesper+"/ignore", form("ignore", "1", "show", "unplayed")); to != "/inbox?show=unplayed" {
		t.Errorf("ignore went to %q", to)
	}
	lacks(t, "others after ignoring", c.get("/inbox?show=unplayed"), "Vesper Rail")
	for _, v := range []string{"", "&store=gog", "&store=epic"} {
		contains(t, "ignored"+v, c.get("/inbox?show=ignored"+v), "Vesper Rail", `value="0"`)
	}
	c.post(vesper+"/ignore", form("ignore", "0", "show", "ignored"))
	if to := c.post(vesper+"/track", form("then", "start")); strings.Contains(to, "?") {
		t.Errorf("start went to %q", to)
	}
	lacks(t, "started", c.get("/backlog"), "Vesper Rail")
	if to := c.post(row(others, "Copper Canyon")+"/track", form("then", "start")); !strings.HasSuffix(to, "/start?service=epic") {
		t.Errorf("never played, on one store: start went to %q", to)
	}
	// Tracked by now: on to the same entry.
	if again := c.post(vesper+"/track", form("then", "start")); !strings.HasPrefix(again, "/entries/") {
		t.Errorf("tracking again went to %q", again)
	}
}

func TestStoresListedByName(t *testing.T) {
	t.Parallel()
	c := newApp(t, dbtest.Migrated(t), func(cfg *Config) {
		cfg.Stores = &storesync.Syncer{Store: &store.Store{DB: cfg.DB}, Shared: &store.Shared{DB: cfg.DB}, Queue: &jobs.Queue{DB: cfg.DB}, Log: cfg.Log,
			Accounts: []storesync.Account{&fakeAccount{service: "gog"}, &fakeAccount{service: "epic"}, &fakeAccount{service: "itch"}}, Files: []storesync.File{fakeFile{}}}
	})
	var got []string
	for _, m := range regexp.MustCompile(`class="title" href="/settings/stores/(\w+)"`).FindAllStringSubmatch(c.get("/settings"), -1) {
		got = append(got, m[1])
	}
	if want := []string{"battlenet", "epic", "gog", "itch", "steam"}; !slices.Equal(got, want) {
		t.Errorf("listed %q, want %q", got, want)
	}
}
