-- Remote MCP connections last as long as their user chose when making
-- them, from 30 days to no end, and users can make tokens for clients
-- that take a pasted one. A token is a grant without a client: one
-- access token that lasts as long as the grant. Nothing ends a grant for
-- being idle any more; used_at is when it was last seen. SQLite can't
-- relax NOT NULL in place, so oauth_grants is rebuilt, and oauth_tokens
-- with it (renaming a table rewrites the foreign keys pointing at it);
-- codes last a minute, so oauth_codes is simply made again.
PRAGMA legacy_alter_table = ON;
DROP TABLE oauth_codes;
ALTER TABLE oauth_tokens RENAME TO oauth_tokens_old;
ALTER TABLE oauth_grants RENAME TO oauth_grants_old;

-- A user's consent to one client, or a token the user made: what
-- Settings lists and revokes.
CREATE TABLE oauth_grants (
    id         INTEGER PRIMARY KEY,
    user_id    INTEGER NOT NULL REFERENCES users(id),
    client_id  TEXT REFERENCES oauth_clients(id), -- NULL: a token
    name       TEXT,                              -- a token's name, as the user typed it
    token_tail TEXT,                              -- a token's last four characters, to tell it apart
    scope      TEXT NOT NULL,
    resource   TEXT NOT NULL,                     -- the MCP URL tokens are bound to (RFC 8707)
    created_at TEXT NOT NULL,                     -- consent, or the token made
    expires_at TEXT NOT NULL,                     -- as chosen; '9999-12-31T23:59:59Z': no end
    used_at    TEXT,                              -- last seen (tokens issued, or a request); NULL: never
    revoked_at TEXT,
    revoked_by TEXT CHECK (revoked_by IN ('user', 'operator', 'client', 'reuse', 'access')),
    CHECK ((client_id IS NULL) = (name IS NOT NULL)),
    CHECK ((client_id IS NULL) = (token_tail IS NOT NULL))
) STRICT;
INSERT INTO oauth_grants (id, user_id, client_id, scope, resource, created_at, expires_at, used_at, revoked_at, revoked_by)
    SELECT id, user_id, client_id, scope, resource, created_at, expires_at, used_at, revoked_at, revoked_by FROM oauth_grants_old;

-- Access tokens (an hour, or as long as its grant for a token the user
-- made) and refresh tokens (rotated on every use; used_at set when
-- exchanged, and presenting it again revokes the grant).
CREATE TABLE oauth_tokens (
    hash       TEXT PRIMARY KEY,
    grant_id   INTEGER NOT NULL REFERENCES oauth_grants(id),
    kind       TEXT NOT NULL CHECK (kind IN ('access', 'refresh')),
    expires_at TEXT NOT NULL,
    used_at    TEXT
) STRICT;
INSERT INTO oauth_tokens (hash, grant_id, kind, expires_at, used_at)
    SELECT hash, grant_id, kind, expires_at, used_at FROM oauth_tokens_old;
DROP TABLE oauth_tokens_old;
DROP TABLE oauth_grants_old;
CREATE INDEX oauth_grants_user ON oauth_grants(user_id);
CREATE INDEX oauth_tokens_grant ON oauth_tokens(grant_id);
CREATE INDEX oauth_tokens_expires ON oauth_tokens(expires_at);

-- An authorization code: 60 seconds, single use, PKCE S256, carrying the
-- lifetime the user picked for the grant it makes. grant_id is set when it
-- is redeemed; a second redemption revokes that grant. Kept a day after
-- it expires, so going back to the consent page finds it was answered.
CREATE TABLE oauth_codes (
    hash           TEXT PRIMARY KEY,
    client_id      TEXT NOT NULL REFERENCES oauth_clients(id),
    user_id        INTEGER NOT NULL REFERENCES users(id),
    redirect_uri   TEXT NOT NULL,
    code_challenge TEXT NOT NULL,
    scope          TEXT NOT NULL,
    resource       TEXT NOT NULL,
    lifetime       TEXT NOT NULL CHECK (lifetime IN ('30d', '90d', '1y', 'none')),
    expires_at     TEXT NOT NULL,
    grant_id       INTEGER REFERENCES oauth_grants(id),
    UNIQUE (client_id, code_challenge)
) STRICT;
PRAGMA legacy_alter_table = OFF;
