-- Anime shows matched to AniList (M3). Picking an AniList entry for an
-- imported show walks its season chain; the proposal (the picked entry,
-- the walked chain, and which of the imported show's seasons go to which
-- chain season) is kept on the match row until it's accepted, by the
-- matching job when it is unambiguous, else from the review page.
-- internal/match builds it; internal/store/matches.go keeps it. Provider
-- data, like the candidates: not exported.
ALTER TABLE matches ADD COLUMN proposal TEXT
    CHECK (proposal IS NULL OR (json_valid(proposal) AND json_type(proposal) = 'object'));
