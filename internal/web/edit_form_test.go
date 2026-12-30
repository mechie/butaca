package web

import (
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
)

var wasRE = regexp.MustCompile(`name="was" value="([^"]*)"`)

// stale opens the edit form at path, as a tab left open would hold it:
// what saving it untouched sends.
func (c *client) stale(path string) url.Values {
	c.t.Helper()
	return c.formIn(c.get(path))
}

// formIn is stale's form, from its page.
func (c *client) formIn(page string) url.Values {
	c.t.Helper()
	m := wasRE.FindStringSubmatch(page)
	if m == nil {
		c.t.Fatal("no form that carries what it was filled with")
	}
	was := html.UnescapeString(m[1])
	f := url.Values{}
	if err := json.Unmarshal([]byte(was), &f); err != nil {
		c.t.Fatal(err)
	}
	f.Set("was", was)
	return f
}

func with(f url.Values, kv ...string) url.Values {
	out := url.Values{}
	for k, v := range f {
		out[k] = v
	}
	for k, v := range form(kv...) {
		out[k] = v
	}
	return out
}

// want checks what the edit form at path now shows, but for was.
func (c *client) want(path string, want url.Values) {
	c.t.Helper()
	got := c.stale(path)
	got.Del("was")
	for k, v := range got {
		if v[0] == "" {
			got.Del(k)
		}
	}
	if !reflect.DeepEqual(got, want) {
		c.t.Errorf("%s shows\n%v, want\n%v", path, got, want)
	}
}

func TestStaleForms(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := strings.TrimSuffix(c.post("/add", form("type", "game", "title", "Dune Drift", "then", "start")), "/start")
	c.post(e+"/log", form("status", "in_progress", "started_y", "2026", "started_m", "10", "companions", "Sam",
		"platform", "PC", "notes", "Slow start.\nThen not."))
	finish := regexp.MustCompile(`/passes/(` + idRE + `)/finish`).FindString(c.get("/"))
	pass := strings.TrimSuffix(finish, "/finish") + "/edit"

	c.post(pass, with(c.stale(pass), "ongoing", "1"))
	old, sheet := c.stale(pass), c.stale(finish)
	c.post(pass, with(old, "score", "8", "companions", "Sam, Jordan", "hours", "3.5", "started_d", "4"))
	now := form("status", "in_progress", "ongoing", "1", "started_y", "2026", "started_m", "10", "started_d", "4", "score", "8",
		"companions", "Jordan, Sam", "hours", "3.5", "platform", "PC", "notes", "Slow start.\nThen not.")
	c.want(pass, now)

	// Untouched, as a browser sends it, it changes nothing.
	c.post(pass, with(old, "notes", "Slow start.\r\nThen not.", "companions", " Sam "))
	c.want(pass, now)

	// What it changes is saved, and only that; clearing counts.
	f := with(old, "progress", "Act 2", "platform", "")
	f.Del("ongoing")
	c.post(pass, f)
	now.Set("progress", "Act 2")
	now.Del("platform")
	now.Del("ongoing")
	c.want(pass, now)

	// Refused for what changed elsewhere, it shows both and can be put right.
	w := c.req(http.MethodPost, pass, with(old, "finished_y", "2026", "finished_m", "10", "finished_d", "3"))
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("finishing before the new start: %d", w.Code)
	}
	contains(t, "refused form", w.Body.String(), `name="started_d" value="4"`, `name="finished_d" value="3"`, `name="hours" value="3.5"`)
	again := url.Values{}
	if err := json.Unmarshal([]byte(html.UnescapeString(wasRE.FindStringSubmatch(w.Body.String())[1])), &again); err != nil {
		t.Fatal(err)
	}
	if again.Get("started_d") != "4" || again.Has("finished_d") {
		t.Errorf("the refused form was filled with %v", again)
	}

	// The done sheet's Enter sends the score it shows: none, 0.
	if sheet.Get("score") != "0" || sheet.Get("finished") == "" {
		t.Errorf("the done sheet was filled with %v", sheet)
	}
	// A date typed into a refused one is still a change when it's sent again.
	w = c.req(http.MethodPost, finish, with(sheet, "finished", "2026-10-20", "score", "11"))
	refused := form("finished", "2026-10-20", "was", html.UnescapeString(wasRE.FindStringSubmatch(w.Body.String())[1]))
	c.post(finish, with(sheet, "notes", "Good."))
	c.post(finish, refused)
	now.Set("status", "done")
	now.Set("notes", "Good.")
	now["finished_y"], now["finished_m"], now["finished_d"] = []string{"2026"}, []string{"10"}, []string{"20"}
	c.want(pass, now)

	// Finished elsewhere meanwhile, the date it opened on is no change.
	c.post(finish, with(sheet, "notes", "Great."))
	now.Set("notes", "Great.")
	c.want(pass, now)

	// An entry, a person and a collection.
	e = c.post("/add", form("type", "movie", "title", "Northbound", "then", "none"))
	old = c.stale(e + "/edit")
	c.post(e+"/edit", with(old, "title", "Northbound II", "genre", "drama", "release_y", "2020"))
	c.post(e+"/edit", with(old, "notes", "Twice."))
	c.want(e+"/edit", form("title", "Northbound II", "type", "movie", "genre", "drama", "release_y", "2020", "notes", "Twice."))

	p := c.post("/people", form("name", "Alex"))
	old = c.stale(p + "?edit=1")
	c.post(p+"/edit", with(old, "aliases", "Al, Lex"))
	c.post(p+"/edit", with(old, "name", "Alexis"))
	c.want(p+"?edit=1", form("name", "Alexis", "aliases", "Al, Lex"))

	col := c.post("/collections", form("name", "Rainy days", "kind", "custom"))
	old = c.stale(col + "?edit=1")
	c.post(col+"/edit", with(old, "notes", "For Sundays."))
	c.post(col+"/edit", with(old, "name", "Rainy Sundays"))
	c.want(col+"?edit=1", form("name", "Rainy Sundays", "kind", "custom", "notes", "For Sundays."))
}

// A name that reads as two people stays one while it's left alone.
func TestFormsKeepCompanions(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := strings.TrimSuffix(c.post("/add", form("type", "movie", "title", "Northbound", "then", "start")), "/start")
	c.post(e+"/log", form("status", "in_progress", "companions", "Sam"))
	sam := regexp.MustCompile(`/people/` + idRE).FindString(c.get("/people"))
	c.post(sam+"/edit", form("name", "Sam & Jo"))
	finish := regexp.MustCompile(`/passes/(` + idRE + `)/finish`).FindString(c.get("/"))
	pass := strings.TrimSuffix(finish, "/finish") + "/edit"

	if w := c.req(http.MethodPost, finish, with(c.stale(finish), "finished", "")); w.Code != http.StatusUnprocessableEntity {
		t.Errorf("finishing on no date: %d", w.Code)
	}
	c.post(pass, with(c.stale(pass), "notes", "Good."))
	c.post(finish, with(c.stale(finish), "finished", "2026-10-24"))
	w := c.req(http.MethodPost, finish, c.stale(finish))
	if v := toastValues(t, w); v.Get("s") != "with Sam & Jo" {
		t.Errorf("done toast %v", v)
	}
	c.post(finish, form("finished", "2026-10-24", "score", "8"))
	if got := c.stale(pass).Get("companions"); got != "Sam & Jo" {
		t.Errorf("with %q", got)
	}
}

// A format picked in a form stays picked when it's refused, though no pass
// has it by then.
func TestRefusedFormKeepsFormat(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := strings.TrimSuffix(c.post("/add", form("type", "book", "title", "Paper Tides", "then", "start")), "/start")
	c.post(e+"/log", form("status", "in_progress"))
	pass := regexp.MustCompile(`/passes/`+idRE).FindString(c.get("/")) + "/edit"

	w := c.req(http.MethodPost, pass, with(c.stale(pass), "format", "zine", "hours", "x"))
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bad hours: %d", w.Code)
	}
	contains(t, "the refused form", w.Body.String(), `name="format" value="zine" checked`)
	if n := strings.Count(w.Body.String(), `name="format" value="zine"`); n != 1 {
		t.Errorf("the format is offered %d times", n)
	}
	c.post(pass, with(c.stale(pass), "format", "ebook"))
	if n := strings.Count(c.get(pass), `name="format" value="ebook"`); n != 1 {
		t.Errorf("a usual format is offered %d times", n)
	}
}

// Refused for its image, a form shows what changed elsewhere too.
func TestRefusedImageKeepsChanges(t *testing.T) {
	t.Parallel()
	c, _, _ := newImagesClient(t)
	entry := strings.TrimSuffix(c.post("/add", form("type", "movie", "title", "Glass Orchard", "then", "start")), "/start")
	person := c.post("/people", form("name", "Jo"))
	for path, typed := range map[string]string{entry + "/edit": "title", person + "?edit=1": "name"} {
		old := c.stale(path)
		save := strings.TrimSuffix(strings.TrimSuffix(path, "?edit=1"), "/edit") + "/edit"
		c.post(save, with(old, "notes", "From the phone."))
		fields := map[string]string{typed: "Renamed"}
		for k := range old {
			if k != typed {
				fields[k] = old.Get(k)
			}
		}
		w := c.upload(save, fields, []byte("not an image"))
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s with a bad image: %d", save, w.Code)
		}
		contains(t, "the refused form", w.Body.String(), "From the phone.</textarea>", `value="Renamed"`)
		if now := c.stale(path); now.Get(typed) != old.Get(typed) || now.Get("notes") != "From the phone." {
			t.Errorf("%s saved %v", save, now)
		}
	}
}

// An image that can't be stored takes the rest of its form's save with it.
func TestImageSavesWithItsForm(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	conn := dbtest.Migrated(t)
	c := newApp(t, conn, withCovers(dir))
	entry := strings.TrimSuffix(c.post("/add", form("type", "movie", "title", "Glass Orchard", "then", "start")), "/start")
	person := c.post("/people", form("name", "Jo"))
	if _, err := conn.Exec(`
		CREATE TRIGGER no_cover BEFORE UPDATE OF cover_path ON works BEGIN SELECT RAISE(ABORT, 'no'); END;
		CREATE TRIGGER no_photo BEFORE UPDATE OF photo_path ON people BEGIN SELECT RAISE(ABORT, 'no'); END`); err != nil {
		t.Fatal(err)
	}
	for path, fields := range map[string]map[string]string{
		entry:  {"title": "Renamed", "type": "movie", "image_frame": "0 0 1 1"},
		person: {"name": "Renamed", "image_frame": "0 0 1 1"},
	} {
		if w := c.upload(path+"/edit", fields, testJPEG(t, 90, 60)); w.Code != http.StatusInternalServerError {
			t.Errorf("%s: %d", path, w.Code)
		}
		if strings.Contains(c.get(path), "Renamed") {
			t.Errorf("%s was renamed", path)
		}
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Errorf("images left: %v, %v", files, err)
	}
}

// A game's completion cleared in a save that's refused is still cleared by
// the next: the page sends the radios it has checked, or else the empty
// field after them.
func TestFormsClearCompletion(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := strings.TrimSuffix(c.post("/add", form("type", "game", "title", "Tin Harbour", "then", "start")), "/start")
	c.post(e+"/log", form("status", "in_progress", "completion", "beaten"))
	finish := regexp.MustCompile(`/passes/(` + idRE + `)/finish`).FindString(c.get("/"))
	pass := strings.TrimSuffix(finish, "/finish") + "/edit"
	const none = `<input type="hidden" name="completion" value="">`

	for _, path := range []string{pass, finish} {
		c.post(pass, with(c.stale(pass), "completion", "beaten"))
		if strings.Contains(c.get(path), none) {
			t.Errorf("%s sends no completion beside the one it has", path)
		}
		sent := with(c.stale(path), "completion", "", "hours", "x")
		w := c.req(http.MethodPost, path, sent)
		if w.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s with bad hours: %d", path, w.Code)
		}
		contains(t, "the refused form", w.Body.String(), none)
		c.post(path, with(sent, "hours", "", "was", html.UnescapeString(wasRE.FindStringSubmatch(w.Body.String())[1])))
		if got := c.stale(pass).Get("completion"); got != "" {
			t.Errorf("%s left it %q", path, got)
		}
		// One picked comes before the empty field.
		again := c.stale(path)
		again["completion"] = []string{"endless", ""}
		c.post(path, again)
		if got := c.stale(pass).Get("completion"); got != "endless" {
			t.Errorf("%s picked: %q", path, got)
		}
	}
}

// The done sheet opens on today whatever date the pass has, and left alone
// it keeps a date given elsewhere since, also when it's sent twice.
func TestDoneSheetDate(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := strings.TrimSuffix(c.post("/add", form("type", "movie", "title", "Northbound", "then", "start")), "/start")
	c.post(e+"/log", form("status", "in_progress", "finished_y", "2026", "finished_m", "3"))
	finish := regexp.MustCompile(`/passes/(` + idRE + `)/finish`).FindString(c.get("/"))
	pass := strings.TrimSuffix(finish, "/finish") + "/edit"
	const today = `name="finished" value="2026-10-24"`

	contains(t, "the sheet", c.get(finish), today)
	sheet := c.stale(finish)
	c.post(pass, with(c.stale(pass), "status", "done", "finished_m", "5"))
	w := c.req(http.MethodPost, finish, with(sheet, "score", "11"))
	contains(t, "the refused sheet", w.Body.String(), today)
	c.post(finish, with(sheet, "was", html.UnescapeString(wasRE.FindStringSubmatch(w.Body.String())[1])))
	c.want(pass, form("status", "done", "finished_y", "2026", "finished_m", "5"))

	c.post(finish, c.stale(finish))
	done := form("status", "done", "finished_y", "2026", "finished_m", "10", "finished_d", "24")
	c.want(pass, done)

	sheet = c.stale(finish)
	c.post(pass, with(c.stale(pass), "status", "in_progress", "finished_y", "", "finished_m", "", "finished_d", ""))
	c.post(finish, sheet)
	c.want(pass, done)
}

// An alias with a comma, as merging people can leave, stays one too.
func TestFormsKeepAliases(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	p := c.post("/people", form("name", "Alex"))
	from := c.post("/people", form("name", "Smith, Bo"))
	c.post(p+"/merge", form("from", strings.TrimPrefix(from, "/people/")))
	c.post(p+"/edit", with(c.stale(p+"?edit=1"), "notes", "Tall."))
	c.want(p+"?edit=1", form("name", "Alex", "notes", "Tall.", "aliases", "Smith, Bo")) // split, "Bo, Smith"
}

func TestMerged(t *testing.T) {
	t.Parallel()
	fields := editFields{{"format", "format_new"}, {"genre"}, {"platform"}}
	now := form("format", "ebook", "platform", "PC")
	now["genre"] = []string{"drama", "crime"}
	const was = `{"format":["print"],"platform":["Switch"],"genre":["crime","drama"]}`
	genres := []string{"drama", "crime"}
	for name, tc := range map[string]struct{ sent, want url.Values }{
		"without was, as sent":  {url.Values{"format": {"audio"}}, url.Values{"format": {"audio"}}},
		"with a broken was":     {url.Values{"was": {"{"}, "platform": {"Switch"}}, url.Values{"platform": {"Switch"}}},
		"with a null was":       {url.Values{"was": {"null"}, "platform": {"Switch"}}, url.Values{"platform": {"Switch"}}},
		"left alone":            {url.Values{"was": {was}, "format": {"print"}, "format_new": {""}, "platform": {"Switch"}, "genre": genres}, now},
		"not on the form":       {url.Values{"was": {was}, "genre": genres}, now},
		"every box off":         {url.Values{"was": {was}}, form("format", "ebook", "platform", "PC")},
		"another format, typed": {url.Values{"was": {was}, "format": {"print"}, "format_new": {"zine"}, "genre": genres}, with(now, "format", "print", "format_new", "zine")},
		"cleared":               {url.Values{"was": {was}, "platform": {""}, "genre": genres}, with(now, "platform", "")},
		"other fields as sent":  {url.Values{"was": {was}, "genre": genres, "back": {"/"}}, with(now, "back", "/")},
	} {
		got := fields.merged(tc.sent, now)
		if is := got.Get("was"); is != filled(now).Get("was") {
			t.Errorf("%s: was is %s", name, is)
		}
		got.Del("was")
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}
