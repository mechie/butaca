package store

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"
	"testing"
)

// unscoped are the exported Store methods that take no user ID, and why
// that's safe. Every other method takes userID and scopes its queries by
// it; a new method without one needs a line here, which is the moment to
// check nothing reaches it with an ID from a request.
var unscoped = map[string]string{
	"EnsureUser":                 "finds or makes the user for a login; the login comes from Tailscale",
	"SteamUserIDs":               "the background Steam sync's list of users to sync",
	"ApplyAnimeChain":            "a shared AniList show's seasons, from the background chain walk",
	"SetAnimeChainSnapshot":      "a shared AniList show's chain snapshot, from the background walk",
	"AnimeShowsToWalk":           "the background chain walk's list of shared shows",
	"QueueAnimeMoves":            "background: TMDB anime works to move to AniList, matched per user afterwards",
	"SetCover":                   "a provider work's cover file, once downloaded: the work ID is the store's (from a catalog add or the background retry), never a request's",
	"ProviderWorks":              "the background refresh's list of shared provider works",
	"TMDBShowsToRefresh":         "the background refresh's list of shared TMDB shows",
	"Work":                       "a shared provider work, for the background refresh",
	"RefreshWork":                "rewrites a shared provider work's data, from the background refresh",
	"DropProviderData":           "drops a shared work's provider data when the provider no longer has it",
	"UntitledTMDBWorks":          "the background Catalan-titles fetch's list of shared TMDB works",
	"UnrecordedOpenLibraryWorks": "the background description fetch's list of shared Open Library works",
	"AnimeWorksToLink":           "the background Wikidata linking's list of shared AniList works",
	"SetLinks":                   "a shared work's links elsewhere, from the background Wikidata linking",
	"ApplySeries":                "a shared collection from a provider series and its shared works, from the background series sync",
	"SeriesToSync":               "the background series sync's list of provider series",
	"UnsyncedSeries":             "a shared work's provider series, for the background sync after an add",
}

// TestStoreMethodsTakeUserID checks CLAUDE.md's rule that every store
// method takes the user ID, with unscoped as the exceptions.
func TestStoreMethodsTakeUserID(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, f := range files {
		name := f.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || !fn.Name.IsExported() || !isStoreRecv(fn.Recv) {
				continue
			}
			seen[fn.Name.Name] = true
			takes := slices.ContainsFunc(fn.Type.Params.List, func(p *ast.Field) bool {
				return slices.ContainsFunc(p.Names, func(n *ast.Ident) bool { return n.Name == "userID" })
			})
			_, excused := unscoped[fn.Name.Name]
			switch {
			case !takes && !excused:
				t.Errorf("%s: Store.%s takes no userID: scope it by the user, or add it to unscoped with why it's safe",
					fset.Position(fn.Pos()), fn.Name.Name)
			case takes && excused:
				t.Errorf("Store.%s takes userID now: take it out of unscoped", fn.Name.Name)
			}
		}
	}
	for name := range unscoped {
		if !seen[name] {
			t.Errorf("unscoped lists Store.%s, which doesn't exist", name)
		}
	}
}

func isStoreRecv(recv *ast.FieldList) bool {
	if len(recv.List) != 1 {
		return false
	}
	star, ok := recv.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	id, ok := star.X.(*ast.Ident)
	return ok && id.Name == "Store"
}
