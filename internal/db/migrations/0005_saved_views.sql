-- Saved library views: a name for a set of library filters and a sort.
-- query is the library page's query string, keeping only known
-- parameters, in a canonical order (internal/web/lists.go).
CREATE TABLE saved_views (
    id         INTEGER PRIMARY KEY,
    user_id    INTEGER NOT NULL REFERENCES users(id),
    name       TEXT NOT NULL COLLATE NOCASE CHECK (name <> ''),
    query      TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    deleted_at TEXT
) STRICT;
CREATE UNIQUE INDEX saved_views_name ON saved_views(user_id, name) WHERE deleted_at IS NULL;
