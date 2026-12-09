-- Remote MCP access: Butaca as its own OAuth 2.1 authorization server
-- (internal/oauth; design in docs/research/mcp.md). Credentials, not the
-- user's data: not audited, not exported. Tokens and codes are stored as
-- SHA-256 hashes only; expired ones are pruned. Grants are never deleted:
-- an ended grant keeps revoked_at (or its expires_at passes).

-- A client registered by Dynamic Client Registration (RFC 7591), e.g. one
-- per assistant connection. Public clients: no secret. A client that never
-- got a grant is pruned a day after registering.
CREATE TABLE oauth_clients (
    id            TEXT PRIMARY KEY,          -- client_id, random
    name          TEXT NOT NULL,             -- client_name as sent; shown on the consent page
    redirect_uris TEXT NOT NULL CHECK (json_valid(redirect_uris)), -- JSON array, each one allowed
    created_at    TEXT NOT NULL
) STRICT;

-- A user's consent to one client: what Settings lists and revokes.
CREATE TABLE oauth_grants (
    id         INTEGER PRIMARY KEY,
    user_id    INTEGER NOT NULL REFERENCES users(id),
    client_id  TEXT NOT NULL REFERENCES oauth_clients(id),
    scope      TEXT NOT NULL,
    resource   TEXT NOT NULL,                -- the MCP URL tokens are bound to (RFC 8707)
    created_at TEXT NOT NULL,                -- consent
    expires_at TEXT NOT NULL,                -- consent + 90 days, however active
    used_at    TEXT NOT NULL,                -- last tokens issued; 30 days idle ends the grant
    revoked_at TEXT,
    revoked_by TEXT CHECK (revoked_by IN ('user', 'operator', 'client', 'reuse', 'access'))
) STRICT;
CREATE INDEX oauth_grants_user ON oauth_grants(user_id);

-- An authorization code: 60 seconds, single use, PKCE S256. grant_id is
-- set when it is redeemed; a second redemption revokes that grant.
CREATE TABLE oauth_codes (
    hash           TEXT PRIMARY KEY,
    client_id      TEXT NOT NULL REFERENCES oauth_clients(id),
    user_id        INTEGER NOT NULL REFERENCES users(id),
    redirect_uri   TEXT NOT NULL,
    code_challenge TEXT NOT NULL,
    scope          TEXT NOT NULL,
    resource       TEXT NOT NULL,
    expires_at     TEXT NOT NULL,
    grant_id       INTEGER REFERENCES oauth_grants(id)
) STRICT;

-- Access tokens (an hour) and refresh tokens (rotated on every use;
-- used_at set when exchanged, and presenting it again revokes the grant).
CREATE TABLE oauth_tokens (
    hash       TEXT PRIMARY KEY,
    grant_id   INTEGER NOT NULL REFERENCES oauth_grants(id),
    kind       TEXT NOT NULL CHECK (kind IN ('access', 'refresh')),
    expires_at TEXT NOT NULL,
    used_at    TEXT
) STRICT;
CREATE INDEX oauth_tokens_grant ON oauth_tokens(grant_id);
CREATE INDEX oauth_tokens_expires ON oauth_tokens(expires_at);
