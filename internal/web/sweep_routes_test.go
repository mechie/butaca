package web

import "net/http"

// sweepRoute is one registered route and how to call it.
type sweepRoute struct {
	pattern string
	// ids selects one row of the user's IDs (?1 is the user ID): a column
	// per path wildcard and per {placeholder} in form. Columns in rawCols
	// are used as they are; the rest are row IDs, encoded and swapped.
	// {plan} is no column: it's what merging entry id with from would do.
	ids string
	// form is the POST body, or the GET query, with {column} placeholders.
	form string
	// invalid is a POST body the route refuses, with {column}
	// placeholders; {long} is text longer than any field takes
	// (TestFormErrors).
	invalid string
	// want is the status of robin's own request; 0 means 200 for GET, 303
	// for POST.
	want int
	// leaks says why this route may show row IDs as integers.
	leaks string
	// missing is, for a column that isn't a row ID, a value naming
	// nothing; with it the column is swapped like a row ID.
	missing map[string]string
	// common are columns that are rows of shared works, which every user
	// has the same.
	common string
	// again says why a route already in the table is called a second
	// way, on other rows.
	again string
}

// rawCols are wildcards and fields that aren't row IDs.
var rawCols = map[string]bool{"service": true, "year": true, "type": true, "format": true, "app": true, "name": true, "seed": true, "anilist1": true, "anilist2": true, "card": true}

// Queries for rows of the user's (?1) that sweepRoutes share.
const (
	anyEntry   = `SELECT id FROM library_entries WHERE user_id = ?1 AND deleted_at IS NULL ORDER BY id LIMIT 1`
	lastSeason = `SELECT e.id, s.id AS season FROM library_entries e JOIN works s ON s.parent_id = e.work_id AND s.deleted_at IS NULL AND s.is_custom = 1
		WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND s.sort_index = (SELECT max(o.sort_index) FROM works o WHERE o.parent_id = s.parent_id AND o.deleted_at IS NULL)
			AND NOT EXISTS (SELECT 1 FROM passes p WHERE p.season_work_id = s.id AND p.deleted_at IS NULL) ORDER BY e.id LIMIT 1`
	showEntry   = `SELECT e.id FROM library_entries e JOIN works w ON w.id = e.work_id WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND w.type = 'show' AND w.created_by = ?1 ORDER BY e.id LIMIT 1`
	sourceEntry = `SELECT e.id FROM library_entries e JOIN works w ON w.id = e.work_id WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND w.is_custom = 0 ORDER BY e.id LIMIT 1`
	customEntry = `SELECT e.id FROM library_entries e JOIN works w ON w.id = e.work_id WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND w.is_custom = 1 ORDER BY e.id LIMIT 1`
	gameEntry   = `SELECT e.id FROM library_entries e JOIN works w ON w.id = e.work_id WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND w.type = 'board_game' ORDER BY e.id LIMIT 1`
	backlog2    = `SELECT a.id, b.id AS before FROM library_entries a JOIN works aw ON aw.id = a.work_id
		JOIN library_entries b ON b.user_id = a.user_id AND b.in_backlog = 1 AND b.deleted_at IS NULL AND b.id <> a.id JOIN works bw ON bw.id = b.work_id AND bw.type = aw.type
		WHERE a.user_id = ?1 AND a.in_backlog = 1 AND a.deleted_at IS NULL ORDER BY a.id, b.id LIMIT 1`
	// The first of a backlog of more than two.
	backlogFirst = `SELECT id FROM library_entries WHERE user_id = ?1 AND in_backlog = 1 AND deleted_at IS NULL ORDER BY backlog_rank LIMIT 1`
	anyPass      = `SELECT p.id FROM passes p JOIN library_entries e ON e.id = p.entry_id WHERE e.user_id = ?1 AND p.deleted_at IS NULL AND e.deleted_at IS NULL ORDER BY p.id LIMIT 1`
	openPass     = `SELECT p.id FROM passes p JOIN library_entries e ON e.id = p.entry_id WHERE e.user_id = ?1 AND p.deleted_at IS NULL AND e.deleted_at IS NULL AND p.status = 'in_progress' ORDER BY p.id LIMIT 1`
	wholePass    = `SELECT p.id FROM passes p JOIN library_entries e ON e.id = p.entry_id JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ?1 AND p.deleted_at IS NULL AND e.deleted_at IS NULL AND p.season_work_id IS NULL AND w.type = 'show'
			AND EXISTS (SELECT 1 FROM works s WHERE s.parent_id = w.id AND s.deleted_at IS NULL) ORDER BY p.id LIMIT 1`
	wholeSplit = `SELECT p.id, s.id AS season FROM passes p JOIN library_entries e ON e.id = p.entry_id JOIN works s ON s.parent_id = e.work_id AND s.deleted_at IS NULL
		WHERE e.user_id = ?1 AND s.created_by = ?1 AND p.deleted_at IS NULL AND e.deleted_at IS NULL AND p.season_work_id IS NULL ORDER BY p.id, s.sort_index LIMIT 1`
	anyPlay   = `SELECT p.id FROM plays p JOIN library_entries e ON e.id = p.entry_id WHERE e.user_id = ?1 AND p.deleted_at IS NULL ORDER BY p.id LIMIT 1`
	anyAct    = `SELECT a.id FROM activity a JOIN library_entries e ON e.id = a.entry_id WHERE e.user_id = ?1 AND a.deleted_at IS NULL ORDER BY a.id LIMIT 1`
	anyRec    = `SELECT r.id FROM recommendations r JOIN library_entries e ON e.id = r.entry_id WHERE e.user_id = ?1 AND r.deleted_at IS NULL ORDER BY r.id LIMIT 1`
	entryTag  = `SELECT et.entry_id AS id, et.tag_id AS tag FROM entry_tags et JOIN tags t ON t.id = et.tag_id WHERE t.user_id = ?1 AND t.deleted_at IS NULL ORDER BY 1, 2 LIMIT 1`
	entryEdit = `SELECT c.row_id AS id, c.id AS change FROM change_log c WHERE c.user_id = ?1 AND c.table_name = 'library_entries' AND c.op = 'update'
		AND c.before ->> 'work_id' = c.after ->> 'work_id' ORDER BY c.id LIMIT 1`
	// A play and who was on it.
	playedWith = `SELECT p.id, pp.person_id AS who FROM plays p JOIN library_entries e ON e.id = p.entry_id JOIN play_players pp ON pp.play_id = p.id
		JOIN people pe ON pe.id = pp.person_id AND pe.deleted_at IS NULL WHERE e.user_id = ?1 AND p.deleted_at IS NULL ORDER BY p.id, who LIMIT 1`
	anyView = `SELECT id FROM saved_views WHERE user_id = ?1 AND deleted_at IS NULL ORDER BY id LIMIT 1`
	anyColl = `SELECT id FROM collections WHERE user_id = ?1 AND deleted_at IS NULL ORDER BY id LIMIT 1`
	// A collection of the user's, and an entry it lacks.
	collFill = `SELECT c.id, (SELECT e.id FROM library_entries e WHERE e.user_id = ?1 AND e.deleted_at IS NULL
			AND e.work_id NOT IN (SELECT work_id FROM collection_works WHERE collection_id = c.id) ORDER BY e.id LIMIT 1) AS entry
		FROM collections c WHERE c.user_id = ?1 AND c.deleted_at IS NULL ORDER BY c.id LIMIT 1`
	// A shared series only the user reads (sweepSeries), and its next entry.
	ownSeries = `SELECT c.id FROM collections c WHERE c.user_id IS NULL AND c.name LIKE 'Sweep Saga %'
		AND EXISTS (SELECT 1 FROM collection_works cw JOIN library_entries e ON e.work_id = cw.work_id WHERE cw.collection_id = c.id AND e.user_id = ?1)
		ORDER BY c.id LIMIT 1`
	seriesNext = `SELECT cw.work_id AS id FROM collection_works cw JOIN collections c ON c.id = cw.collection_id
		WHERE c.user_id IS NULL AND c.name LIKE 'Sweep Saga %' AND cw.number = '2'
		AND EXISTS (SELECT 1 FROM collection_works v JOIN library_entries e ON e.work_id = v.work_id WHERE v.collection_id = c.id AND e.user_id = ?1)
		ORDER BY 1 LIMIT 1`
	// That next entry with its series.
	seriesWork = `SELECT cw.collection_id AS id, cw.work_id AS work FROM collection_works cw JOIN collections c ON c.id = cw.collection_id
		WHERE c.user_id IS NULL AND c.name LIKE 'Sweep Saga %' AND cw.number = '2'
		AND EXISTS (SELECT 1 FROM collection_works v JOIN library_entries e ON e.work_id = v.work_id WHERE v.collection_id = c.id AND e.user_id = ?1)
		ORDER BY 1 LIMIT 1`
	// A work with two or more after it, to move down twice (sweepCollection).
	collWork = `SELECT cw.collection_id AS id, cw.work_id AS work FROM collection_works cw JOIN collections c ON c.id = cw.collection_id JOIN works w ON w.id = cw.work_id
		WHERE c.user_id = ?1 AND c.deleted_at IS NULL AND w.created_by = ?1
		AND (SELECT count(*) FROM collection_works o WHERE o.collection_id = c.id AND o.position > cw.position) >= 2 ORDER BY 1, 2 LIMIT 1`
	// A work and one two places below, to drop it on.
	collDrop = `SELECT cw.collection_id AS id, cw.work_id AS work, o.work_id AS before FROM collection_works cw JOIN collections c ON c.id = cw.collection_id
		JOIN collection_works o ON o.collection_id = c.id AND o.position >= cw.position + 2
		JOIN works w ON w.id = cw.work_id JOIN works ow ON ow.id = o.work_id
		WHERE c.user_id = ?1 AND c.deleted_at IS NULL AND w.created_by = ?1 AND ow.created_by = ?1 ORDER BY 1, 2, 3 LIMIT 1`
	twoPeople = `SELECT a.id, b.id AS "from" FROM people a JOIN people b ON b.user_id = a.user_id AND b.id <> a.id AND b.deleted_at IS NULL WHERE a.user_id = ?1 AND a.deleted_at IS NULL ORDER BY a.id, b.id LIMIT 1`
	// A title the health page finds without a cover, and one the user
	// said isn't a problem.
	coverless = `SELECT e.id AS a FROM library_entries e JOIN works w ON w.id = e.work_id WHERE e.user_id = ?1 AND e.deleted_at IS NULL
		AND w.is_custom = 1 AND w.cover_path IS NULL AND w.type NOT IN ('live_event', 'other')
		AND NOT EXISTS (SELECT 1 FROM matches m WHERE m.work_id = w.id AND m.status IN ('pending', 'review'))
		AND NOT EXISTS (SELECT 1 FROM health_dismissals d WHERE d.entry_id = e.id AND d.deleted_at IS NULL) ORDER BY e.id LIMIT 1`
	dismissed = `SELECT entry_id AS a FROM health_dismissals WHERE user_id = ?1 AND problem = 'covers' AND deleted_at IS NULL ORDER BY id LIMIT 1`
	// A title Library health finds twice, the one a merge keeps first, and
	// the watch on both that the other has.
	twoTitles = `SELECT k.id, h.id AS "from", hp.id AS pass, kp.id AS "with" FROM library_entries k JOIN works kw ON kw.id = k.work_id AND NOT kw.is_custom
		JOIN library_entries h ON h.user_id = k.user_id AND h.deleted_at IS NULL JOIN works hw ON hw.id = h.work_id AND hw.is_custom AND hw.title = kw.title
		JOIN passes kp ON kp.entry_id = k.id JOIN passes hp ON hp.entry_id = h.id AND hp.finished = kp.finished
		WHERE k.user_id = ?1 AND k.deleted_at IS NULL AND kw.title = 'Low Tide Crossing'`
	// An anime entered by hand too: S1 on both, S2, and one AniList lacks.
	twoAnime = `SELECT k.id, h.id AS "from", k1.id AS k1, k2.id AS k2, k3.id AS k3, k4.id AS k4, h1.id AS h1, h2.id AS h2, h5.id AS h5, hp.id AS pass, kp.id AS "with" FROM library_entries k
		JOIN works kw ON kw.id = k.work_id AND kw.external_ids ->> '$.anilist' IS NOT NULL
		JOIN works hw ON hw.title = kw.title AND hw.type = 'show' AND hw.is_custom JOIN library_entries h ON h.work_id = hw.id AND h.user_id = k.user_id
		JOIN works k1 ON k1.parent_id = kw.id AND k1.sort_index = 1 JOIN works k2 ON k2.parent_id = kw.id AND k2.sort_index = 2
		JOIN works k3 ON k3.parent_id = kw.id AND k3.sort_index = 3 JOIN works k4 ON k4.parent_id = kw.id AND k4.sort_index = 4
		JOIN works h1 ON h1.parent_id = hw.id AND h1.sort_index = 1 JOIN works h2 ON h2.parent_id = hw.id AND h2.sort_index = 2 JOIN works h5 ON h5.parent_id = hw.id AND h5.sort_index = 5
		JOIN passes hp ON hp.season_work_id = h1.id AND hp.entry_id = h.id JOIN passes kp ON kp.season_work_id = k1.id AND kp.entry_id = k.id
		WHERE k.user_id = ?1 AND k.deleted_at IS NULL AND h.deleted_at IS NULL AND kw.title = 'Starlight Courier'`
	// An import under review that's a film in the library.
	reviewHad = `SELECT k.id, h.id AS "from", m.id AS review FROM matches m, json_each(m.candidates) c
		JOIN works kw ON kw.type = 'movie' AND CAST(kw.external_ids ->> '$.tmdb' AS TEXT) = c.value ->> '$.id' AND c.value ->> '$.source' = 'tmdb'
		JOIN library_entries k ON k.work_id = kw.id AND k.user_id = m.user_id AND k.deleted_at IS NULL
		JOIN library_entries h ON h.work_id = m.work_id AND h.user_id = m.user_id AND h.deleted_at IS NULL
		WHERE m.user_id = ?1 AND m.status = 'review' AND h.id <> k.id ORDER BY m.id LIMIT 1`
	// A show from TMDB with both its seasons watched, and AniList's of it,
	// which the user doesn't have.
	matchShow = `SELECT e.id, a.external_ids ->> '$.anilist' AS anilist1, a1.id AS a1, a2.id AS a2, a3.id AS a3, t1.id AS t1, t2.id AS t2 FROM library_entries e
		JOIN works t ON t.id = e.work_id JOIN works a ON a.title = t.title AND a.parent_id IS NULL AND a.external_ids ->> '$.anilist' IS NOT NULL
		JOIN works a1 ON a1.parent_id = a.id AND a1.sort_index = 1 JOIN works a2 ON a2.parent_id = a.id AND a2.sort_index = 2 JOIN works a3 ON a3.parent_id = a.id AND a3.sort_index = 3
		JOIN works t1 ON t1.parent_id = t.id AND t1.sort_index = 1 JOIN works t2 ON t2.parent_id = t.id AND t2.sort_index = 2
		WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND t.title = 'Lighthouse Club'`
	// A playthrough on no store, of a game owned on several, Epic too.
	storeless = `SELECT p.id FROM v_passes p WHERE p.user_id = ?1 AND p.service IS NULL AND p.entry_id IN
		(SELECT entry_id FROM entry_owned WHERE service = 'epic' AND state = 'owned') ORDER BY p.id LIMIT 1`
	stillPlaying = `SELECT p.id FROM passes p JOIN library_entries e ON e.id = p.entry_id JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ?1 AND p.status = 'in_progress' AND p.deleted_at IS NULL AND w.external_ids ->> '$.steam' IS NOT NULL LIMIT 1`
	// A finished playthrough with no hours or dates, and a long break.
	brokenPlay  = `SELECT e.id FROM library_entries e JOIN works w ON w.id = e.work_id WHERE e.user_id = ?1 AND CAST(w.external_ids ->> '$.steam' AS INTEGER) = 3910017`
	filledHours = `SELECT max(c.id) AS change FROM change_log c WHERE c.user_id = ?1 AND c.table_name = 'passes' AND c.op = 'update'`
	anyPerson   = `SELECT id FROM people WHERE user_id = ?1 AND deleted_at IS NULL ORDER BY id LIMIT 1`
	trashed     = `SELECT id FROM library_entries WHERE user_id = ?1 AND deleted_at IS NOT NULL AND merged_into IS NULL ORDER BY id LIMIT 1`
	reviewItem  = `SELECT id FROM matches WHERE user_id = ?1 AND status = 'review' ORDER BY id LIMIT 1`
	reviewFilm  = `SELECT id FROM matches WHERE user_id = ?1 AND status = 'review' AND json_extract(hints, '$.key') LIKE 'movie:%' ORDER BY id LIMIT 1`
	openBook    = `SELECT e.id FROM matches m JOIN library_entries e ON e.work_id = m.work_id AND e.user_id = m.user_id JOIN works w ON w.id = m.work_id
		WHERE m.user_id = ?1 AND m.status = 'review' AND w.type = 'book' ORDER BY m.id LIMIT 1`
	reviewAnime = `SELECT id, json_extract(proposal, '$.seed') AS seed,
		json_extract(proposal, '$.seasons[0].work_id') AS s1, json_extract(proposal, '$.seasons[0].anilist') AS anilist1,
		json_extract(proposal, '$.seasons[1].work_id') AS s2, json_extract(proposal, '$.seasons[1].anilist') AS anilist2
		FROM matches WHERE user_id = ?1 AND status = 'review' AND proposal ->> '$.chain' IS NOT NULL ORDER BY id LIMIT 1`
	grant      = `SELECT id FROM oauth_grants WHERE user_id = ?1 AND client_id IS NOT NULL ORDER BY id LIMIT 1`
	token      = `SELECT id FROM oauth_grants WHERE user_id = ?1 AND client_id IS NULL ORDER BY id LIMIT 1`
	writeGrant = `SELECT id FROM oauth_grants WHERE user_id = ?1 AND scope LIKE '%library:write%' ORDER BY id LIMIT 1`
	endedGrant = `SELECT id FROM oauth_grants WHERE user_id = ?1 AND revoked_at IS NOT NULL ORDER BY id LIMIT 1`
	action     = `SELECT id FROM agent_actions WHERE user_id = ?1 AND undone_at IS NULL ORDER BY id DESC LIMIT 1`
	ranked     = `SELECT r.year, w.type, r.entry_id AS id FROM year_ranks r JOIN library_entries e ON e.id = r.entry_id JOIN works w ON w.id = e.work_id WHERE r.user_id = ?1 ORDER BY r.year DESC, r.rank LIMIT 1`
	unranked   = `SELECT y.year, w.type, e.id FROM v_entry_years y JOIN library_entries e ON e.id = y.entry_id AND e.deleted_at IS NULL JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ?1 AND NOT EXISTS (SELECT 1 FROM year_ranks r WHERE r.entry_id = e.id AND r.year = y.year) ORDER BY y.year DESC, e.id LIMIT 1`
	storeGame  = `SELECT id FROM store_games WHERE user_id = ?1 AND service = 'gog' AND name = 'Vesper Rail'`
	steamApp   = `SELECT app_id AS app FROM steam_games WHERE user_id = ?1 AND ignored_at IS NULL AND matched_at IS NULL ORDER BY app_id LIMIT 1`
	storeWish  = `SELECT id FROM store_wishes WHERE user_id = ?1 AND name = 'Tallow Street'`
	steamWish  = `SELECT app_id AS app FROM steam_wishlist WHERE user_id = ?1 AND igdb_id IS NULL AND name <> '' AND skipped_at IS NULL ORDER BY app_id LIMIT 1`
	playPaused = `SELECT p.entry_id AS id, p.id AS pass FROM passes p JOIN library_entries e ON e.id = p.entry_id JOIN works w ON w.id = e.work_id
		JOIN steam_playtime t ON t.app_id = w.external_ids ->> '$.steam' AND t.state = 'waiting' WHERE e.user_id = ?1 AND t.user_id = ?1 AND p.status = 'paused' LIMIT 1`
	playSeveral = `SELECT p.entry_id AS id FROM passes p JOIN library_entries e ON e.id = p.entry_id JOIN works w ON w.id = e.work_id
		JOIN steam_playtime t ON t.app_id = w.external_ids ->> '$.steam' AND t.state = 'waiting' WHERE e.user_id = ?1 AND t.user_id = ?1 AND p.status = 'in_progress' AND p.deleted_at IS NULL
		GROUP BY p.entry_id HAVING count(DISTINCT p.id) > 1 LIMIT 1`
	providerFilm = `SELECT e.id FROM library_entries e JOIN works w ON w.id = e.work_id WHERE e.user_id = ?1 AND e.deleted_at IS NULL
		AND w.type = 'movie' AND w.is_custom = 0 AND w.external_ids ->> '$.tmdb' IS NOT 101 ORDER BY e.id LIMIT 1`
	photo = `SELECT photo_path AS name FROM people WHERE user_id = ?1 AND photo_path IS NOT NULL ORDER BY id LIMIT 1`
	cover = `SELECT cover_path AS name FROM works w JOIN library_entries e ON e.work_id = w.id WHERE e.user_id = ?1 AND w.created_by = ?1 AND w.cover_path IS NOT NULL ORDER BY w.id LIMIT 1`
)

// sweepRoutes is every route the app registers, in routes.go's order.
var sweepRoutes = []sweepRoute{
	{pattern: "GET /{$}"},
	{pattern: "GET /manifest.webmanifest"},
	{pattern: "GET /sw.js"},
	{pattern: "GET /offline"},

	{pattern: "GET /add", form: "type=movie&q=Northbound&src=tmdb"},
	{pattern: "GET /add/local", form: "type=movie&q=North"},
	{pattern: "POST /add", form: "type=movie&title=A+Sweep+Film&release_y=2020&genre=drama&people=Sam&note=Sweep+note", invalid: "type=movie&title=&original_title=Sweep+Original&release_y=2020&genre=drama&shared=https%3A%2F%2Fwww.themoviedb.org%2Fmovie%2F101&people=Sam&note=Sweep+note"},
	{pattern: "POST /add/catalog", form: "type=movie&source=tmdb&id=101&title=Northbound"},
	{pattern: "GET /add/thumb", want: http.StatusNotFound}, // needs a signed URL from a search
	{pattern: "GET /covers/{name}", ids: cover, missing: map[string]string{"name": "aaaaaaaaaaaaaaaaaaaaaaaaaa.jpg"}},
	{pattern: "GET /photos/{name}", ids: photo, missing: map[string]string{"name": "aaaaaaaaaaaaaaaaaaaaaaaaaa.jpg"}},
	{pattern: "GET /share", form: "text=https://www.themoviedb.org/movie/101"},
	{pattern: "POST /share", form: "type=movie&source=tmdb&id=101&people=Sam&note=Sweep+note"},

	{pattern: "GET /entries/{id}", ids: anyEntry},
	{pattern: "GET /entries/{id}/edit", ids: sourceEntry},
	{pattern: "POST /entries/{id}/edit", ids: sourceEntry, form: "title=Renamed&release_y=2020", invalid: "title=Renamed&notes={long}"},
	{pattern: "GET /entries/{id}/edit", ids: customEntry, again: "a custom title's form also picks genres"},
	{pattern: "POST /entries/{id}/edit", ids: customEntry, form: "title=Renamed&release_y=2020&genre=drama", invalid: "title=Renamed&notes={long}&genre=drama",
		again: "a custom title's form also picks genres"},
	{pattern: "POST /entries/{id}/edit", ids: openBook, form: "title=Renamed&type=comic", again: "another type is matched again"},
	{pattern: "GET /entries/{id}/delete", ids: anyEntry},
	{pattern: "POST /entries/{id}/delete", ids: anyEntry},
	{pattern: "POST /entries/{id}/backlog", ids: anyEntry, form: "on=1"},
	{pattern: "POST /entries/{id}/move", ids: backlog2, form: "before={before}"},
	{pattern: "POST /entries/{id}/move", ids: backlogFirst, form: "move=down", again: "a step from where it is, not a place"},
	{pattern: "POST /entries/{id}/score", ids: gameEntry, form: "score=7", invalid: "score=11"},
	{pattern: "POST /entries/{id}/seasons", ids: showEntry},
	{pattern: "POST /entries/{id}/seasons/{season}/remove", ids: lastSeason},
	{pattern: "GET /entries/{id}/log", ids: anyEntry},
	{pattern: "POST /entries/{id}/log", ids: anyEntry, form: "status=done&finished_y=2026&score=8", invalid: "status=done&finished_y=2026&finished_m=13&score=8&notes=Sweep+notes"},
	{pattern: "GET /entries/{id}/finish", ids: customEntry},
	{pattern: "POST /entries/{id}/finish", ids: customEntry, form: "finished=2026-10-01&score=8", invalid: "finished=2026-13-01&score=8&notes=Sweep+notes"},
	{pattern: "GET /entries/{id}/start", ids: gameEntry},
	{pattern: "POST /entries/{id}/start", ids: gameEntry, form: "started_today=1&started_y=2026&notes=Again", invalid: "started_y=2026&started_m=13&notes=Again"},
	{pattern: "POST /entries/{id}/still", ids: anyEntry},
	{pattern: "POST /entries/{id}/activity", ids: anyEntry, form: "date_y=2026&note=Again", invalid: "date_y=2026&date_m=13&note=Again"},
	{pattern: "POST /entries/{id}/recommendations", ids: anyEntry, form: "people=Sam&date_y=2026", invalid: "people=&free_text=&note=Sweep+note"},
	{pattern: "POST /entries/{id}/owned", ids: brokenPlay, form: "store=gog&store=physical&platform=Switch", invalid: "store=gog&store=corner+shop&platform=Sweep+console"},
	{pattern: "POST /entries/{id}/tags", ids: anyEntry, form: "tag=sweep", invalid: "tag="},
	{pattern: "POST /entries/{id}/tags/{tag}/remove", ids: entryTag},
	{pattern: "GET /entries/{id}/match", ids: providerFilm, form: "q=Northbound&src=tmdb"},
	{pattern: "POST /entries/{id}/match", ids: providerFilm, form: "source=tmdb&work=101"},
	{pattern: "POST /entries/{id}/match", ids: matchShow, form: "source=tmdb&work=201", common: "a1 a2 a3 t1 t2", again: "a show's seasons may be asked about"},
	{pattern: "GET /entries/{id}/match/seasons", ids: matchShow, form: "source=anilist&work={anilist1}", common: "a1 a2 a3 t1 t2"},
	{pattern: "POST /entries/{id}/match/seasons", ids: matchShow, form: "source=anilist&work={anilist1}&kept_season={a1}&kept_season={a2}&kept_season={a3}&season_{t1}={a1}&season_{t2}=0",
		invalid: "source=anilist&work={anilist1}&kept_season={a1}&season_{t1}={a2}&season_{t2}=0", common: "a1 a2 a3 t1 t2"},
	{pattern: "POST /entries/{id}/refresh", ids: providerFilm},
	{pattern: "GET /entries/{id}/play", ids: playSeveral, form: "show=played"},
	{pattern: "POST /entries/{id}/play", ids: playPaused, form: "resume={pass}&show=played"},
	{pattern: "GET /entries/{id}/history", ids: anyEntry},
	{pattern: "GET /entries/{id}/history/{change}/undo", ids: entryEdit},
	{pattern: "POST /entries/{id}/history/{change}/undo", ids: entryEdit},
	{pattern: "POST /entries/{id}/undo", ids: entryEdit, form: "from={change}&to={change}"},
	{pattern: "POST /entries/{id}/plays", ids: gameEntry, form: "date=2026-10-01&outcome=competitive&won=1&player=Sam&winner=Sam", invalid: "date=2026-13-01&outcome=competitive&won=1&players=Sam"},
	{pattern: "GET /plays/{id}/edit", ids: anyPlay},
	{pattern: "POST /plays/{id}/edit", ids: playedWith, form: "date=2026-10-02&outcome=competitive&played=1&player={who}&winner={who}&players=Sweep+player",
		invalid: "date=2026-13-02&outcome=competitive&played=1&player={who}&winner={who}&players=Sweep+player&my_score=12"},
	{pattern: "GET /plays/{id}/delete", ids: anyPlay},
	{pattern: "POST /plays/{id}/delete", ids: anyPlay},

	{pattern: "GET /passes/{id}/edit", ids: anyPass},
	{pattern: "POST /passes/{id}/edit", ids: anyPass, form: "status=done&finished_y=2026&score=6", invalid: "status=done&finished_y=2026&finished_m=13&score=6&notes=Sweep+notes"},
	{pattern: "GET /passes/{id}/delete", ids: anyPass},
	{pattern: "POST /passes/{id}/delete", ids: anyPass},
	{pattern: "GET /passes/{id}/finish", ids: openPass},
	{pattern: "POST /passes/{id}/finish", ids: openPass, form: "score=9", invalid: "score=11&notes=Sweep+notes"},
	{pattern: "POST /passes/{id}/score", ids: anyPass, form: "score=6", invalid: "score=11"},
	{pattern: "POST /passes/{id}/status", ids: openPass, form: "status=paused", invalid: "status=sideways"},
	{pattern: "POST /passes/{id}/still", ids: stillPlaying},
	{pattern: "GET /passes/{id}/split", ids: wholePass},
	{pattern: "POST /passes/{id}/split", ids: wholeSplit, form: "season={season}"},

	{pattern: "GET /activity/{id}/delete", ids: anyAct},
	{pattern: "POST /activity/{id}/delete", ids: anyAct},
	{pattern: "GET /recommendations/{id}/delete", ids: anyRec},
	{pattern: "POST /recommendations/{id}/delete", ids: anyRec},

	{pattern: "GET /library", form: "status=done&type=movie&sort=type&n=2&from=1"},
	{pattern: "POST /views", form: "name=Sweep&query=status%3Ddone", invalid: "name=&query=status%3Ddone"},
	{pattern: "GET /views/{id}/delete", ids: anyView},
	{pattern: "POST /views/{id}/delete", ids: anyView},
	{pattern: "GET /year/{year}/rank/{type}", ids: ranked},
	{pattern: "POST /year/{year}/rank/{type}/{id}/add", ids: unranked},
	{pattern: "POST /year/{year}/rank/{type}/{id}/remove", ids: ranked},
	{pattern: "POST /year/{year}/rank/{type}/{id}/move", ids: ranked, form: "move=down", invalid: "move=sideways"},
	{pattern: "GET /backlog", form: "type=movie&fits=120&n=2"},
	{pattern: "GET /backlog/surprise", form: "fits=120&seed=5&place=1"},
	{pattern: "GET /stats"},
	{pattern: "GET /stats/all"},
	{pattern: "GET /stats/{year}", ids: `SELECT 2025 AS year WHERE ?1`},
	{pattern: "GET /stats/{year}/wrapped", ids: `SELECT 2025 AS year WHERE ?1`},
	{pattern: "GET /stats/{year}/wrapped/{card}", ids: `SELECT 2025 AS year, 'people.jpg' AS card WHERE ?1`, form: "names=hide"},
	{pattern: "GET /stats/{year}/wrapped.zip", ids: `SELECT 2025 AS year WHERE ?1`, form: "names=hide"},
	{pattern: "GET /stats/{year}/wrapped.css", ids: `SELECT 2025 AS year WHERE ?1`},
	{pattern: "GET /rate"},
	{pattern: "POST /rate", form: "card=_p{pass}&score=7", invalid: "card=_p{pass}&score=11", ids: `SELECT p.id AS pass FROM passes p JOIN library_entries e ON e.id = p.entry_id WHERE e.user_id = ?1 AND p.score IS NULL AND p.status = 'done' AND p.deleted_at IS NULL ORDER BY p.id LIMIT 1`},

	{pattern: "GET /collections", form: "q=a&n=2&from=1"},
	{pattern: "POST /collections", form: "name=Sweep&kind=custom", invalid: "name=&kind=series"},
	{pattern: "GET /collections/new"},
	{pattern: "GET /collections/{id}", ids: anyColl},
	{pattern: "POST /collections/{id}/edit", ids: anyColl, form: "name=Renamed&kind=custom", invalid: "name=&kind=series&notes=Sweep+notes"},
	{pattern: "GET /collections/{id}/add", ids: collFill, form: "q=a&n=2&entry={entry}"},
	{pattern: "POST /collections/{id}/works", ids: collFill, form: "entry={entry}", invalid: "q=sweep"},
	{pattern: "GET /collections/{id}/delete", ids: anyColl},
	{pattern: "POST /collections/{id}/delete", ids: anyColl},
	{pattern: "POST /collections/{id}/follow", ids: ownSeries, form: "follow=0"},
	{pattern: "POST /collections/{id}/works/{work}/move", ids: collWork, form: "move=down", invalid: "move=sideways"},
	{pattern: "POST /collections/{id}/works/{work}/move", ids: collDrop, form: "before={before}", again: "a place, not a step"},
	{pattern: "POST /collections/{id}/works/{work}/remove", ids: collWork},
	{pattern: "POST /collections/{id}/works/{work}/track", ids: seriesWork, form: "then=backlog"},
	{pattern: "POST /entries/{id}/collections", ids: anyEntry, form: "name=Sweep", invalid: "name="},

	{pattern: "GET /people", form: "q=a&n=2&from=1"},
	{pattern: "POST /people", form: "name=Quinn", invalid: "name="},
	{pattern: "GET /people/new"},
	{pattern: "GET /people/{id}", ids: anyPerson},
	{pattern: "POST /people/{id}/edit", ids: anyPerson, form: "name=Renamed", invalid: "name=&aliases=Sweep+alias&notes=Sweep+notes"},
	{pattern: "GET /people/{id}/merge", ids: twoPeople, form: "from={from}"},
	{pattern: "POST /people/{id}/merge", ids: twoPeople, form: "from={from}"},
	{pattern: "GET /people/{id}/delete", ids: anyPerson},
	{pattern: "POST /people/{id}/delete", ids: anyPerson},

	{pattern: "GET /health", form: "show=covers&n=2&from=1"},
	{pattern: "POST /health/dismiss", ids: coverless, form: "check=covers&a={a}&show=covers"},
	{pattern: "POST /health/restore", ids: dismissed, form: "check=covers&a={a}&dismissed=1"},
	{pattern: "POST /health/hours", form: "show=playtime"},
	{pattern: "POST /health/stores", form: "show=no_store"},
	{pattern: "POST /passes/{id}/service", ids: storeless, form: "service=epic&show=no_store"},
	{pattern: "POST /undo", ids: filledHours, form: "from={change}&to={change}"},
	{pattern: "POST /entries/{id}/steam-dates", ids: brokenPlay, form: "show=steam_dates"},
	{pattern: "GET /entries/{id}/split", ids: brokenPlay},
	{pattern: "POST /entries/{id}/split", ids: brokenPlay},

	{pattern: "GET /entries/{id}/merge", ids: twoTitles, form: "from={from}"},
	{pattern: "POST /entries/{id}/merge", ids: twoTitles, form: "from={from}&plan={plan}&pass={pass}&with_{pass}={with}&same={pass}&score_{pass}=8", invalid: "from={from}&pass={from}&same={from}"},
	{pattern: "GET /entries/{id}/merge", ids: twoAnime, form: "from={from}&season_{h1}={k2}", common: "k1 k2 k3 k4", again: "an anime's seasons are asked about"},
	{pattern: "GET /entries/{id}/merge", ids: twoTitles, form: "from={from}&match=1", again: "Fix match picked the other"},
	{pattern: "GET /entries/{id}/merge", ids: twoAnime, form: "from={from}&match=1", common: "k1 k2 k3 k4", again: "Fix match picked the other"},
	{pattern: "GET /entries/{id}/merge", ids: reviewHad, form: "from={from}&match=1&review={review}", again: "Review matches picked the other"},
	{pattern: "POST /entries/{id}/merge", ids: reviewHad, form: "from={from}&match=1&review={review}&plan={plan}", again: "Review matches picked the other"},
	{pattern: "POST /entries/{id}/merge", ids: twoAnime, form: "from={from}&plan={plan}&kept_season={k1}&kept_season={k2}&kept_season={k3}&kept_season={k4}&season_{h1}={k1}&season_{h2}={k2}&season_{h5}=0&pass={pass}&with_{pass}={with}&same={pass}&score_{pass}=8",
		invalid: "from={from}&kept_season={k1}&season_{h1}={k2}", common: "k1 k2 k3 k4", again: "an anime's seasons move"},

	{pattern: "GET /trash", form: "n=2&from=1"},
	{pattern: "POST /trash/restore", ids: trashed, form: "kind=entry&id={id}&n=60"},

	{pattern: "GET /review", form: "n=2&from=1"},
	{pattern: "POST /review/match"},
	{pattern: "GET /review/{id}", ids: reviewItem},
	{pattern: "POST /review/{id}/pick", ids: reviewFilm, form: "source=tmdb&work=101"},
	{pattern: "POST /review/{id}/keep", ids: reviewItem},
	{pattern: "POST /review/{id}/seasons", ids: reviewAnime, form: "seed={seed}&season_{s1}={anilist1}&season_{s2}={anilist2}"},

	{pattern: "GET /settings"},
	{pattern: "POST /settings", form: "locale=ca&theme=dark"},
	{pattern: "GET /settings/stores/{service}", ids: `SELECT 'gog' AS service WHERE ?1`},
	{pattern: "POST /settings/stores/{service}", ids: `SELECT 'epic' AS service WHERE ?1`, form: "input=abc", invalid: "input="},
	{pattern: "POST /settings/stores/{service}", ids: `SELECT 'battlenet' AS service WHERE ?1`, form: "input=abc", again: "a store whose pages are pasted, not signed in to"},
	{pattern: "GET /settings/stores/{service}/sign-in", ids: `SELECT 'itch' AS service WHERE ?1`, want: http.StatusSeeOther},
	{pattern: "GET /settings/stores/{service}/callback", ids: `SELECT 'itch' AS service WHERE ?1`, form: "code=abc&state=a.1.b", want: http.StatusBadRequest},
	{pattern: "POST /settings/stores/{service}/sync", ids: `SELECT 'gog' AS service WHERE ?1`},
	{pattern: "POST /settings/stores/{service}/wishlist", ids: `SELECT 'gog' AS service WHERE ?1`, form: "wishlist=1"},
	{pattern: "POST /settings/stores/{service}/disconnect", ids: `SELECT 'gog' AS service WHERE ?1`},
	{pattern: "GET /settings/stores/{service}", ids: `SELECT 'steam' AS service WHERE ?1`, again: "Steam's account is the user's own, not one of store_accounts"},
	{pattern: "POST /settings/stores/{service}", ids: `SELECT 'steam' AS service WHERE ?1`, form: "input=76561198000000042", invalid: "input=not+a+number", again: "as above"},
	{pattern: "POST /settings/stores/{service}/sync", ids: `SELECT 'steam' AS service WHERE ?1`, again: "as above"},
	{pattern: "POST /settings/stores/{service}/wishlist", ids: `SELECT 'steam' AS service WHERE ?1`, form: "wishlist=1", again: "as above"},
	{pattern: "POST /settings/stores/{service}/disconnect", ids: `SELECT 'steam' AS service WHERE ?1`, again: "as above"},
	{pattern: "GET /settings/connections/{id}", ids: writeGrant},
	{pattern: "POST /settings/connections/{id}/revoke", ids: grant},
	{pattern: "GET /settings/connections/{id}/delete", ids: endedGrant},
	{pattern: "POST /settings/connections/{id}/delete", ids: endedGrant},
	{pattern: "GET /settings/actions/{id}/undo", ids: action},
	{pattern: "POST /settings/actions/{id}/undo", ids: action},
	{pattern: "GET /import"},
	// The demo library isn't empty, and a form that isn't multipart has no file.
	{pattern: "POST /import", want: http.StatusUnprocessableEntity, invalid: "file="},
	{pattern: "GET /settings/tokens/new"},
	{pattern: "POST /settings/tokens", form: "name=Laptop&lifetime=90d&access=write", invalid: "name={long}&lifetime=90d&access=write"},
	{pattern: "GET /settings/tokens/{id}", ids: token},

	// The client's link is stamped with when it was opened (a redirect);
	// a form without that stamp has expired.
	{pattern: "GET /oauth/authorize", form: "response_type=code&client_id=c1&redirect_uri=https%3A%2F%2Fclaude.ai%2Fapi%2Fmcp%2Fauth_callback&code_challenge=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&code_challenge_method=S256&state=s", want: http.StatusSeeOther},
	{pattern: "POST /oauth/authorize", form: "response_type=code&client_id=c1&redirect_uri=https%3A%2F%2Fclaude.ai%2Fapi%2Fmcp%2Fauth_callback&code_challenge=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&code_challenge_method=S256&state=s&decision=deny", want: http.StatusOK},

	{pattern: "GET /inbox", form: "show=played&q=a&n=2&from=1"},
	{pattern: "POST /inbox/{id}/backlog", ids: anyEntry},
	{pattern: "POST /inbox/{id}/skip", ids: anyEntry},
	{pattern: "POST /inbox/series/{id}/track", ids: seriesNext, form: "then=backlog"},
	{pattern: "POST /inbox/series/{id}/skip", ids: ownSeries},
	{pattern: "POST /inbox/series/{id}/unfollow", ids: ownSeries},
	{pattern: "POST /inbox/games/{id}/track", ids: storeGame, form: "then=start&show=unplayed&store=gog&q=a&n=60"},
	{pattern: "POST /inbox/games/{id}/ignore", ids: storeGame, form: "ignore=1&show=unplayed&store=gog&q=a&n=60"},
	{pattern: "POST /inbox/steam/{app}/track", ids: steamApp, form: "then=start&show=played&q=a&n=60"},
	{pattern: "POST /inbox/steam/{app}/ignore", ids: steamApp, form: "ignore=1&show=played&q=a&n=60"},
	{pattern: "POST /inbox/wishlist/{app}/track", ids: steamWish, form: "then=backlog&show=wishlist&q=a&n=60"},
	{pattern: "POST /inbox/wishlist/{app}/skip", ids: steamWish, form: "show=wishlist&q=a&n=60"},

	{pattern: "POST /inbox/wishlist/games/{id}/track", ids: storeWish, form: "then=backlog&show=wishlist&q=a&n=60"},
	{pattern: "POST /inbox/wishlist/games/{id}/skip", ids: storeWish, form: "show=wishlist&q=a&n=60"},

	{pattern: "GET /export/{format}", ids: `SELECT 'json' AS format WHERE ?1`, leaks: "the export is the user's rows, keys and all"},

	{pattern: "/"},
}
