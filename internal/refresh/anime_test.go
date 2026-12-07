package refresh

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/provider/anilist"
	"github.com/mechie/butaca/internal/store"
)

// fakeAniList serves a three-entry chain: season → film → airing season.
func fakeAniList(t *testing.T) (*anilist.Source, *int) {
	t.Helper()
	requests := 0
	node := func(id int, format, status, start string, rels string) string {
		y, m, d := start[:4], start[5:7], start[8:10]
		return `{"id":` + itoa(id) + `,"idMal":null,"type":"ANIME","format":"` + format + `","status":"` + status + `","episodes":null,
			"title":{"romaji":"Hoshi ` + itoa(id) + `","english":null,"native":null},
			"startDate":{"year":` + y + `,"month":` + strings.TrimLeft(m, "0") + `,"day":` + strings.TrimLeft(d, "0") + `},
			"description":"About Hoshi ` + itoa(id) + `.",
			"coverImage":{"extraLarge":"https://s4.anilist.co/file/` + itoa(id) + `.png"}` + rels + `}`
	}
	short := func(id int, rel string) string {
		return `{"relationType":"` + rel + `","node":{"id":` + itoa(id) + `,"type":"ANIME","format":"TV"}}`
	}
	s1 := node(1, "TV", "FINISHED", "2020-04-02", `,"relations":{"edges":[{"relationType":"SEQUEL","node":`+
		node(2, "MOVIE", "FINISHED", "2021-01-15", `,"relations":{"edges":[`+short(1, "PREQUEL")+`,`+short(3, "SEQUEL")+`]}`)+`}]}`)
	s3 := node(3, "TV", "RELEASING", "2026-10-03", `,"relations":{"edges":[{"relationType":"PREQUEL","node":`+
		node(2, "MOVIE", "FINISHED", "2021-01-15", `,"relations":{"edges":[`+short(1, "PREQUEL")+`,`+short(3, "SEQUEL")+`]}`)+`}]}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		var req struct {
			Variables struct {
				IDs []int `json:"ids"`
			} `json:"variables"`
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &req)
		var media []string
		for _, id := range req.Variables.IDs {
			switch id {
			case 1:
				media = append(media, s1)
			case 3:
				media = append(media, s3)
			}
		}
		io.WriteString(w, `{"data":{"Page":{"media":[`+strings.Join(media, ",")+`]}}}`)
	}))
	t.Cleanup(srv.Close)
	c := provider.NewClient("anilist", "test", provider.Limits{}, nil, slog.New(slog.DiscardHandler))
	a := anilist.New(c)
	a.Endpoint = srv.URL
	return a, &requests
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestAnimeWalk(t *testing.T) {
	t.Parallel()
	r, st, _, now := setup(t, nil)
	src, requests := fakeAniList(t)
	r.AniList = src
	ctx := t.Context()
	u, err := (&store.Shared{DB: st.DB}).EnsureUser(ctx, "alex@example.com", "")
	if err != nil {
		t.Fatal(err)
	}
	// Picked at the airing season.
	added, err := st.AddFromCatalog(ctx, u.ID, store.CatalogWork{
		Type: "show", Title: "Hoshi 3", Source: "anilist", ExternalIDs: map[string]any{"anilist": 3},
		Seasons: []store.CatalogSeason{{Number: 1, Title: "Season 1: Hoshi 3", ExternalIDs: map[string]any{"anilist": 3}}},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AfterAdd(ctx, "anilist", "show", added.WorkID); err != nil {
		t.Fatal(err)
	}
	if w, _ := r.Walking(ctx, added.WorkID); !w {
		t.Fatal("walk not queued")
	}
	runner := &jobs.Runner{Queue: r.Queue, Handlers: r.Handlers(), Log: r.Log}
	if ran, err := runner.RunOne(ctx); !ran || err != nil {
		t.Fatal(ran, err)
	}
	if w, _ := r.Walking(ctx, added.WorkID); w {
		t.Error("still walking")
	}
	e, err := st.Entry(ctx, u.ID, added.EntryID)
	if err != nil {
		t.Fatal(err)
	}
	if e.Work.Title != "Hoshi 1" || e.Work.ExternalIDs["anilist"] != 1.0 || len(e.Seasons) != 2 ||
		e.Seasons[0].Title != "Season 1: Hoshi 1" || e.Seasons[1].Title != "Season 2: Hoshi 3" || e.Seasons[1].ID != added.Season {
		t.Errorf("show %+v seasons %+v", e.Work, e.Seasons)
	}
	cs, err := st.WorkCollections(ctx, u.ID, added.WorkID)
	if err != nil || len(cs) != 1 || cs[0].Total != 2 {
		t.Errorf("collections %+v %v", cs, err)
	}
	// The show is described as its root.
	var meta string
	r.Queue.DB.QueryRowContext(ctx, `SELECT metadata FROM works WHERE id = ?`, added.WorkID).Scan(&meta)
	if got := anilist.Describe(json.RawMessage(meta)); got != "About Hoshi 1." {
		t.Errorf("description %q", got)
	}
	// The show's cover (now keyed by its root), and a fetch of the new
	// film, which brings its own.
	var covers, fetches int
	r.Queue.DB.QueryRowContext(ctx, `SELECT count(*) FROM jobs WHERE kind = ? AND done_at IS NULL AND payload LIKE '%s4.anilist.co%'`, KindCover).Scan(&covers)
	r.Queue.DB.QueryRowContext(ctx, `SELECT count(*) FROM jobs WHERE kind = ? AND done_at IS NULL AND payload ->> '$.source' = 'anilist'`, KindRefresh).Scan(&fetches)
	if covers != 1 || fetches != 1 {
		t.Errorf("%d cover jobs, %d fetches", covers, fetches)
	}
	if *requests != 2 { // the airing season and the film, then the first season
		t.Errorf("%d requests", *requests)
	}

	// Something airs: a week later it's walked again, fresh.
	*now = now.Add(8 * 24 * time.Hour)
	if err := r.Schedule(ctx); err != nil {
		t.Fatal(err)
	}
	if w, _ := r.Walking(ctx, added.WorkID); !w {
		t.Error("no weekly walk queued")
	}
}
