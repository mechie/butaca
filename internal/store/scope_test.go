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

// sharedMethods are Shared's methods, which take no user ID, and why that's
// safe. A new one needs a line here, which is the moment to check nothing
// reaches it with an ID from a request.
var sharedMethods = map[string]string{
	"EnsureUser":                  "finds or makes the user for a login; the login comes from Tailscale",
	"ImportAntennaPodLogin":       "the command line's AntennaPod import, for the user its operator names by login",
	"SteamUserIDs":                "the background Steam sync's list of users to sync",
	"StoresToSync":                "the background store sync's list of accounts to read",
	"StoreUsersToMatch":           "the background store matching's list of users with games to ask IGDB about",
	"ApplyAnimeChain":             "a shared AniList show's seasons, from the background chain walk",
	"SetAnimeChainSnapshot":       "a shared AniList show's chain snapshot, from the background walk",
	"AnimeShowsToWalk":            "the background chain walk's list of shared shows",
	"QueueAnimeMoves":             "background: TMDB anime works to move to AniList, matched per user afterwards",
	"StuckMatches":                "background: every user's pending matches no job is left for, each queued or failed as its own user's",
	"SetCover":                    "a provider work's cover file, once downloaded: the work ID is the store's (from a catalog add or the background retry), never a request's",
	"ProviderWorks":               "the background refresh's list of shared provider works",
	"ExpiredWorks":                "the background refresh's list of shared provider works past the age limit",
	"GamesToCome":                 "the background refresh's list of shared games not out yet",
	"TMDBShowsToRefresh":          "the background refresh's list of shared TMDB shows",
	"Seasons":                     "a shared show's seasons, for the background episodes fetch",
	"SetSeasonEpisodes":           "stores a shared season's episodes from its provider",
	"TMDBShowsWithoutEpisodes":    "the background episodes fetch's list of shared TMDB shows",
	"AniListFilmsWithoutDuration": "the background refresh's list of shared AniList films",
	"WorksWithoutGenres":          "the background refresh's list of shared works fetched without genres",
	"DropExpiredSeasons":          "drops shared seasons' provider data past its age limit",
	"Work":                        "a shared provider work, for the background refresh",
	"RefreshWork":                 "rewrites a shared provider work's data, from the background refresh",
	"DropProviderData":            "drops a shared work's provider data when the provider no longer has it",
	"UntitledTMDBWorks":           "the background Catalan-titles fetch's list of shared TMDB works",
	"AnimeWorksToLink":            "the background Wikidata linking's list of shared AniList works",
	"UndatedTMDBWorks":            "the background Wikidata lookup's list of shared TMDB works",
	"SetUndatedRelease":           "a shared work's release date, from the background Wikidata lookup",
	"SetLinks":                    "a shared work's links elsewhere, from the background Wikidata linking",
	"ApplySeries":                 "a shared collection from a provider series and its shared works, from the background series sync",
	"Together":                    "only opens a transaction: the methods called in it take the user ID",
	"SeriesToSync":                "the background series sync's list of provider series",
	"UnsyncedSeries":              "a shared work's provider series, for the background sync after an add",
	"SteamAchievements":           "what a Steam game's achievements are, the same for everyone, for the background sync",
	"SaveSteamAchievements":       "what a Steam game's achievements are, from the background sync",
	"SteamIconsToFetch":           "the background sync's list of a Steam game's icons to download",
	"SetSteamIcon":                "a Steam game's icon file, once the background sync downloaded it",
}

// TestStoreMethodsTakeUserID checks CLAUDE.md's rule that every Store
// method takes the user ID; what can't is on Shared, listed in sharedMethods.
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
			if !ok || fn.Recv == nil || !fn.Name.IsExported() {
				continue
			}
			takes := slices.ContainsFunc(fn.Type.Params.List, func(p *ast.Field) bool {
				return slices.ContainsFunc(p.Names, func(n *ast.Ident) bool { return n.Name == "userID" })
			})
			_, listed := sharedMethods[fn.Name.Name]
			switch recvName(fn.Recv) {
			case "Store":
				if !takes {
					t.Errorf("%s: Store.%s takes no userID: scope it by the user, or move it to Shared if no user owns what it touches",
						fset.Position(fn.Pos()), fn.Name.Name)
				}
			case "Shared":
				seen[fn.Name.Name] = true
				switch {
				case takes:
					t.Errorf("%s: Shared.%s takes userID: it belongs on Store", fset.Position(fn.Pos()), fn.Name.Name)
				case !listed:
					t.Errorf("%s: Shared.%s isn't in sharedMethods: add it with why it's safe", fset.Position(fn.Pos()), fn.Name.Name)
				}
			}
		}
	}
	for name := range sharedMethods {
		if !seen[name] {
			t.Errorf("sharedMethods lists Shared.%s, which doesn't exist", name)
		}
	}
}

func recvName(recv *ast.FieldList) string {
	if len(recv.List) != 1 {
		return ""
	}
	star, ok := recv.List[0].Type.(*ast.StarExpr)
	if !ok {
		return ""
	}
	if id, ok := star.X.(*ast.Ident); ok {
		return id.Name
	}
	return ""
}
