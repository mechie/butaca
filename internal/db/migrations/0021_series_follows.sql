-- A user's say in a shared series' news (store.NewInSeries). Without a
-- row, a series is followed once the user has finished one of its works.
-- news_seen_at: when they last skipped its news (entries out before then,
-- and announced ones known by then, aren't news any more); muted_at: they
-- stopped following it. Rows are never deleted: following again clears
-- muted_at.
CREATE TABLE series_follows (
    user_id       INTEGER NOT NULL REFERENCES users(id),
    collection_id INTEGER NOT NULL REFERENCES collections(id),
    news_seen_at  TEXT,
    muted_at      TEXT,
    created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    PRIMARY KEY (user_id, collection_id)
) STRICT;
