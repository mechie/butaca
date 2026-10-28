package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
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

// fakeAniList answers batched anime searches (aliased Page fields) and
// walks (media by id_in) from fakeAnime. It counts requests.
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

// importAnime writes a one-note Keep export with an anime show's three
// seasons, extracts it as the offline step would, and commits it.
func (s *session) importAnime() {
	s.t.Helper()
	dir := s.t.TempDir()
	export := filepath.Join(dir, "export.json")
	note := `{"title":"Watchlist (2023)","isTrashed":false,"isArchived":false,"createdTimestampUsec":1672531200000000,
		"userEditedTimestampUsec":1700000000000000,"labels":[],"listContent":[
		{"text":"Long River S1","isChecked":true},
		{"text":"Long River S2 (Kaigan Arc)","isChecked":true},
		{"text":"Long River S3 (Epilogue)","isChecked":true}]}`
	if err := os.WriteFile(export, []byte(note), 0o644); err != nil {
		s.t.Fatal(err)
	}
	out, err := exec.Command(appBinary, "import", "keep", "-lines", export).Output()
	if err != nil {
		s.t.Fatalf("lines: %v", err)
	}
	seasons := map[string]map[string]any{
		"Long River S1":              {"season": 1},
		"Long River S2 (Kaigan Arc)": {"season": 2, "season_title": "Kaigan Arc"},
		"Long River S3 (Epilogue)":   {"season": 3, "season_title": "Epilogue"},
	}
	var extracted bytes.Buffer
	for sc := bufio.NewScanner(bytes.NewReader(out)); sc.Scan(); {
		var l struct{ Ref, Text string }
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil || seasons[l.Text] == nil {
			continue
		}
		item := map[string]any{"key": "show:long-river", "type": "show", "title": "Long River", "anime": true, "status": "done"}
		for k, v := range seasons[l.Text] {
			item[k] = v
		}
		json.NewEncoder(&extracted).Encode(map[string]any{"ref": l.Ref, "items": []any{item}})
	}
	jsonl := filepath.Join(dir, "extracted.jsonl")
	if err := os.WriteFile(jsonl, extracted.Bytes(), 0o644); err != nil {
		s.t.Fatal(err)
	}
	cmd := exec.Command(appBinary, "import", "keep", "-commit", "-kind", "watch", "-login", login, export, jsonl)
	cmd.Env = append(append([]string(nil), s.env...), "BUTACA_BACKUP_DIR="+s.t.TempDir())
	if out, err := cmd.CombinedOutput(); err != nil {
		s.t.Fatalf("import: %v\n%s", err, out)
	}
}

func TestReviewAnimeSeasons(t *testing.T) {
	var requests atomic.Int32
	anilist := fakeAniList(t, &requests)
	s := start(t, withEnv("BUTACA_ANILIST_API_BASE="+anilist.URL))
	s.importAnime()

	s.open("/review")
	s.tapToLoad(`form[action="/review/match"] button`)
	// The job searches AniList, picks Long River and walks it; its third
	// season matches nothing, so the show waits with proposed seasons.
	items := `main ul.rows a.title[href^="/review/"]`
	deadline := time.Now().Add(stepTimeout)
	for {
		s.open("/review")
		if s.count(items) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("matching didn't finish: %d items to review", s.count(items))
		}
		time.Sleep(200 * time.Millisecond)
	}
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
	s.wantContains("main", "Matched: 1")
	s.wantContains("main", "Nothing to review.")
	if n := requests.Load(); n != 2 {
		t.Errorf("%d AniList requests, want 2 (one search, one walk)", n)
	}
}
