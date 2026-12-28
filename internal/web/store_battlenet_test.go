package web

import (
	"bytes"
	"database/sql"
	"fmt"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider/battlenet"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/storesync"
)

const battlenetPath = "/settings/stores/battlenet"

// battlenetApp reads Battle.net's pages as the real app does; what it logs
// is in the buffer.
func battlenetApp(t *testing.T) (*client, *sql.DB, *bytes.Buffer) {
	t.Helper()
	var logged bytes.Buffer
	d := dbtest.Migrated(t)
	c := newApp(t, d, func(cfg *Config) {
		cfg.Log = slog.New(slog.NewJSONHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug}))
		cfg.Stores = &storesync.Syncer{Store: &store.Store{DB: d}, Shared: &store.Shared{DB: d}, Queue: &jobs.Queue{DB: d},
			Files: []storesync.File{battlenet.Library{}}, Log: cfg.Log, Now: cfg.Now}
	})
	return c, d, &logged
}

// bring sends the form with what's pasted and the files.
func (c *client) bring(input string, files ...string) *httptest.ResponseRecorder {
	c.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := mw.WriteField("input", input); err != nil {
		c.t.Fatal(err)
	}
	for i, f := range files {
		fw, err := mw.CreateFormFile("file", fmt.Sprintf("page-%d.json", i))
		if err != nil {
			c.t.Fatal(err)
		}
		if _, err := fw.Write([]byte(f)); err != nil {
			c.t.Fatal(err)
		}
	}
	mw.Close()
	r := httptest.NewRequest(http.MethodPost, "https://butaca.example.ts.net"+battlenetPath, &body)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.Header.Set(loginHeader, c.login)
	r.Header.Set("Accept-Language", c.lang)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	return w
}

func TestBattlenetForm(t *testing.T) {
	t.Parallel()
	c, _, _ := battlenetApp(t)
	links := []string{`href="` + battlenet.GamesURL + `" target="_blank" rel="noreferrer"`, `href="` + battlenet.ClassicURL + `" target="_blank" rel="noreferrer"`, "<textarea"}
	page := c.get(battlenetPath)
	contains(t, "form", page, append(links, "Open your games", "Open your classic games", "Paste everything on both pages", "If Battle.net asks you to sign in")...)
	lacks(t, "form", page, "data-paste-send", `data-hook="paste" open`)
	contains(t, "bookmark", page, `hidden data-bookmark="`+c.ids.Token("bookmark battlenet", 1)+`"`, ">Battle.net to Butaca</a>", `href="https://account.battle.net/" target="_blank"`, ">Open your Battle.net account</a>")
	contains(t, "refused, unfolded", c.bring("hello").Body.String(), `data-hook="paste" open`)
	contains(t, "refused", c.bring("hello").Body.String(), `role="alert">No games in that. Copy the whole page while signed in to Battle.net.<`)

	const trial = `{"gameAccounts":[{"titleId":17459,"localizedGameName":"Diablo III","gameAccountStatus":"Trial","gameAccountRegion":"EU","lastPlayedDateMillis":null}],"classicGames":[]}`
	contains(t, "nothing to add", c.bring(trial).Body.String(), `role="alert">Battle.net lists no games to add<`)

	ca := *c
	ca.lang = "ca"
	contains(t, "in Catalan", ca.get(battlenetPath), ">Obre els jocs<", "Obre els jocs clàssics", "Enganxa-hi tot el text de les dues pàgines", "Si Battle.net et demana iniciar la sessió")
	contains(t, "refused in Catalan", ca.bring("hello").Body.String(), `role="alert">Aquí no hi ha cap joc.`)
}

const (
	cdKey         = "XXXX-XXXX-XXXX"
	battleGames   = `{"gameAccounts":[{"titleId":17459,"localizedGameName":"Diablo III","gameAccountName":"` + cdKey + `","gameAccountStatus":"Good","gameAccountRegion":"EU","lastPlayedDateMillis":null}]}`
	battleClassic = `{"classicGames":[{"localizedGameName":"Diablo II","regionalGameFranchiseIconFilename":"diablo-ii.svg","cdKeys":["` + cdKey + `"]}]}`
)

// utf16LE is s as Windows may save it.
func utf16LE(s string) string {
	b := []byte{0xff, 0xfe}
	for _, u := range utf16.Encode([]rune(s)) {
		b = append(b, byte(u), byte(u>>8))
	}
	return string(b)
}

// Each page can come alone, first or second, pasted or as a file.
func TestBattlenetPages(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		imports [][]string // each the paste, then files
		games   int
	}{
		"games alone":         {[][]string{{battleGames}}, 1},
		"classic alone":       {[][]string{{battleClassic}}, 1},
		"one after the other": {[][]string{{battleGames}, {battleClassic}}, 2},
		"both pasted":         {[][]string{{battleClassic + battleGames}}, 2},
		"one of each":         {[][]string{{battleGames, battleClassic}}, 2},
		"both files":          {[][]string{{"", battleClassic, "\ufeff" + battleGames}}, 2},
		"UTF-16 first":        {[][]string{{"", utf16LE(battleClassic), battleGames}}, 2},
		"UTF-16 second":       {[][]string{{"", battleGames, utf16LE(battleClassic)}}, 2},
		"both UTF-16":         {[][]string{{"", utf16LE(battleClassic), utf16LE(battleGames)}}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, _, _ := battlenetApp(t)
			for _, in := range tt.imports {
				if w := c.bring(in[0], in[1:]...); w.Code != http.StatusSeeOther {
					t.Fatalf("import: %d", w.Code)
				}
			}
			contains(t, name, c.get(battlenetPath), fmt.Sprintf("%d not in your library", tt.games))
		})
	}
}

// The classic page has the CD keys: nothing that comes of a paste, taken
// or refused, repeats them.
func TestBattlenetKeepsNoKeys(t *testing.T) {
	t.Parallel()
	c, d, logged := battlenetApp(t)
	for name, tt := range map[string]struct {
		input string
		code  int
	}{
		"taken":      {battleClassic + battleGames, http.StatusSeeOther},
		"cut short":  {battleClassic[:len(battleClassic)-3], http.StatusUnprocessableEntity},
		"no list":    {`{"classicGames":"` + cdKey + `"}`, http.StatusUnprocessableEntity},
		"bad syntax": {`{"classicGames":[{"cdKeys":` + cdKey + `}]}`, http.StatusUnprocessableEntity},
		"nameless":   {`{"classicGames":[{"cdKeys":["` + cdKey + `"]}]}`, http.StatusUnprocessableEntity},
		"keys alone": {cdKey, http.StatusUnprocessableEntity},
	} {
		for how, w := range map[string]*httptest.ResponseRecorder{"pasted": c.bring(tt.input), "a file": c.bring("", tt.input)} {
			if w.Code != tt.code {
				t.Errorf("%s, %s: %d, want %d", name, how, w.Code, tt.code)
			}
			lacks(t, name+", "+how, w.Body.String()+fmt.Sprint(w.Header()), cdKey)
		}
		lacks(t, name+", the page after", c.get(battlenetPath), cdKey)
	}

	// A database that fails is logged, with its error.
	if _, err := d.Exec(`DROP TABLE store_games`); err != nil {
		t.Fatal(err)
	}
	lacks(t, "the log", logged.String(), cdKey)
	logged.Reset()
	w := c.bring(battleClassic)
	if w.Code != http.StatusInternalServerError || !strings.Contains(logged.String(), "store_games") {
		t.Fatalf("failing: %d, logged %s", w.Code, logged)
	}
	lacks(t, "failing", w.Body.String()+logged.String(), cdKey)
}
