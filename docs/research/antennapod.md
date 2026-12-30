# AntennaPod's database export

What an AntennaPod backup holds and what it can say about listening,
checked against an export from AntennaPod 3.11 (`PRAGMA user_version`
3110000) and the app's source (`model/.../feed/Feed.java`,
`FeedItem.java`, `FeedMedia.java`, `storage/database/.../PodDBAdapter.java`
and `DBWriter.java` on the `develop` branch, 2026-10). Butaca's reader is
`internal/antennapod`; what it makes of the data is in
`docs/decisions.md`, "AntennaPod import".

## The file

Settings → Import/Export → Database export writes
`AntennaPodBackup-YYYY-MM-DD.db`: the app's own SQLite database, copied
as is (rollback journal, not WAL, so it opens read-only without side
files). `android_metadata` holds the device locale. No Butaca-relevant
data lives anywhere else (the OPML export has subscriptions only).

The file is untrusted: the reader refuses views where its tables belong,
assumes no index, reads a number column holding anything but an integer
as absent (skipping a feed whose ID isn't one), and replaces bytes that
aren't UTF-8.

## Tables

| Table | One row per | What matters |
| --- | --- | --- |
| `Feeds` | podcast the app knows | `title`, `custom_title` (the user's rename), `download_url` (the feed URL: the identity; https for web feeds, `antennapod_local:<uri>` for a local folder), `link` (website), `author`, `state`, `last_update` (an HTTP ETag or Last-Modified header, not a time), `keep_updated` (0: the app stopped refreshing it). Also `username`/`password` for feeds behind HTTP auth: never read them. |
| `FeedItems` | episode | `feed` → `Feeds.id`, `pubDate`, `read` (play state), `item_identifier` (the RSS guid). `media` is a legacy column, always NULL: media rows point at items, not the reverse. |
| `FeedMedia` | episode's audio file | `feeditem` → `FeedItems.id`; `duration`, `position`, `played_duration`, `last_played_time`, `playback_completion_date`, `downloaded`. |
| `Queue` | queued episode | `feeditem`, `feed`. Up next, not history. |
| `Favorites` | starred episode | `feeditem`, `feed`. |
| `SimpleChapters`, `DownloadLog` | chapter; download attempt | Not useful for history. |

## Values and units

- **Times are Unix milliseconds, UTC** (`pubDate`, `last_played_time`,
  `playback_completion_date`, `downloaded`). 0 means "never". Taking a
  listen's local date needs a time zone: a listen late on 31 December in
  UTC can be New Year's Day locally.
- **Durations are milliseconds** (`duration`, `position`,
  `played_duration`).
- `Feeds.state`: 0 subscribed, 1 not subscribed (a feed previewed, or
  played from a preview without subscribing; kept so its history stays),
  2 archived.
- `FeedItems.read`: -1 new, 0 unplayed, 1 played.
- `FeedMedia.downloaded` is the download time (0: not downloaded); older
  versions stored 1 for "downloaded".

## What it says about listening

- **`last_played_time`** (the source calls it `lastPlayedTimeStatistics`):
  the last time any of the episode was played, updated during playback.
  The app's statistics filter by it.
- **`playback_completion_date`** (in the source, `lastPlayedTimeHistory`):
  the episode's time in the playback history list, set when playback adds
  it there (in the export checked, at or near the episode's end; a few
  started episodes have `last_played_time` but no history date). "Clear
  history" resets it to 0 for every episode. When set, it sits within
  moments of `last_played_time`.
- **`played_duration`**: total milliseconds of the episode played, ever
  (can exceed `duration` after a replay). The app's statistics count an
  episode as played when the history date and `played_duration` are both
  set.
- **Each episode keeps only its last listen.** There is no play log: an
  episode heard in 2024 and replayed in 2026 shows only 2026. Years come
  from the set of episodes' last listens, which is good enough to say
  which podcasts were heard in which year, not how much.
- **Marking played by hand** sets `read = 1` and nothing else: no date,
  no played time. Subscribing and marking a back catalogue played is
  common, so `read` alone doesn't mean listened to, and has no year.
- **History starts when the app does.** Listens before an install (or
  before a restore from an export without history) aren't there.
- **Unsubscribing deletes a feed with all its episodes** (`DBWriter.deleteFeed`
  → `removeFeed`, a hard delete): podcasts the user stopped following and
  removed leave no trace. Archiving keeps them (state 2).
- Played time is also kept for very short samples (a few seconds of a
  trailer), so an episode counts as listened to only at `minListen` (one
  minute) of play or half its duration (`internal/antennapod/antennapod.go`).

## Identity

`Feeds.download_url` is unique per feed. It changes if the publisher moves
the feed and the app follows the redirect (Podcast Index's `originalUrl`
can keep the older one). Private feeds (paid or members-only) carry a token
in the URL, in the query string or the path (Substack:
`https://api.substack.com/feed/podcast/<id>/private/<token>.rss`), and
some put the subscriber's email in `title` ("Show (private feed for
someone@example.com)"), or the feed's address. None of them goes to third parties; the rule and its
trade-off are in `docs/decisions.md`, "AntennaPod import".
