package web

import "net/http"

// router is what routes registers on: an *http.ServeMux, or the route
// list a test reads (sweep_test.go checks every route against a table).
type router interface {
	HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request))
}

func (s *server) routes(mux router) {
	mux.HandleFunc("GET /{$}", s.home)
	mux.HandleFunc("GET /manifest.webmanifest", s.manifest)
	mux.HandleFunc("GET /sw.js", s.serviceWorker)
	mux.HandleFunc("GET /offline", s.offline)

	mux.HandleFunc("GET /add", s.addForm)
	mux.HandleFunc("GET /add/local", s.addLocal)
	mux.HandleFunc("POST /add", s.add)
	mux.HandleFunc("POST /add/catalog", s.addCatalog)
	mux.HandleFunc("GET /add/thumb", s.thumb)
	mux.HandleFunc("GET /covers/{name}", s.cover)
	mux.HandleFunc("GET /share", s.share)
	mux.HandleFunc("POST /share", s.shareSave)

	mux.HandleFunc("GET /entries/{id}", s.entry)
	mux.HandleFunc("GET /entries/{id}/edit", s.entryEditForm)
	mux.HandleFunc("POST /entries/{id}/edit", s.entryEdit)
	mux.HandleFunc("GET /entries/{id}/delete", s.entryDeleteConfirm)
	mux.HandleFunc("POST /entries/{id}/delete", s.entryDelete)
	mux.HandleFunc("POST /entries/{id}/backlog", s.entryBacklog)
	mux.HandleFunc("POST /entries/{id}/move", s.entryMove)
	mux.HandleFunc("POST /entries/{id}/score", s.entryScore)
	mux.HandleFunc("POST /entries/{id}/seasons", s.entryAddSeason)
	mux.HandleFunc("POST /entries/{id}/seasons/{season}/remove", s.entryRemoveSeason)
	mux.HandleFunc("GET /entries/{id}/log", s.logForm)
	mux.HandleFunc("POST /entries/{id}/log", s.log)
	mux.HandleFunc("POST /entries/{id}/still", s.entryStill)
	mux.HandleFunc("POST /entries/{id}/activity", s.entryActivity)
	mux.HandleFunc("POST /entries/{id}/recommendations", s.entryRecommend)
	mux.HandleFunc("POST /entries/{id}/tags", s.entryTag)
	mux.HandleFunc("POST /entries/{id}/tags/{tag}/remove", s.entryUntag)
	mux.HandleFunc("GET /entries/{id}/match", s.rematchForm)
	mux.HandleFunc("POST /entries/{id}/match", s.rematch)
	mux.HandleFunc("GET /entries/{id}/history", s.entryHistory)
	mux.HandleFunc("GET /entries/{id}/history/{change}/undo", s.undoConfirm)
	mux.HandleFunc("POST /entries/{id}/history/{change}/undo", s.undo)
	mux.HandleFunc("POST /entries/{id}/undo", s.undoTap)
	mux.HandleFunc("POST /entries/{id}/plays", s.playAdd)
	mux.HandleFunc("GET /plays/{id}/delete", s.playDeleteConfirm)
	mux.HandleFunc("POST /plays/{id}/delete", s.playDelete)

	mux.HandleFunc("GET /passes/{id}/edit", s.passEditForm)
	mux.HandleFunc("POST /passes/{id}/edit", s.passEdit)
	mux.HandleFunc("GET /passes/{id}/delete", s.passDeleteConfirm)
	mux.HandleFunc("POST /passes/{id}/delete", s.passDelete)
	mux.HandleFunc("GET /passes/{id}/finish", s.finishForm)
	mux.HandleFunc("POST /passes/{id}/finish", s.finish)
	mux.HandleFunc("POST /passes/{id}/status", s.passStatus)
	mux.HandleFunc("GET /passes/{id}/split", s.splitForm)
	mux.HandleFunc("POST /passes/{id}/split", s.split)

	mux.HandleFunc("GET /activity/{id}/delete", s.activityDeleteConfirm)
	mux.HandleFunc("POST /activity/{id}/delete", s.activityDelete)
	mux.HandleFunc("GET /recommendations/{id}/delete", s.recommendationDeleteConfirm)
	mux.HandleFunc("POST /recommendations/{id}/delete", s.recommendationDelete)

	mux.HandleFunc("GET /library", s.library)
	mux.HandleFunc("POST /views", s.viewSave)
	mux.HandleFunc("GET /views/{id}/delete", s.viewDeleteConfirm)
	mux.HandleFunc("POST /views/{id}/delete", s.viewDelete)
	mux.HandleFunc("GET /year", s.yearMoved)
	mux.HandleFunc("GET /year/{year}", s.yearMoved)
	mux.HandleFunc("GET /year/{year}/rank/{type}", s.ranking)
	mux.HandleFunc("POST /year/{year}/rank/{type}/{id}/add", s.rankingAdd)
	mux.HandleFunc("POST /year/{year}/rank/{type}/{id}/remove", s.rankingRemove)
	mux.HandleFunc("POST /year/{year}/rank/{type}/{id}/move", s.rankingMove)
	mux.HandleFunc("GET /backlog", s.backlog)
	mux.HandleFunc("GET /stats", s.statsYear)
	mux.HandleFunc("GET /stats/all", s.statsAll)
	mux.HandleFunc("GET /stats/{year}", s.statsYear)
	mux.HandleFunc("GET /rate", s.rate)
	mux.HandleFunc("POST /rate", s.rateSave)

	mux.HandleFunc("GET /collections", s.collections)
	mux.HandleFunc("POST /collections", s.collectionAdd)
	mux.HandleFunc("GET /collections/{id}", s.collection)
	mux.HandleFunc("POST /collections/{id}/edit", s.collectionEdit)
	mux.HandleFunc("GET /collections/{id}/delete", s.collectionDeleteConfirm)
	mux.HandleFunc("POST /collections/{id}/delete", s.collectionDelete)
	mux.HandleFunc("POST /collections/{id}/works/{work}/move", s.collectionMove)
	mux.HandleFunc("POST /collections/{id}/works/{work}/remove", s.collectionRemove)
	mux.HandleFunc("POST /entries/{id}/collections", s.entryCollect)

	mux.HandleFunc("GET /people", s.people)
	mux.HandleFunc("POST /people", s.personAdd)
	mux.HandleFunc("GET /people/{id}", s.person)
	mux.HandleFunc("POST /people/{id}/edit", s.personEdit)
	mux.HandleFunc("POST /people/{id}/merge", s.personMerge)
	mux.HandleFunc("GET /people/{id}/delete", s.personDeleteConfirm)
	mux.HandleFunc("POST /people/{id}/delete", s.personDelete)

	mux.HandleFunc("GET /trash", s.trash)
	mux.HandleFunc("POST /trash/restore", s.restore)

	mux.HandleFunc("GET /review", s.review)
	mux.HandleFunc("POST /review/match", s.reviewMatch)
	mux.HandleFunc("GET /review/{id}", s.reviewItem)
	mux.HandleFunc("POST /review/{id}/pick", s.reviewPick)
	mux.HandleFunc("POST /review/{id}/keep", s.reviewKeep)
	mux.HandleFunc("POST /review/{id}/seasons", s.reviewSeasons)

	mux.HandleFunc("GET /settings", s.settings)
	mux.HandleFunc("POST /settings", s.settingsSave)
	mux.HandleFunc("POST /settings/steam", s.steamIDSave)
	mux.HandleFunc("POST /settings/steam/sync", s.steamSyncNow)
	mux.HandleFunc("POST /settings/connections/{id}/revoke", s.grantRevoke)

	mux.HandleFunc("GET /oauth/authorize", s.authorize)
	mux.HandleFunc("POST /oauth/authorize", s.authorize)

	mux.HandleFunc("GET /steam", s.steamInbox)
	mux.HandleFunc("POST /steam/{app}/track", s.steamTrack)
	mux.HandleFunc("POST /steam/{app}/ignore", s.steamIgnore)

	mux.HandleFunc("GET /export/{format}", s.export)

	mux.HandleFunc("/", s.notFound)
}
