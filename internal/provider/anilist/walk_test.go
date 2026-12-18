package anilist

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/provider"
)

// A synthetic AniList: nodes and their relations, served the way AniList
// answers a walk's query (two levels of relations; a third comes back
// empty, as AniList does).
type node struct {
	id     int64
	format string // "" = null
	status string // "" = FINISHED
	eps    int    // 0 = null
	start  string // "2020-01-05", "2027" or ""
	typ    string // "" = ANIME
	rels   []rel
}

type rel struct {
	r  string
	to int64
}

type graph map[int64]node

func (g graph) add(nodes ...node) graph {
	for _, n := range nodes {
		g[n.id] = n
	}
	return g
}

func (n node) fields() map[string]any {
	m := map[string]any{
		"id": n.id, "idMal": nil, "type": cmpOr(n.typ, "ANIME"), "status": cmpOr(n.status, "FINISHED"),
		"title":       map[string]any{"romaji": fmt.Sprintf("Romaji %d", n.id), "english": fmt.Sprintf("Title %d", n.id), "native": nil},
		"coverImage":  map[string]any{"large": fmt.Sprintf("https://s4.anilist.co/file/%d.png", n.id)},
		"description": fmt.Sprintf("About <i>%d</i>.<br>More.", n.id),
		"genres":      []string{"Drama", fmt.Sprintf("Genre %d", n.id)},
	}
	m["format"] = nil
	if n.format != "" {
		m["format"] = n.format
	}
	m["episodes"] = nil
	if n.eps > 0 {
		m["episodes"] = n.eps
	}
	d := map[string]any{"year": nil, "month": nil, "day": nil}
	for i, part := range strings.Split(n.start, "-") {
		if v, err := strconv.Atoi(part); err == nil {
			d[[]string{"year", "month", "day"}[i]] = v
		}
	}
	m["startDate"] = d
	return m
}

func cmpOr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func (g graph) level(n node, depth int) map[string]any {
	m := n.fields()
	edges := []any{}
	if depth < 2 {
		for _, r := range n.rels {
			edges = append(edges, map[string]any{"relationType": r.r, "node": g.level(g[r.to], depth+1)})
		}
	}
	if depth == 2 {
		// Asked or not, a third level is empty.
		m = map[string]any{"id": n.id, "type": cmpOr(n.typ, "ANIME"), "format": n.fields()["format"]}
	}
	m["relations"] = map[string]any{"edges": edges}
	return m
}

func walker(t *testing.T, g graph, withCache bool) (*Source, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var req struct {
			Query     string `json:"query"`
			Variables struct {
				IDs []int64 `json:"ids"`
			} `json:"variables"`
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &req)
		if !strings.Contains(req.Query, "id_in: $ids") {
			t.Errorf("unexpected query %s", req.Query)
		}
		if n := strings.Count(req.Query, "relations"); n != 2 {
			t.Errorf("query nests %d levels of relations", n)
		}
		if len(req.Variables.IDs) > walkBatch {
			t.Errorf("asked for %d entries at once", len(req.Variables.IDs))
		}
		media := []any{}
		for _, id := range req.Variables.IDs {
			if n, ok := g[id]; ok && n.typ == "" {
				media = append(media, g.level(n, 0))
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"Page": map[string]any{"media": media}}})
	}))
	t.Cleanup(srv.Close)
	var cache *provider.Cache
	if withCache {
		d := dbtest.Migrated(t)
		cache = &provider.Cache{DB: d}
	}
	c := provider.NewClient("anilist", "Butaca/test", provider.Limits{}, cache, slog.New(slog.DiscardHandler))
	c.Sleep = func(context.Context, time.Duration) error { return nil }
	s := New(c)
	s.Endpoint = srv.URL
	return s, &requests
}

func ids(es []Entry) []int64 {
	out := []int64{}
	for _, e := range es {
		out = append(out, e.ID)
	}
	return out
}

func walk(t *testing.T, g graph, seed int64) (*Chain, int) {
	t.Helper()
	s, n := walker(t, g, false)
	c, err := s.Walk(t.Context(), seed)
	if err != nil {
		t.Fatal(err)
	}
	return c, int(n.Load())
}

func check(t *testing.T, what string, got []Entry, want ...int64) {
	t.Helper()
	if want == nil {
		want = []int64{}
	}
	if g := ids(got); !slices.Equal(g, want) {
		t.Errorf("%s = %v, want %v", what, g, want)
	}
}

// seq links a chain in story order, both ways (as AniList usually does).
func seq(nodes ...node) []node {
	for i := range nodes {
		if i > 0 {
			nodes[i].rels = append(nodes[i].rels, rel{"PREQUEL", nodes[i-1].id})
		}
		if i+1 < len(nodes) {
			nodes[i].rels = append(nodes[i].rels, rel{"SEQUEL", nodes[i+1].id})
		}
	}
	return nodes
}

func TestWalkStraightChain(t *testing.T) {
	t.Parallel()
	g := graph{}.add(seq(
		node{id: 10, format: "TV", start: "2020-01-05", eps: 12},
		node{id: 11, format: "TV", start: "2021-04-01", eps: 12},
		node{id: 12, format: "TV", start: "2022-07-01", eps: 12},
	)...)
	for _, seed := range []int64{10, 11, 12} {
		c, _ := walk(t, g, seed)
		check(t, "seasons", c.Seasons, 10, 11, 12)
		if c.Open || c.Truncated || len(c.Films) > 0 {
			t.Errorf("seed %d: %+v", seed, c)
		}
	}
	c, _ := walk(t, g, 12)
	if c.SeasonTitle(1) != "Title 11" || c.Seasons[0].Start != "2020-01-05" {
		t.Errorf("%q %q", c.SeasonTitle(1), c.Seasons[0].Start)
	}
}

// A walked show's snapshot describes it as its root, every entry
// fetched at either level of relations carrying its own description; a
// show picked as an entry that isn't a season is described as that entry.
func TestWalkDescriptions(t *testing.T) {
	t.Parallel()
	g := graph{}.add(seq(
		node{id: 10, format: "TV", start: "2020-01-05"},
		node{id: 20, format: "MOVIE", start: "2020-09-01"},
		node{id: 11, format: "TV", start: "2021-04-01"},
	)...)
	for seed, want := range map[int64]string{11: "About 10.\nMore.", 20: "About 20.\nMore."} {
		c, _ := walk(t, g, seed)
		for _, e := range slices.Concat(c.Seasons, c.Films) {
			if e.Description != fmt.Sprintf("About %d.\nMore.", e.ID) {
				t.Errorf("entry %d: description %q", e.ID, e.Description)
			}
		}
		raw, _ := json.Marshal(map[string]any{"anilist_chain": c, "open": c.Open})
		if got := Describe(raw); got != want {
			t.Errorf("seed %d: Describe = %q, want %q", seed, got, want)
		}
	}
}

func TestWalkFilmBetweenSeasons(t *testing.T) {
	t.Parallel()
	g := graph{}.add(seq(
		node{id: 10, format: "TV", start: "2020-01-05"},
		node{id: 20, format: "MOVIE", start: "2020-09-01"},
		node{id: 21, format: "OVA", start: "2020-10-01", eps: 2},
		node{id: 11, format: "TV", start: "2021-04-01"},
		node{id: 19, format: "MOVIE", status: "NOT_YET_RELEASED"},
	)...)
	c, _ := walk(t, g, 10)
	check(t, "seasons", c.Seasons, 10, 11)
	check(t, "films", c.Films, 20, 21, 19)
}

// Story order, not air order: the prequels of the first season to air
// are films made later, and a season set before it aired after it.
func TestWalkStoryOrder(t *testing.T) {
	t.Parallel()
	g := graph{}.add(seq(
		node{id: 31, format: "MOVIE", start: "2016-01-08"},
		node{id: 32, format: "MOVIE", start: "2016-08-19"},
		node{id: 33, format: "MOVIE", start: "2017-01-06"},
		node{id: 3, format: "TV", start: "2012-12-31", eps: 4},
		node{id: 1, format: "TV", start: "2009-07-03", eps: 15},
		node{id: 2, format: "TV", start: "2012-01-08", eps: 11},
		node{id: 4, format: "TV", start: "2013-07-07", eps: 26},
	)...)
	c, n := walk(t, g, 1)
	check(t, "seasons", c.Seasons, 1, 2, 3, 4)
	check(t, "films", c.Films, 31, 32, 33)
	if n > 3 {
		t.Errorf("%d requests for a 7-entry chain", n)
	}
	// From the far end it's the same show.
	c, _ = walk(t, g, 31)
	check(t, "seasons from a film", c.Seasons, 1, 2, 3, 4)
}

func TestWalkBranchAndAsymmetry(t *testing.T) {
	t.Parallel()
	g := graph{}.add(
		node{id: 1, format: "TV", start: "2020-01-01", rels: []rel{{"SEQUEL", 2}, {"SEQUEL", 3}}},
		node{id: 2, format: "TV", start: "2021-01-01", rels: []rel{{"PREQUEL", 1}}},
		// An ONA that names its prequel, while the prequel doesn't name it.
		node{id: 3, format: "ONA", start: "2020-06-01", eps: 12, rels: []rel{{"PREQUEL", 1}}},
		// Reachable only through 4's own PREQUEL edge.
		node{id: 4, format: "MOVIE", start: "2022-01-01", rels: []rel{{"PREQUEL", 2}}},
	)
	c, _ := walk(t, g, 4)
	// 4 → 2 → 1 → 3: found from either side.
	check(t, "seasons", c.Seasons, 1, 3, 2)
	check(t, "films", c.Films, 4)
}

func TestWalkRecuts(t *testing.T) {
	t.Parallel()
	g := graph{}.add(
		node{id: 1, format: "TV", start: "1986-02-26", eps: 153, rels: []rel{{"SEQUEL", 2}, {"SEQUEL", 5}}},
		node{id: 2, format: "TV", start: "1989-04-26", eps: 291, rels: []rel{{"PREQUEL", 1}, {"SEQUEL", 3}, {"ALTERNATIVE", 5}}},
		node{id: 3, format: "TV", start: "1996-02-07", eps: 64, rels: []rel{{"PREQUEL", 2}, {"SEQUEL", 7}}},
		// A recut of 2, chained after 1 and itself followed by another.
		node{id: 5, format: "TV", start: "2009-04-05", eps: 98, rels: []rel{{"PREQUEL", 1}, {"SEQUEL", 6}}},
		node{id: 6, format: "TV", start: "2014-04-06", eps: 61, rels: []rel{{"PREQUEL", 5}, {"ALTERNATIVE", 2}}},
		// A film, then a season that is an ALTERNATIVE of the film (stays).
		node{id: 7, format: "MOVIE", start: "2013-03-30", rels: []rel{{"PREQUEL", 3}, {"SEQUEL", 8}}},
		node{id: 8, format: "TV", start: "2015-07-05", eps: 131, rels: []rel{{"PREQUEL", 7}, {"ALTERNATIVE", 7}, {"SEQUEL", 9}, {"SUMMARY", 9}}},
		// A summary series of 8, aired later.
		node{id: 9, format: "TV", start: "2026-01-04", eps: 12, rels: []rel{{"PREQUEL", 8}}},
	)
	c, _ := walk(t, g, 1)
	check(t, "seasons", c.Seasons, 1, 2, 3, 8)
	check(t, "recuts", c.Recuts, 5, 6, 9)
	check(t, "films", c.Films, 7)
}

func TestWalkIgnoresOtherRelations(t *testing.T) {
	t.Parallel()
	g := graph{}.add(
		node{id: 1, format: "TV", start: "2018-04-01", rels: []rel{
			{"SEQUEL", 2}, {"SIDE_STORY", 50}, {"SPIN_OFF", 51}, {"PARENT", 60}, {"ADAPTATION", 70}, {"CHARACTER", 52},
		}},
		node{id: 2, format: "TV", start: "2019-04-01", rels: []rel{{"PREQUEL", 1}, {"SEQUEL", 80}}},
		node{id: 50, format: "TV", start: "2018-10-01", rels: []rel{{"PARENT", 1}}},
		node{id: 51, format: "ONA", eps: 22, start: "2019-01-01", rels: []rel{{"PARENT", 1}}},
		node{id: 52, format: "TV", start: "2017-01-01"},
		// Another franchise's root, with a chain of its own.
		node{id: 60, format: "TV", start: "1970-04-01", rels: []rel{{"SEQUEL", 61}}},
		node{id: 61, format: "TV", start: "1980-10-01", rels: []rel{{"PREQUEL", 60}}},
		node{id: 70, typ: "MANGA", format: "MANGA"},
		// A music video in the chain is not followed.
		node{id: 80, format: "MUSIC", start: "2019-10-01", rels: []rel{{"PREQUEL", 2}, {"SEQUEL", 81}}},
		node{id: 81, format: "TV", start: "2020-04-01", rels: []rel{{"PREQUEL", 80}}},
	)
	c, _ := walk(t, g, 1)
	check(t, "seasons", c.Seasons, 1, 2)
	if got := c.IDs(); len(got) != 2 {
		t.Errorf("chain holds %v", got)
	}
}

func TestWalkAnnouncedAndUnknown(t *testing.T) {
	t.Parallel()
	g := graph{}.add(seq(
		node{id: 1, format: "TV", start: "2023-09-29", eps: 28},
		node{id: 2, format: "TV", status: "RELEASING", start: "2026-01-16"},
		// Announced, year only.
		node{id: 3, format: "TV", status: "NOT_YET_RELEASED", start: "2027"},
		// Announced with no format yet.
		node{id: 4, status: "NOT_YET_RELEASED"},
	)...)
	c, _ := walk(t, g, 1)
	check(t, "seasons", c.Seasons, 1, 2, 3)
	check(t, "pending", c.Pending, 4)
	if !c.Open {
		t.Error("not open")
	}
	if c.SeasonTitle(2) != "Title 3" {
		t.Error(c.SeasonTitle(2))
	}
}

func TestWalkStillAiringONA(t *testing.T) {
	t.Parallel()
	g := graph{}.add(seq(
		node{id: 1, format: "ONA", start: "2021-01-01", eps: 10},
		node{id: 2, format: "ONA", status: "RELEASING", start: "2026-07-01"},
		node{id: 3, format: "ONA", start: "2026-12-01", eps: 3}, // finished, short: a film
		node{id: 4, format: "OVA", start: "2027-01-01", eps: 6},
	)...)
	c, _ := walk(t, g, 2)
	check(t, "seasons", c.Seasons, 1, 2, 4)
	check(t, "films", c.Films, 3)
}

// A season without a full date goes right after its nearest earlier
// season in the chain, not by its partial date.
func TestWalkUndatedAfterPrequel(t *testing.T) {
	t.Parallel()
	g := graph{}.add(
		node{id: 1, format: "TV", start: "2020-01-01", rels: []rel{{"SEQUEL", 2}, {"SEQUEL", 4}}},
		node{id: 2, format: "MOVIE", start: "2020-03-01", rels: []rel{{"PREQUEL", 1}, {"SEQUEL", 3}}},
		node{id: 3, format: "TV", status: "NOT_YET_RELEASED", start: "2020", rels: []rel{{"PREQUEL", 2}}},
		node{id: 4, format: "TV", start: "2020-06-01", rels: []rel{{"PREQUEL", 1}}},
	)
	c, _ := walk(t, g, 4)
	check(t, "seasons", c.Seasons, 1, 3, 4)
}

func TestWalkCapAndCycles(t *testing.T) {
	t.Parallel()
	var nodes []node
	for i := range 60 {
		nodes = append(nodes, node{id: int64(100 + i), format: "TV", start: fmt.Sprintf("%d-01-01", 1960+i)})
	}
	g := graph{}.add(seq(nodes...)...)
	c, n := walk(t, g, 130)
	if !c.Truncated || !c.Open || len(c.Seasons) > maxWalkEntries+2 || n > maxWalkRequests {
		t.Errorf("truncated %v open %v, %d seasons, %d requests", c.Truncated, c.Open, len(c.Seasons), n)
	}

	// A loop of sequels ends.
	g = graph{}.add(
		node{id: 1, format: "TV", start: "2020-01-01", rels: []rel{{"SEQUEL", 2}, {"PREQUEL", 3}}},
		node{id: 2, format: "TV", start: "2021-01-01", rels: []rel{{"SEQUEL", 3}}},
		node{id: 3, format: "TV", start: "2022-01-01", rels: []rel{{"SEQUEL", 1}}},
	)
	c, _ = walk(t, g, 2)
	check(t, "seasons in a loop", c.Seasons, 1, 2, 3)
}

func TestWalkMissing(t *testing.T) {
	t.Parallel()
	g := graph{}.add(node{id: 1, format: "TV", start: "2020-01-01", rels: []rel{{"SEQUEL", 2}}})
	g[2] = node{id: 2, typ: "gone"} // named by 1, not served
	c, _ := walk(t, g, 1)
	check(t, "seasons", c.Seasons, 1)
	s, _ := walker(t, g, false)
	if _, err := s.Walk(t.Context(), 99); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("walk from a missing entry: %v", err)
	}
}

func TestWalkCachesEntries(t *testing.T) {
	t.Parallel()
	g := graph{}.add(seq(
		node{id: 1, format: "TV", start: "2020-01-01"},
		node{id: 2, format: "TV", start: "2021-01-01"},
		node{id: 3, format: "TV", start: "2022-01-01"},
		node{id: 4, format: "TV", start: "2023-01-01"},
	)...)
	s, n := walker(t, g, true)
	if _, err := s.Walk(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	first := n.Load()
	c, err := s.Walk(t.Context(), 4)
	if err != nil {
		t.Fatal(err)
	}
	check(t, "seasons", c.Seasons, 1, 2, 3, 4)
	if n.Load() != first {
		t.Errorf("second walk made %d requests", n.Load()-first)
	}
	if got := c.Seasons[1].Genres; !slices.Equal(got, []string{"Drama", "Genre 2"}) {
		t.Errorf("entry 2's genres from the cache: %q", got)
	}
	// An entry cached before durations, or genres, were fetched is
	// fetched again.
	for _, key := range []string{"duration", "genres"} {
		body, ok, err := s.Client.Cache.Get(t.Context(), s.Client.Name, entryKey(2), s.Client.Now())
		if err != nil || !ok {
			t.Fatalf("entry 2 not cached: %v", err)
		}
		var old map[string]any
		if err := json.Unmarshal(body, &old); err != nil {
			t.Fatal(err)
		}
		delete(old, key)
		body, _ = json.Marshal(old)
		if err := s.Client.Cache.Put(t.Context(), s.Client.Name, entryKey(2), body, s.Client.Now(), entryTTL); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Walk(t.Context(), 4); err != nil || n.Load() == first {
			t.Errorf("a walk used an entry cached without its %s (%v)", key, err)
		}
		first = n.Load()
	}
	if _, err := s.Walk(provider.Fresh(t.Context()), 4); err != nil || n.Load() == first {
		t.Errorf("a fresh walk used the cache (%v)", err)
	}
}

// How long an entry is, in each state AniList reports: a total and a
// next episode only while known, a duration only once announced.
func TestEntryLength(t *testing.T) {
	for _, c := range []struct {
		name, node               string
		episodes, aired, minutes string
	}{
		{"finished", `{"id":1,"status":"FINISHED","episodes":25,"duration":24,"nextAiringEpisode":null}`, "25", "25", "24"},
		{"airing with a total", `{"id":2,"status":"RELEASING","episodes":12,"duration":24,"nextAiringEpisode":{"episode":12}}`, "12", "11", "24"},
		{"airing, total unknown", `{"id":3,"status":"RELEASING","episodes":null,"duration":24,"nextAiringEpisode":{"episode":1181}}`, "-", "1180", "24"},
		{"upcoming", `{"id":4,"status":"NOT_YET_RELEASED","episodes":null,"duration":null,"nextAiringEpisode":null}`, "-", "0", "-"},
		{"on a break", `{"id":5,"status":"HIATUS","episodes":null,"duration":23,"nextAiringEpisode":null}`, "-", "-", "23"},
		{"airing, nothing scheduled", `{"id":6,"status":"RELEASING","episodes":12,"duration":24,"nextAiringEpisode":null}`, "12", "-", "24"},
		{"cancelled", `{"id":7,"status":"CANCELLED","episodes":8,"duration":24,"nextAiringEpisode":null}`, "8", "8", "24"},
	} {
		var n walkNode
		if err := json.Unmarshal([]byte(c.node), &n); err != nil {
			t.Fatal(err)
		}
		e := n.entry()
		if got := [3]string{show(e.Episodes), show(e.Aired), show(e.Duration)}; got != [3]string{c.episodes, c.aired, c.minutes} {
			t.Errorf("%s: episodes, aired, minutes %v", c.name, got)
		}
	}
	// A duration of null is kept, so chains walked before durations
	// were asked for can be told apart.
	b, _ := json.Marshal(Entry{ID: 1})
	if !strings.Contains(string(b), `"duration":null`) {
		t.Errorf("unknown duration left out: %s", b)
	}
	// So are genres, as [] when AniList has none.
	var n walkNode
	if err := json.Unmarshal([]byte(`{"id":1,"genres":null}`), &n); err != nil {
		t.Fatal(err)
	}
	if b, _ := json.Marshal(n.entry()); !strings.Contains(string(b), `"genres":[]`) {
		t.Errorf("no genres left out: %s", b)
	}
}

func show(n *int) string {
	if n == nil {
		return "-"
	}
	return strconv.Itoa(*n)
}

// A title of spaces alone is none: the next one names the entry.
func TestBlankTitles(t *testing.T) {
	t.Parallel()
	e := Entry{English: " ", Romaji: " Hoshi no Umi ", Native: "星の海"}
	if title, original := e.Titles(); title != "Hoshi no Umi" || original != "星の海" {
		t.Errorf("entry: %q, %q", title, original)
	}
	var m media
	m.Title.English, m.Title.Romaji, m.Title.Native = "\t", "Hoshi no Umi", " "
	if c := m.candidate(); c.Title != "Hoshi no Umi" || c.OriginalTitle != "" {
		t.Errorf("candidate: %q, %q", c.Title, c.OriginalTitle)
	}
	for _, c := range []struct{ english, romaji, want string }{
		{" ", "Umi 2", "Umi 2"},
		{" Sea 2 ", "Umi 2", "Sea 2"},
		{" ", " ", "Season 2"},
	} {
		if got := seasonTitle(2, c.english, c.romaji); got != c.want {
			t.Errorf("season of %q, %q: %q", c.english, c.romaji, got)
		}
	}
}
