package e2e

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
)

// An invented anime show, Long River: two seasons on AniList, while the
// lists numbered three (the third, "Epilogue", was part of the second).
type fakeEntry struct {
	id     int
	title  string
	start  [3]int
	rels   [][2]any // relation type, entry id
	format string
}

var fakeAnime = map[int]fakeEntry{
	9301: {9301, "Long River", [3]int{2010, 4, 1}, [][2]any{{"SEQUEL", 9302}}, "TV"},
	9302: {9302, "Long River: Kaigan Arc", [3]int{2012, 4, 1}, [][2]any{{"PREQUEL", 9301}}, "TV"},
}

func (e fakeEntry) fields() map[string]any {
	return map[string]any{
		"id": e.id, "idMal": nil, "type": "ANIME", "format": e.format, "status": "FINISHED", "episodes": 12,
		"title":       map[string]any{"romaji": e.title, "english": e.title, "native": nil},
		"startDate":   map[string]any{"year": e.start[0], "month": e.start[1], "day": e.start[2]},
		"description": "", "coverImage": map[string]any{"large": ""}, // no cover: it would be downloaded
		"studios": map[string]any{"nodes": []any{}},
	}
}

// node is an entry as a walk sees it: two levels of relations.
func (e fakeEntry) node(depth int) map[string]any {
	if depth == 2 {
		return map[string]any{"id": e.id, "type": "ANIME", "format": e.format}
	}
	m := e.fields()
	edges := []any{}
	for _, r := range e.rels {
		edges = append(edges, map[string]any{"relationType": r[0], "node": fakeAnime[r[1].(int)].node(depth + 1)})
	}
	m["relations"] = map[string]any{"edges": edges}
	return m
}

// fakeAniList answers batched anime searches (aliased Page fields), Add's
// search and fetch, and walks (media by id_in) from fakeAnime. It counts
// requests.
func fakeAniList(t *testing.T, requests *atomic.Int32) *httptest.Server {
	t.Helper()
	alias := regexp.MustCompile(`(a\d+): Page\(perPage: 15\) \{ media\(search: \$(s\d+), type: ANIME, format_in: \[([A-Z_, ]+)\]`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var req struct {
			Query     string                     `json:"query"`
			Variables map[string]json.RawMessage `json:"variables"`
		}
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		data := map[string]any{}
		switch {
		case strings.Contains(req.Query, "id_in: $ids"):
			var ids []int
			json.Unmarshal(req.Variables["ids"], &ids)
			media := []any{}
			for _, id := range ids {
				if e, ok := fakeAnime[id]; ok {
					media = append(media, e.node(0))
				}
			}
			data["Page"] = map[string]any{"media": media}
		case alias.MatchString(req.Query):
			for _, m := range alias.FindAllStringSubmatch(req.Query, -1) {
				var text string
				json.Unmarshal(req.Variables[m[2]], &text)
				media := []any{}
				for _, id := range []int{9301, 9302} {
					e := fakeAnime[id]
					if strings.Contains(m[3], e.format) && strings.Contains(strings.ToLower(e.title), strings.ToLower(text)) {
						media = append(media, e.fields())
					}
				}
				data[m[1]] = map[string]any{"media": media}
			}
		case strings.Contains(req.Query, "($s: String)"): // Add's search
			var text string
			json.Unmarshal(req.Variables["s"], &text)
			media := []any{}
			if strings.Contains(strings.ToLower(fakeAnime[9301].title), strings.ToLower(text)) {
				media = append(media, fakeAnime[9301].fields())
			}
			data["Page"] = map[string]any{"media": media}
		case strings.Contains(req.Query, "($id: Int)"):
			var id int
			json.Unmarshal(req.Variables["id"], &id)
			data["Media"] = fakeAnime[id].fields()
		default:
			t.Errorf("unexpected AniList query %s", req.Query)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-RateLimit-Remaining", "29")
		json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(srv.Close)
	return srv
}

// longRiver is the show as the Keep import left it: a custom work with
// the three seasons the lists numbered, each watched.
const longRiver = `[{"Type": "show", "Title": "Long River", "Seasons": 3,
	"Hints": {"key": "show:long-river", "anime": true, "season_titles": {"2": "Kaigan Arc", "3": "Epilogue"}},
	"Passes": [
		{"Season": 1, "Status": "done", "Started": "2023", "Finished": "2023"},
		{"Season": 2, "Status": "done", "Started": "2023", "Finished": "2023"},
		{"Season": 3, "Status": "done", "Started": "2023", "Finished": "2023"}]}]`

func TestReviewAnimeSeasons(t *testing.T) {
	var requests atomic.Int32
	anilist := fakeAniList(t, &requests)
	s := start(t, withEnv("BUTACA_ANILIST_API_BASE="+anilist.URL), withImported(longRiver))

	s.open("/review")
	s.tapToLoad(`form[action="/review/match"] button`)
	// The job searches AniList, picks Long River and walks it; its third
	// season matches nothing, so the show waits with proposed seasons.
	items := `main [data-hook=title][href^="/review/"]`
	s.reloadUntil("matching to leave one show to review", "/review", func() bool { return s.count(items) == 1 })
	s.tapToLoad(items)
	form := `form[action$="/seasons"]`
	if n := s.count(form + ` select[name^="season_"]`); n != 3 {
		t.Fatalf("%d seasons to map, want 3", n)
	}
	if v := s.value(form + ` label:nth-of-type(2) select`); v != "9302" {
		t.Errorf("season 2 proposed as %q", v)
	}
	// The epilogue was part of the Kaigan Arc.
	s.set(form+` label:nth-of-type(3) select`, "9302")
	s.tapToLoad(form + ` button`)
	if p := s.path(); p != "/review" {
		t.Fatalf("after accepting: %s", p)
	}
	s.wantContains("main", "1 matched")
	s.wantContains("main", "Nothing to review.")
	if n := requests.Load(); n != 2 {
		t.Errorf("%d AniList requests, want 2 (one search, one walk)", n)
	}
}
