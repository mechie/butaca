-- Background jobs that must survive restarts (metadata refreshes, cover
-- downloads; the Keep import's matching queue later). One runner in the
-- app works through them; see internal/jobs/queue.go. Not user data: not
-- audited.
CREATE TABLE jobs (
    id         INTEGER PRIMARY KEY,
    kind       TEXT NOT NULL,
    key        TEXT NOT NULL,  -- what it's about, e.g. "work:12"; one pending job per kind and key
    payload    TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(payload)),
    run_after  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    attempts   INTEGER NOT NULL DEFAULT 0,
    last_error TEXT,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    done_at    TEXT,           -- set on success, or when it gave up (last_error says why)
    failed     INTEGER NOT NULL DEFAULT 0 CHECK (failed IN (0,1))
) STRICT;
CREATE UNIQUE INDEX jobs_pending ON jobs(kind, key) WHERE done_at IS NULL;
CREATE INDEX jobs_due ON jobs(run_after) WHERE done_at IS NULL;

-- When works.metadata was fetched from its provider (UTC). TMDB data must
-- be refreshed or dropped before BUTACA_TMDB_MAX_AGE_DAYS.
ALTER TABLE works ADD COLUMN metadata_at TEXT;
UPDATE works SET metadata_at = updated_at WHERE metadata IS NOT NULL;
