-- The work's IDs at other sites, found through Wikidata: a JSON object of
-- lists, e.g. {"wikidata": ["Q1"], "tmdb": [46195], "imdb": ["tt1"]}.
-- Kept apart from external_ids, which say where the work's data comes
-- from: an AniList anime show linked to its TMDB show is still AniList's.
-- A show's tmdb IDs are TMDB TV IDs, a film's TMDB movie IDs.
-- links_at: when Wikidata was last asked (NULL: never; NULL links with a
-- links_at: asked, nothing found).
-- Provider data (CC0, so no age limit): not audited, not exported.
ALTER TABLE works ADD COLUMN links TEXT
    CHECK (links IS NULL OR (json_valid(links) AND json_type(links) = 'object'));
ALTER TABLE works ADD COLUMN links_at TEXT;
