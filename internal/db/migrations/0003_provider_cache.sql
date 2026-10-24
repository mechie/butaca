-- Metadata providers (M2).

-- Responses from provider APIs, so repeated searches and fetches don't
-- spend the request budgets in docs/research/providers.md. Not user data:
-- not audited, safe to clear.
CREATE TABLE provider_cache (
    provider   TEXT NOT NULL,
    key        TEXT NOT NULL,  -- the request: method, URL without secrets, body hash
    body       BLOB NOT NULL,
    fetched_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ', 'now')),
    expires_at TEXT NOT NULL,
    PRIMARY KEY (provider, key)
) STRICT;
CREATE INDEX provider_cache_expires ON provider_cache(expires_at);

-- Small per-provider values that must survive restarts, such as IGDB's
-- access token (kept in the database, not a file). value may be secret:
-- never log it.
CREATE TABLE provider_state (
    provider   TEXT NOT NULL,
    key        TEXT NOT NULL,
    value      TEXT NOT NULL,
    expires_at TEXT,
    PRIMARY KEY (provider, key)
) STRICT;

