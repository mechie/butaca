# Schema

What's in Butaca's database and how to query it. The tables are defined in
`internal/db/migrations/`; this page says what they mean.

Query the live database read-only with
`docker exec butaca butaca sql "<query>"` (add `-json` for JSON), or a
snapshot with `butaca sql -db <file> "<query>"`. One statement per call.
`butaca mcp` serves this page, the same read-only connection and a few
task-shaped tools to MCP clients (see [assistants.md](assistants.md)).

## Conventions

- **Fuzzy dates** are text: `YYYY`, `YYYY-MM` or `YYYY-MM-DD`, checked on
  write. They sort correctly as strings (`2019` < `2019-03` < `2019-03-14`)
  and have generated year columns (`started_year`, `finished_year`,
  `year`, `release_year`). They are local calendar dates with no time zone.
- **System timestamps** (`created_at`, `updated_at`, `deleted_at`,
  `change_log.at`) are UTC, `YYYY-MM-DDTHH:MM:SSZ`.
- **Soft delete.** User-editable tables have `deleted_at`; a row with it
  set is in the Trash. Every query must filter `deleted_at IS NULL`. The
  `v_*` views already do, and are the easiest place to start.
- **Change log.** Every insert, update and delete on user data writes a
  `change_log` row (table, row id, op, the row before and after as JSON) in
  the same transaction, through triggers. `op` is `insert`, `update`,
  `delete` (soft delete, or a link removed), `restore` or `purge`.
- **Users.** Several users can share one database. Works are shared;
  everything else belongs to a user, directly (`user_id`) or through a
  library entry. Filter by `user_id` (`SELECT id, auth_subject FROM
  users`). The examples below use user 1.

## Tables

| Table | One row per | Notes |
| --- | --- | --- |
| `works` | movie, show, season, book, comic, game, podcast, live event, board game or other | The shared catalog. `type` is one of `movie show book comic game podcast live_event board_game other`. A show's seasons are `show` works with `parent_id` = the show and `sort_index` = season number; its `title` is its own (an AniList season's English, else romaji title), or `Season N` when it has none, which pages show in the viewer's language. `external_ids` is JSON (`{"tmdb": 438631}`); `metadata` is the raw provider response; an imported custom work's holds what its import knew instead, under `keep` (its Keep line: `key`, `year`, `creator`, `alt_titles`, `series`, `uncertain`, `anime`, `season_titles`, …) or `antennapod`, which matching reads (`store.ImportHints`). `titles`: the provider's titles in other languages, JSON by locale (`{"ca": "..."}`), only those that differ from `title`; NULL = never fetched, `{}` = none different (TMDB movies and shows only; seasons never). Not audited, not exported, dropped with `metadata`. `is_custom`: entered by hand. `created_by`: the user who entered a custom work (or its show), kept after a match brings it into the catalog; its `change_log` rows are that user's. NULL for provider works. Not exported. Anime shows come from AniList: the show is keyed by its first season's AniList ID (`external_ids.anilist`), each season by its own; a merged work has `merged_into` and `deleted_at`. A season added by hand and taken back (the last one, with nothing logged), or left empty by a merge onto AniList's show, has `deleted_at` alone. A TMDB film or show TMDB has on a 1 January gets the year alone as its `release_date`, until Wikidata is found to know a day in that year. One already stored as a 1 January stays so until the daily dates job has asked Wikidata, and after it if that is the day. `links`: the work's IDs at other sites, found through Wikidata, JSON lists by site (`{"wikidata": ["Q1"], "tmdb": [46195], "imdb": ["tt1"]}`; a show's `tmdb` are TMDB TV IDs), never its source; `links_at`: when Wikidata was last asked (AniList anime only so far). Not audited, not exported. `minutes`, `episodes`, `aired_episodes`: how long it is, kept from `metadata` by triggers (`v_metadata_lengths`), NULL when unknown: a film's runtime; a season's episodes listed, how many had aired when it was fetched, and the minutes of those (a TMDB season's `metadata` is its episodes' numbers, air dates and runtimes; an AniList season's are in its show's walk); a show's totals over its live seasons, its `episodes` NULL when any season's is. Gone with the data at TMDB's age limit. Not audited, not exported. `genres`: its genres, a sorted JSON list of Butaca's genre IDs (`["drama","mystery"]`), NULL for none: kept by triggers from `metadata` through `genre_names` (`v_metadata_genres`), a season's from its show, a custom work's from `custom_genres`, the ones picked on its edit form (audited, exported). Gone with the data at TMDB's age limit. Not audited, not exported. |
| `library_entries` | user × work | One live entry per user and work. `in_backlog` with `backlog_rank` (sort as text, ascending = top priority). `score` and `score_declined` (as on `passes`) are used for board games only. An entry folded into another when their works merged has `merged_into` (and stays out of the Trash). `news_seen_at`: when the user last skipped the entry's news in the inbox (a show's new seasons); NULL: never. |
| `passes` | time the user consumed an entry | `status`: `in_progress`, `paused`, `done`, `dropped` (shown as "Gave up"). `ongoing` = caught up with something still releasing. `started`/`finished` fuzzy dates, `score` 1–10, `score_declined` (1: the user chose to give it no score; 0 with no `score`: not rated yet), `notes`, `format` (print, ebook, audio, cinema, ...), `service` (games: the store or launcher, a key of `store.Services`), `platform` (the device), `completion` (`beaten`, `100%`, `endless`), `hours`, `hours_typed_at` (UTC; when they were last typed: they include the Steam play up to then), `stopped_at` (UTC; when it was paused, finished or given up in Butaca; NULL: in progress, or not known), `still_on` (the day the user said it's still in progress, so its page doesn't ask again until Steam sees more play), `progress`, `details` JSON (`city`, `venue`, `performers` for live events), `is_repeat` (a rewatch whose earlier pass isn't recorded). Shows: `season_work_id` is the season. |
| `pass_people` | companion on a pass | → `people`. |
| `activity` | dated sighting of an entry | "Watched some of it in 2024": counts the entry in that year. Imports write one per sighting, so most repeat a year a pass starts or finishes in; the item page ("Also counted in") and MCP list only the rest. |
| `recommendations` | recommendation of an entry | By a person (`person_id`) or something else (`free_text`). |
| `people`, `person_aliases` | person the user knows; alias | One alias can name several people (a group). A merged person has `merged_into` and `deleted_at`. `photo_path` names their photo in the covers folder. |
| `tags`, `entry_tags` | tag; tag on an entry | |
| `plays`, `play_players` | board game play; player | `outcome`: `competitive`, `coop_win`, `coop_loss`, `unfinished` (stopped before the end: neither won nor lost). The user is the player with `is_self = 1`. |
| `collections`, `collection_works` | series, franchise, creator, custom group | `kind`: `series`, `franchise`, `creator`, `custom`. `user_id` NULL = shared, filled from a provider and keyed by `external_ids`: an anime show with its films (`anilist`), a Hardcover series (`hardcover_series`, with `hardcover_slug`), a TMDB collection (`tmdb_collection`). `synced_at`: when a series was last read from its provider (not audited). `collection_works.number`: the provider's number for an entry ("2", "2.5": a novella between books), NULL in a user's own. |
| `saved_views` | saved library view | `query` is the library page's query string (known parameters only, default sort left out). |
| `series_follows` | user × shared series | The user's say in a series' news in the inbox (`store.NewInSeries`): `news_seen_at`, when they last skipped them; `muted_at`, when they stopped following it (cleared to follow again). No row: followed once they've finished one of its works. Never deleted. |
| `health_dismissals` | problem the user said isn't one | A row the health page (`store.OddPasses` and friends) stops listing. `problem`: `dates` (`pass_id`), `people` (`person_id`, `other_person_id`), `twice` (`entry_id`, `other_entry_id`, either order), `covers` (`entry_id`), `unmarked` (`entry_id`: every Steam achievement unlocked, and passes, none at 100%), `unlogged` (`entry_id`: played on Steam, and no pass), `playtime` (`entry_id`: its hours aren't Steam's), `steam_dates` (`entry_id`: a pass lacks a month Steam knows), `split` (`entry_id`: a pass with a long break) or `no_store` (`pass_id`: no `service`, of a game owned on one). `fingerprint`: the values that made it a problem; when they change, the row is listed again (`covers`, `playtime`, `steam_dates` and `split` keep none: only Show again brings one back; `unmarked` keeps how many achievements the game had, `unlogged` whether all were unlocked). Restoring sets `deleted_at`. Not in an entry's history. |
| `entry_owned` | game entry × store | What the user says of where they own a game, besides what `v_owned` works out: `service` (a key of `store.Services`), `state`: `owned`, or `not_owned` (a playthrough is on it, but it isn't theirs: sold, borrowed), `platform`: a physical copy's console. A link table: a change deletes the row and adds another. |
| `year_ranks` | entry in a year's ranking ("my #1 book of 2024") | Per `user_id`, `year` and the entry's work type: sort by `rank` as text (ascending = #1). A row counts only while its entry is live and in that year (`v_entry_years`); others stay, hidden. A link table: removing an entry from a ranking deletes the row. |
| `change_log` | change | See above. `user_id`: the changed row's owner (NULL for a provider work). `entry_id`: the library entry the row belonged to when it was logged (the entry itself; a pass's for its companions, a play's for its players), NULL for rows of no entry; an entry's history reads it (`SELECT * FROM change_log WHERE user_id = 1 AND entry_id = 5 ORDER BY id DESC`). |
| `genre_names` | provider's genre × Butaca genre | `vocabulary` (`tmdb`, `anilist`, `igdb`, `books` for Hardcover and Open Library, `bgg`, `podcastindex`); `key`: TMDB's genre ID (`'18'`), IGDB's `genres/N` or `themes/N`, else the provider's name in lower case; `genre` (one of `store.GenreIDs`); `name`: the provider's name for an ID, to read by and for the live test to check, else NULL. A key may map to several genres or none. Written by migrations only: one that changes them reruns 0035's first fill (its last three `UPDATE works SET genres`), since the triggers only run when a work changes (`genre_counts` then follows). Not audited, not exported. |
| `genre_counts` | user × work type × genre | `entries`: how many of the user's live entries whose work is of `type` have the genre, kept by triggers on `library_entries` and on `works.genres` and `type`; may be 0, which readers skip. Library's genre filter reads it. Not audited, not exported. |
| `years` | a year a date can hold | `year`, 1000 to 2999 (the dates' CHECK constraints): what `v_entry_years` joins a pass's span on. Written by its migration. Not audited, not exported. |
| `jobs`, `provider_cache`, `provider_state`, `schema_migrations` | background job; cached provider response; a provider's saved state; applied migration | The app's own bookkeeping, not user data. Not audited, not exported. |
| `app_secrets` | key the app made for itself | `pid`: the key of the opaque IDs in URLs, forms and remote MCP (`internal/pid`); made by its migration, so it travels with snapshots. Losing it only changes those URLs. Not audited, not exported. |
| `users` | user | `auth_subject` is the Tailscale login. `steam_id`: the SteamID64 set in Settings (NULL: no Steam sync). `steam_wishlist`: 1 to read their Steam wishlist too (NULL: off). `theme`: `light` or `dark` (NULL: follow the device). |
| `matches` | user × imported custom work, or TMDB anime work | Matching it to a provider work (`internal/match`); with `hints.from_tmdb`, moving a TMDB work that is anime to AniList (decision "Moving anime off TMDB"). `status`: `pending` (its job hasn't run), `review` (waiting for the user, with up to 5 `candidates`, JSON, best first, each with its `score`), `accepted` (`source`/`source_id`, `score`, `decided_by` `auto` or `user`, also when Fix match picked it from the entry; `into_work_id` is the work it became: itself, or the provider work it merged into, or the one Fix match moved its entry to), `kept_custom`, `failed` (`error`; queueing again retries it). `hints` keeps what the import knew (`works.metadata.keep`: the Keep line; `works.metadata.antennapod`: a podcast's author, website and `feed_url`), which an accepted work's provider snapshot replaces. `proposal` (JSON, anime shows): the picked AniList entry (`seed`), the walked `chain`, and `seasons`, which of the imported show's season works (`work_id`) is which chain season (`anilist`, 0 = none) and `how` (`title`, `number`, `user`); `sure` when it can be accepted unseen, `error` when the walk failed. Not audited, never deleted. |
| `steam_games` | user × owned Steam app | Rewritten by each Steam sync: `name`, `minutes` (lifetime playtime, the most seen since the Steam ID was set), `last_played` (UTC; NULL: never, or Steam doesn't say), `synced_at`, `counted` (the total play is recorded up to; NULL: the next sync's is where recording begins, and with no `last_played` either, no sync has read it from the account connected now), `counted_at` (the last sync that saw that much), `unrecorded_at` (the last sync to find old play no earlier one had seen, as of a game listed only now or played while its account was disconnected; kept when the account changes, so it can be another's; NULL: none). `igdb_id` is IGDB's game for the app, or the one a merge moved its entry to (NULL: none, or not asked yet: `matched_at` NULL), which no sync replaces while the user has an entry for it; `cover_url` its cover there, or Steam's when IGDB has none (`''`: none, or it couldn't be downloaded; NULL: not asked yet, so the next sync asks), `cover_path` the downloaded file the inbox shows. `ignored_at`: hidden from the inbox. `achievements`, `unlocked`: how many the game has (0: none, or not asked yet) and how many of them the user has; `unlocks_for`: the `unlocked` that `steam_unlocks` was last read for (NULL: never); `undated_at`: when Steam last wouldn't give their dates (NULL: it did, or wasn't asked). Not audited, never deleted (a game missing from the latest sync keeps its older `synced_at`), but exported: ignoring a game is the user's call. A game is tracked when the user has a live game entry whose work's `external_ids` has its `steam` app or its `igdb` game; see question 13. |
| `steam_achievements` | Steam app × achievement | What the game's achievements are, read monthly for games in someone's library, and shared by everyone who owns it: `key` (Steam's internal name), `name` and `description` (English), `hidden` (a secret until unlocked), `rarity` (percentage of players who have it; NULL: unknown), `icon` (its file name at Steam), `icon_path` (the downloaded file; `''`: it couldn't be had; NULL: not yet), `fetched_at`. Not audited, not exported: a sync reads it again. |
| `steam_unlocks` | user × unlocked achievement | `app_id`, `key`, `unlocked_at` (UTC; NULL: Steam gave no date). Rewritten for a game when its count changes; a key may have no `steam_achievements` row. Not audited, but exported. |
| `steam_playtime` | user × sync that saw a Steam game's total grow | What was played, and roughly when: `minutes` (the growth) between `since` (the last sync to see the total before) and `seen_at`, both UTC, with Steam's last-played time then in `played_at` (NULL: it didn't say). `steam_id`: the account that played; read it with `users.steam_id`'s rows only. The first sync of an account records nothing, and neither does a game first listed with old play. `state` says where it went: `waiting` (for the user to say), `later` (its game went on the backlog: it waits again once there's more), `added` to playthrough `pass_id`'s hours (`added` minutes of it: the rest was in hours typed for it), `included` in hours typed for it, or `skipped` (left out, of Steam's total too). `entry_id`: the entry last answered on. Its updates are audited, for Undo; never deleted, exported. |
| `steam_months` | user × Steam game × month | What Steam's yearly Replay says was played in a `month` (`YYYY-MM`, from 2022): `minutes`, `sessions`, and sessions by platform. A month only grows when read again. `steam_id` as above. It overlaps `steam_playtime`: never add the two (`store.PlayRecord` says which counts for each month). Not audited, exported. |
| `steam_years` | user × year | When the year's Replay was last asked for (`asked_at`) and read whole (`read_at`; NULL: never had). Not audited, not exported. |
| `steam_wishlist` | user × Steam account × wished game | A Steam wishlist, read by each sync while `users.steam_wishlist` is on. `steam_id`: the account; read it with `users.steam_id`'s rows only. `wished_at` (UTC; NULL: Steam didn't say), `seen_at` (the first sync that listed it: a game released since is news), `synced_at` (the last; one older than the account's newest is off the wishlist). `name` (`''`: not known yet, so not shown), `igdb_id` (NULL: none known), `release` (as precise as it's known; the day a sync saw it come out, when Steam gives no date), `quarter` (1–4, when that's all that's known of `release`'s year), `unreleased` (1: not out, and no date), `cover_url` and `cover_path` (as in `steam_games`), `asked_at` (when these were last asked for). `skipped_at`: hidden from the inbox. Not audited, never deleted, exported. |
| `store_accounts` | user × store but Steam | An account the store's sync reads, or that the user brought its games in a file: `service`, `name` (the account's), `connected` (0: a file's), `secret` (what its connector signs in with, which `butaca sql` and MCP's `query` are refused: name the other columns, not `*`; snapshots have a fixed text in its place, but for GOG's), `signed_out_at` (when the store stopped taking it, or a snapshot left it out, which stops the sync), `synced_at` (when its list was last read whole, or a file brought; NULL: never), `wishlist` (1: read its wishlist too; NULL: don't), `wishlist_at` (when that was last read whole). Disconnecting deletes the row. Not audited, not exported. |
| `store_games` | user × game owned on a store but Steam | A mirror of what each store lists: `service`, `game_id` (the store's own), `name`, `minutes` (lifetime playtime, the most seen; 0: none, or the store doesn't say), `last_played` (UTC), `igdb_uids` (JSON: what IGDB may know it by there), `bundled` (1: owned only as part of a bundle: owned, but not offered to add). `gone_at`: when it stopped being listed (NULL: it's owned). `igdb_id` is its IGDB game (NULL: none, or not asked yet: `matched_at` NULL; with `igdb_picked`, the one the user moved its entry to, which no sync replaces); its cover is at `igdb_cover`, else `store_cover`; `cover_path` is the downloaded file and `cover_from` where that's from, or where it couldn't be had. `ignored_at`: hidden from the untracked games, with its copies elsewhere. Not audited, never deleted, but exported: ignoring is the user's call. `v_store_games` says what tracks one. |
| `store_wishes` | user × game wished for on a store but Steam | A mirror of each wishlist, read by the account's sync while `store_accounts.wishlist` is on: `service`, `game_id` (the store's own for what it sells, which may not be `store_games`'), `name`, `wished_at` (UTC; NULL: the store doesn't say), `seen_at` (the first sync that listed it: a game out since is news), `synced_at` (the last; before the account's `wishlist_at`, it's off the wishlist). `coming` (1: not out there), `release` (the store's day), `out_at` (the day a sync saw it had come out; NULL: it was out when first listed, or isn't). `igdb_uids`, `igdb_id`, `igdb_cover`, `store_cover`, `cover_path` and `cover_from` as in `store_games`; `igdb_release` and `igdb_quarter` as `steam_wishlist`'s `release` and `quarter`; `asked_at`: when IGDB was last asked. `skipped_at`: hidden from the inbox. Not audited, never deleted, exported. |
| `store_game_moves` | entry's change of work × store game that followed it | What undoing that change puts back: `was_igdb_id` and `was_picked`, unless the game's `igdb_id` is no longer the one the change gave it, or another entry owns it by now. Not audited, not exported. |
| `work_store_ids` | game work × store | The store IDs in `works.external_ids` (but Steam's and IGDB's), kept by triggers to be looked up by. Not audited, not exported. |
| `oauth_clients`, `oauth_grants`, `oauth_codes`, `oauth_tokens` | remote MCP client; user's consent to it; authorization code; access or refresh token | Remote MCP's OAuth server (`kit/oauth`). A grant is one connection or token in Settings: `user_id`, `client_id` (NULL for a token the user made, which has a `name` and `token_tail`, its last four characters, instead), `scope` (`library:read`, plus `library:write` when the user allowed changes), `resource` (the MCP URL its tokens work for), `created_at` (consent, or the token made), `expires_at` (as long as the user chose; `9999-12-31T23:59:59Z` for no end), `used_at` (last seen; NULL if never), `revoked_at` with `revoked_by` (`user`, `operator`, `client`, `reuse` of a spent code or refresh token, `access` when the login was taken off `BUTACA_ALLOWED_LOGINS`). `deleted_at`: an ended grant the user took off their list in Settings. A code carries the `lifetime` picked on the consent page; a denied request is a code row with an empty `scope`, already expired, whose code was never given out, kept and pruned like the others. Codes and tokens are stored as SHA-256 `hash`es only; a token the user made is one access token lasting as long as its grant; a refresh token's `used_at` is set when it is rotated out. Not audited, not exported; expired tokens, those of ended grants, refresh tokens rotated out over 30 days ago, codes a day after they expire, and clients that never got a grant are pruned daily, grants never. |
| `agent_actions` | user × tool call of an assistant that changed something | What a connection with write access did: `grant_id`, `tool`, `subject` (what it acted on, a title), `count` (entries touched), and `first_change`–`last_change`, the `change_log` rows its transaction wrote. `undone_at` with `undone_by` (`user` from Settings, `assistant` through `undo_action`); undone by the assistant, `undo_first`–`undo_last` are the rows its undo wrote. Not audited, not exported. |

Imported rows carry `source_ref` (where they came from) and, for entries
and passes, `source_order` (position in the source list). Rows from the
Google Keep import (yearly lists from a Keep export; no longer in the
app, the tag `keep-import-final` has its code) start `keep:`: an entry
is `keep:work:<item key>` (what matching looks for), its passes, activity
rows and plays name the list line they came from, and a recommendation is
`keep:work:<item key>#rec:<person>`. AntennaPod import rows are
`antennapod:<feed URL>` (the entry it created, the podcast's pass) and
`antennapod:<feed URL>#<year>` (an activity row per year listened).

## Views

- `v_passes`: live passes of live entries, plus `user_id` and `work_id`.
- `v_entry_years(entry_id, year, via, pass_id, user_id)` (`via`: `started`, `finished`, `span`, `activity` or `play`): **year membership**, the
  single definition of "consumed in year Y". An entry counts in Y when a
  pass started or finished in Y; when a pass that isn't ongoing spans Y
  (an `in_progress` pass with no finish extends to the current year); when
  an activity row is dated in Y; or, for board games, when a play is.
  Ongoing passes count only through their start, finish and activity rows,
  so a serial paused for years doesn't claim them. Several rows can give
  the same year: use `DISTINCT entry_id, year`. A span is a join on
  `years`; filter by `user_id` (the entry's owner) and `year` on the view
  itself, so that they reach each of its parts.
- `v_latest_pass(entry_id, pass_id, status, ongoing)`: the entry's latest
  pass (by finish date, else start date, then creation).
- `v_item_score(entry_id, season_work_id, score)`: each item's score: an
  item is the work or a show's season (`season_work_id` NULL: the work,
  or a whole-show pass), scored by its most recent scored pass.
- `v_current_score(entry_id, score)`: the score shown for an entry. The
  board-game score, else the mean of its items' scores, to one decimal.
- `v_year_score(entry_id, year, score)`: an entry's score in a year. The
  board-game score, else the mean over items of each item's scored passes
  that count in the year (`v_entry_years`), to one decimal. Only scored
  entry-years have a row.
- `v_metadata_lengths(work_id, minutes, episodes, aired_episodes)`: what
  films' and seasons' `works.minutes` and friends are computed from. Query
  the columns instead.
- `v_metadata_genres(work_id, vocabulary, key, name)`: the genres in each
  work's `metadata`, keyed as `genre_names` keys them, with the
  provider's name. Filter it by `work_id`: each branch then reads one
  work. `v_work_genres(work_id, genres)` maps them through `genre_names`
  for the whole catalog at once (it reads every work, filtered or not);
  the triggers keep `works.genres` one work at a time.
- `v_unmapped_genres(vocabulary, key, name, works)`: provider genres with
  no `genre_names` row, and how many works have each: what to map next.
- `v_steam_games(user_id, entry_id, app_id, minutes, last_played,
  unlocked, achievements)`: a live game entry's Steam apps, the one its
  work names (the first entry's, if several do) and those of its IGDB game that no other entry names: usually
  one, two for someone who owns two editions.
- `v_steam_progress(user_id, entry_id, app_id, unlocked, achievements,
  complete)`: those with achievements.
- `v_store_games(user_id, entry_id, service, game_id, minutes,
  last_played)`: the same for `store_games`, those still listed.
  `v_store_copies` has the others too, with their `gone_at`.
- `v_owned(user_id, entry_id, service, via, platform)`: **where a game is
  owned**, one row per reason to say so (`via`): `sync` (in the store's
  own list as last read, Steam's from the account in `users.steam_id`; a file's,
  unless `entry_owned` says `not_owned`), `pass` (a playthrough on it, unless
  `entry_owned` says `not_owned`) or `hand` (`entry_owned` says `owned`).
  Several rows can give the same store: use `DISTINCT entry_id, service`.
  `platform`: a physical copy's console, else NULL.
- `v_library`: one row per live entry with `entry_id`, `user_id`,
  `work_id`, `type`, `title`,
  `original_title`, `titles` (the work's other languages), `release_year`,
  `is_custom`, `in_backlog`, `backlog_rank`, `notes`, `added_at`, `status` (the
  latest pass's; a show is `done` when every season has a done pass,
  unless its latest pass is in progress or paused (a rewatch); NULL if no
  passes), `finished` (done at least once, whatever it is now: a show with
  seasons, each season or the whole show), `ongoing`, `score`,
  `pass_count`, `repeated` (consumed more than once: a repeat pass, or two
  passes of the same work or season), `first_year`/`last_year` (the
  bounds of its years in `v_entry_years`),
  `last_finished`, `seasons_total`/`seasons_done`, and comma-joined
  `recommenders`, `companions`, `tags`.

## Example queries

Common questions answered in SQL. `internal/db/schema_test.go`
runs each of these against sample data, so they stay correct.

### 1. Top 10 books finished 2023–2026, by score

```sql
SELECT l.title, l.score, max(p.finished) AS finished
FROM v_library l JOIN v_passes p ON p.entry_id = l.entry_id
WHERE l.user_id = 1 AND l.type = 'book'
  AND p.status = 'done' AND p.finished_year BETWEEN 2023 AND 2026
GROUP BY l.entry_id
ORDER BY l.score DESC NULLS LAST, l.title
LIMIT 10
```

### 2. Everything consumed in 2025, by type, with 2025's scores

```sql
SELECT l.title, l.type, l.status, ys.score
FROM v_library l
LEFT JOIN v_year_score ys ON ys.entry_id = l.entry_id AND ys.year = 2025
WHERE l.user_id = 1
  AND l.entry_id IN (SELECT entry_id FROM v_entry_years WHERE year = 2025)
ORDER BY l.type, ys.score DESC NULLS LAST, l.title
```

### 3. The game backlog in priority order

```sql
SELECT title FROM v_library
WHERE user_id = 1 AND in_backlog = 1 AND type = 'game'
ORDER BY backlog_rank
```

### 4. In progress right now, ongoing marked

```sql
SELECT title, type, ongoing FROM v_library
WHERE user_id = 1 AND status = 'in_progress'
ORDER BY ongoing, title
```

### 5. Everything Sam recommended, with scores and the average

A name can also be looked up through aliases:
`pe.id IN (SELECT person_id FROM person_aliases WHERE user_id = 1 AND alias = 'S')`.

```sql
SELECT l.title, l.type, l.score, round(avg(l.score) OVER (), 1) AS average
FROM v_library l
WHERE l.user_id = 1 AND l.entry_id IN (
  SELECT r.entry_id FROM recommendations r JOIN people pe ON pe.id = r.person_id
  WHERE r.deleted_at IS NULL AND pe.deleted_at IS NULL AND pe.user_id = 1 AND pe.name = 'Sam')
ORDER BY l.score DESC NULLS LAST, l.title
```

### 6. Everything watched with Sam in 2024

```sql
SELECT DISTINCT l.title, l.type
FROM v_entry_years y
JOIN pass_people pp ON pp.pass_id = y.pass_id
JOIN people pe ON pe.id = pp.person_id AND pe.deleted_at IS NULL
JOIN v_library l ON l.entry_id = y.entry_id
WHERE y.user_id = 1 AND y.year = 2024 AND pe.name = 'Sam'
  AND l.type IN ('movie', 'show')
ORDER BY l.title
```

### 7. Shows with a season started but never finished

```sql
SELECT l.title, s.sort_index AS season, group_concat(p.status) AS statuses
FROM v_passes p
JOIN works s ON s.id = p.season_work_id
JOIN v_library l ON l.entry_id = p.entry_id
WHERE l.user_id = 1
GROUP BY p.entry_id, p.season_work_id
HAVING sum(p.status = 'done') = 0
ORDER BY l.title, season
```

### 8. Consumed more than once, with each pass's score and notes

```sql
SELECT l.title, s.sort_index AS season, p.started, p.finished, p.score, p.is_repeat, p.notes
FROM v_library l
JOIN v_passes p ON p.entry_id = l.entry_id
LEFT JOIN works s ON s.id = p.season_work_id
WHERE l.user_id = 1 AND l.repeated
ORDER BY l.title, season, coalesce(p.finished, p.started)
```

### 9. Games played over 50 hours, and which were 100%'d

```sql
SELECT w.title, max(p.hours) AS hours, max(p.completion = '100%') AS hundred_percent
FROM v_passes p JOIN works w ON w.id = p.work_id
WHERE p.user_id = 1 AND w.type = 'game'
GROUP BY p.entry_id
HAVING max(p.hours) > 50
ORDER BY hours DESC
```

### 10. Board game plays in 2026: count per game and win rate

A competitive play is a win when the user's player row has `is_winner`; a
co-op play when `outcome = 'coop_win'`. Unfinished plays count as plays
but not toward the win rate.

```sql
SELECT w.title, count(*) AS plays,
  round(100.0 * sum(CASE pl.outcome
    WHEN 'coop_win' THEN 1
    WHEN 'coop_loss' THEN 0
    WHEN 'unfinished' THEN NULL
    ELSE coalesce((SELECT is_winner FROM play_players pp WHERE pp.play_id = pl.id AND pp.is_self), 0)
  END) / nullif(count(*) FILTER (WHERE pl.outcome IS NOT 'unfinished'), 0)) AS win_pct
FROM plays pl
JOIN library_entries e ON e.id = pl.entry_id AND e.deleted_at IS NULL
JOIN works w ON w.id = e.work_id
WHERE e.user_id = 1 AND pl.deleted_at IS NULL AND pl.year = 2026
GROUP BY e.id
ORDER BY plays DESC, w.title
```

### 11. Live shows seen in Lisbon vs. Chicago

```sql
SELECT p.details ->> 'city' AS city, w.title, p.finished
FROM v_passes p JOIN works w ON w.id = p.work_id
WHERE p.user_id = 1 AND w.type = 'live_event'
  AND p.details ->> 'city' IN ('Lisbon', 'Chicago')
ORDER BY city, p.finished
```

### 12. Podcasts listened to in 2025, and which were finished

```sql
SELECT l.title, l.status = 'done' AS finished
FROM v_library l
WHERE l.user_id = 1 AND l.type = 'podcast'
  AND l.entry_id IN (SELECT entry_id FROM v_entry_years WHERE year = 2025)
ORDER BY l.title
```

### 13. Played on Steam but not in the library (the Steam inbox)

Games from the latest sync of the account connected, not ignored, with no live game entry naming
their Steam app or IGDB game.

```sql
SELECT g.name, round(g.minutes / 60.0, 1) AS hours, g.last_played
FROM steam_games g
WHERE g.user_id = 1 AND g.minutes > 0 AND g.ignored_at IS NULL
  AND (SELECT steam_id FROM users WHERE id = g.user_id) IS NOT NULL
  AND g.synced_at = (SELECT max(synced_at) FROM steam_games WHERE user_id = g.user_id)
  AND NOT EXISTS (
    SELECT 1 FROM library_entries e JOIN works w ON w.id = e.work_id
    WHERE e.user_id = g.user_id AND e.deleted_at IS NULL AND w.deleted_at IS NULL
      AND w.type = 'game'
      AND (CAST(w.external_ids ->> '$.steam' AS TEXT) = CAST(g.app_id AS TEXT)
        OR CAST(w.external_ids ->> '$.igdb' AS TEXT) = CAST(g.igdb_id AS TEXT)))
ORDER BY g.last_played DESC
```

### 14. Imported works waiting for review, with the best candidate

```sql
SELECT w.title, m.candidates -> '$[0].title' AS best, m.score
FROM matches m JOIN works w ON w.id = m.work_id
WHERE m.user_id = 1 AND m.status = 'review'
ORDER BY m.score DESC NULLS LAST, w.title
```

### 15. My top 5 books of 2024, in my order

The ranking's own order, not the scores. Ranked rows whose entry is no
longer in that year are left out, as in the year in review.

```sql
SELECT l.title, l.score
FROM year_ranks r JOIN v_library l ON l.entry_id = r.entry_id
WHERE r.user_id = 1 AND r.year = 2024 AND l.type = 'book'
  AND r.entry_id IN (SELECT entry_id FROM v_entry_years WHERE year = 2024)
ORDER BY r.rank, r.entry_id
LIMIT 5
```

### 16. Top companions: passes and board game plays together

What the stats page counts: each pass with them (a show's season is one)
and each play they were at with the user.

```sql
SELECT pe.name, count(*) AS times
FROM (
  SELECT pp.person_id FROM v_passes p JOIN pass_people pp ON pp.pass_id = p.id
  WHERE p.user_id = 1
  UNION ALL
  SELECT ppl.person_id FROM plays pl
  JOIN library_entries e ON e.id = pl.entry_id AND e.deleted_at IS NULL
  JOIN play_players ppl ON ppl.play_id = pl.id AND ppl.is_self = 0
  WHERE e.user_id = 1 AND pl.deleted_at IS NULL
    AND EXISTS (SELECT 1 FROM play_players me WHERE me.play_id = pl.id AND me.is_self)
) t JOIN people pe ON pe.id = t.person_id AND pe.deleted_at IS NULL
GROUP BY pe.id
ORDER BY times DESC, pe.name
```

### 17. Movies and shows as a Catalan viewer sees them

The app shows a work's title in the viewer's language when it has one;
`title` stays the canonical one (the edit form's, MCP's).

```sql
SELECT coalesce(titles ->> '$.ca', title) AS shown, title
FROM v_library
WHERE user_id = 1 AND type IN ('movie', 'show')
ORDER BY shown
```

### 18. Hours of film and TV finished each year

Done passes, each with its film's runtime or its season's (the whole
show's for a pass on all of it); rewatches count again, and what has no
known length adds nothing.

```sql
SELECT p.finished_year AS year,
  round(sum(lw.minutes) FILTER (WHERE w.type = 'movie') / 60.0) AS movie_hours,
  round(sum(lw.minutes) FILTER (WHERE w.type = 'show') / 60.0) AS show_hours,
  sum(lw.aired_episodes) FILTER (WHERE w.type = 'show') AS episodes
FROM v_passes p
JOIN works w ON w.id = p.work_id
JOIN works lw ON lw.id = coalesce(p.season_work_id, p.work_id)
WHERE p.user_id = 1 AND p.status = 'done' AND w.type IN ('movie', 'show')
GROUP BY year
ORDER BY year
```

### 19. Genres finished in 2024, most first

A work's genres are a JSON list: `json_each` gives one row each.

```sql
SELECT g.value AS genre, count(DISTINCT p.entry_id) AS entries
FROM v_passes p
JOIN works w ON w.id = p.work_id, json_each(w.genres) g
WHERE p.user_id = 1 AND p.status = 'done' AND p.finished_year = 2024
GROUP BY genre
ORDER BY entries DESC, genre
```

### 20. Backlog games owned on GOG or Epic, in priority order

```sql
SELECT l.title, group_concat(DISTINCT o.service) AS stores
FROM v_library l JOIN v_owned o ON o.entry_id = l.entry_id
WHERE l.user_id = 1 AND l.in_backlog = 1 AND o.service IN ('gog', 'epic')
GROUP BY l.entry_id
ORDER BY l.backlog_rank
```

## Export

`butaca export -login L [-format json|csv] [-o FILE]`, or the links in
Settings, write one user's data in a portable form (the SQLite file stays
the complete export). Built in `internal/export`.

- **What's in it.** The user's row in `users`, their rows of every user
  table, and the catalog rows those reference: the works of their entries
  and collections, each work's parent and seasons and the work it was
  merged into, the works their `matches` name (an imported work merged
  away, trashed), and shared collections holding any of their works or
  that they follow (`series_follows`). Trashed rows are included, with
  `deleted_at`. Never another user's rows.
- **What's left out.** `change_log`, `jobs`, `provider_cache`,
  `provider_state`, `schema_migrations`, `app_secrets`, `store_accounts`, `work_store_ids`, `genre_names`, `genre_counts`, `years` and the `oauth_*` tables; generated columns
  (`*_year`); `works.created_by`, `works.metadata_at`, `works.titles` (provider titles in
  other languages), `works.genres` (read from the snapshot; a custom work's `custom_genres` is kept) and `works.links`/`links_at` (IDs at other sites); `matches.candidates` and `matches.proposal` (provider search
  results and walked chains); and `works.metadata` except the imports'
  hints (`{"keep": {...}}` or `{"antennapod": {...}}`): provider snapshots can be fetched
  again from the external IDs, and TMDB's terms limit how long they may
  be kept. Covers aren't included.
- **Rows keep their IDs** and the foreign keys between them, so an import
  can remap them. Columns are the table's, in schema order, minus the
  above; look them up by name, since a migration may add some.
- **JSON**: one object, `{"format": "butaca-export", "version": 1,
  "schema_version": N, "exported_at": "...Z", "user_id": N, "tables":
  {"users": [{...}], "works": [...], ...}}`. Every exported table is
  present, in an order where each row's references come first. NULL is
  `null`; the objects and lists of JSON columns (`external_ids`,
  `details`, `metadata`, `custom_genres`, `hints`, `igdb_uids`) are
  embedded as JSON; booleans stay `0`/`1`.
- **CSV**: a zip of `<table>.csv` files (a header row of column names,
  then rows) and `manifest.json` (the same header fields, and per table
  its file, columns with `type` and `not_null`, and row count). An empty
  field is NULL in a nullable column, so an empty text there comes back
  NULL, and a line break in a text comes back as `\n` where it was
  `\r\n` (as browsers send a note's): CSV readers drop the `\r`. JSON
  keeps both. JSON columns hold JSON text.
- `version` changes only when a reader would misread the old shape.

## Import

`butaca import export -login L [-dry-run] FILE`, or the import page
(`/import`, offered by a notice on Home while the library is brand-new),
read an export (JSON or the CSV zip, up to 64 MB) back into L's library. Built in `internal/export`
(`Read`, `Import`).

- **A login with no user** gets one with the import (the CLI;
  `export.ImportLogin`); a dry run adds nothing, that user included.
- **Into an empty library only**: L has no rows of their own besides the
  user row, trashed ones included (`export.Empty`, the export's own
  table scopes). The web page shows no form otherwise, and Home no
  notice. Nothing is merged.
- **Every row gets a new ID**; references follow the schema's foreign
  keys (`pragma_foreign_key_list`), so a new table or column needs no
  import code. A reference to the exporting user is L. A self-reference
  (`merged_into`) is set once its row is in. A missing reference in a
  nullable column becomes NULL; in a NOT NULL one the import is refused.
- **Shared rows are reused**, never changed: a live provider work (no
  parent, no `merged_into` or `deleted_at` in the export) is the
  server's live work of the same type with the same ID at the first of
  `registry.Sources` its `external_ids` has; its seasons are that work's
  of the same `sort_index`. A shared collection is the server's live one
  of the same `kind` with an equal `external_ids` entry, or with none,
  the same `name`. Everything else is added; custom works get
  `created_by` = L. Provider works, their seasons and shared collections
  are everyone's, so a hand-edited export can add catalog rows other
  users see: import exports you'd trust to add titles.
- **Not carried**: covers and photos (`works.cover_path`,
  `people.photo_path`, Steam `cover_path`/`cover_url`, the
  wishlist's included, and the other stores') and `collections.synced_at`. Provider works come without `metadata`, so
  the refresh chore fetches them, covers included.
- **Settings fill gaps**: L's `locale`, `theme`, `steam_id` and
  `steam_wishlist` are set only where NULL; the login and display name stay
  L's. Another Steam account's totals and achievements stay behind: L's
  next sync reads L's own. Play recorded for it comes along, under its ID.
- **Saved views**: a tag or person filter (`tag`, `recommender`,
  `companion`, opaque IDs) that decodes with this server's key to a row in
  the export is rewritten to the new row; otherwise it's dropped and
  counted.
- **Values** are read by the target column's type: in JSON, numbers for
  INTEGER and REAL, strings for TEXT, objects and arrays for JSON TEXT
  columns; in CSV, text parsed by type, empty is NULL in a nullable
  column. A wrong type, an unknown table or column, a repeated ID or a
  row the schema refuses aborts the import, naming the table and row.
  A CSV file has at most 256 columns.
- **Versions**: `format` must be `butaca-export` and `version` 1; a
  `schema_version` newer than the server's is refused, an older one read
  by column name (every upgrade fixture's export imports,
  `TestImportOlderExports`). Exports before 2026-12 left out the work an
  accepted match merged away; such a match is dropped.
- **One transaction**; `-dry-run` rolls it back. The CLI takes a
  snapshot first; the web page doesn't (the nightly one is there), and
  there's no Undo. Pending `matches` are queued after either.
