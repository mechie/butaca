-- Genres: one vocabulary for every provider (decision "Genres"). Each
-- provider's own genre names (TMDB's, AniList's, IGDB's genres and
-- themes, book subjects and tags, BoardGameGeek categories, Podcast
-- Index categories) map onto Butaca's genre IDs in genre_names; names it
-- doesn't list are dropped. Pages name a genre by its message,
-- genre.<id>.
CREATE TABLE genre_names (
    vocabulary TEXT NOT NULL, -- tmdb, anilist, igdb, books (Hardcover and Open Library), bgg, podcastindex
    name TEXT NOT NULL,       -- the provider's name, lower case
    genre TEXT NOT NULL,
    PRIMARY KEY (vocabulary, name, genre)
);

INSERT INTO genre_names (vocabulary, name, genre) VALUES
    ('tmdb', 'action', 'action'),
    ('tmdb', 'action & adventure', 'action'),
    ('tmdb', 'action & adventure', 'adventure'),
    ('tmdb', 'adventure', 'adventure'),
    ('tmdb', 'animation', 'animation'),
    ('tmdb', 'comedy', 'comedy'),
    ('tmdb', 'crime', 'crime'),
    ('tmdb', 'documentary', 'documentary'),
    ('tmdb', 'drama', 'drama'),
    ('tmdb', 'soap', 'drama'),
    ('tmdb', 'family', 'family'),
    ('tmdb', 'fantasy', 'fantasy'),
    ('tmdb', 'sci-fi & fantasy', 'fantasy'),
    ('tmdb', 'history', 'history'),
    ('tmdb', 'horror', 'horror'),
    ('tmdb', 'kids', 'kids'),
    ('tmdb', 'music', 'music'),
    ('tmdb', 'mystery', 'mystery'),
    ('tmdb', 'news', 'news'),
    ('tmdb', 'reality', 'reality'),
    ('tmdb', 'romance', 'romance'),
    ('tmdb', 'sci-fi & fantasy', 'science_fiction'),
    ('tmdb', 'science fiction', 'science_fiction'),
    ('tmdb', 'thriller', 'thriller'),
    ('tmdb', 'war', 'war'),
    ('tmdb', 'war & politics', 'war'),
    ('tmdb', 'western', 'western'),
    ('anilist', 'action', 'action'),
    ('anilist', 'adventure', 'adventure'),
    ('anilist', 'animation', 'animation'),
    ('anilist', 'comedy', 'comedy'),
    ('anilist', 'drama', 'drama'),
    ('anilist', 'fantasy', 'fantasy'),
    ('anilist', 'mahou shoujo', 'fantasy'),
    ('anilist', 'horror', 'horror'),
    ('anilist', 'mecha', 'mecha'),
    ('anilist', 'music', 'music'),
    ('anilist', 'mystery', 'mystery'),
    ('anilist', 'psychological', 'psychological'),
    ('anilist', 'romance', 'romance'),
    ('anilist', 'sci-fi', 'science_fiction'),
    ('anilist', 'slice of life', 'slice_of_life'),
    ('anilist', 'sports', 'sports'),
    ('anilist', 'supernatural', 'supernatural'),
    ('anilist', 'thriller', 'thriller'),
    ('igdb', 'action', 'action'),
    ('igdb', 'hack and slash/beat ''em up', 'action'),
    ('igdb', 'adventure', 'adventure'),
    ('igdb', 'point-and-click', 'adventure'),
    ('igdb', 'arcade', 'arcade'),
    ('igdb', 'pinball', 'arcade'),
    ('igdb', 'business', 'business'),
    ('igdb', 'card & board game', 'card_game'),
    ('igdb', 'comedy', 'comedy'),
    ('igdb', 'drama', 'drama'),
    ('igdb', 'fantasy', 'fantasy'),
    ('igdb', 'fighting', 'fighting'),
    ('igdb', 'historical', 'history'),
    ('igdb', 'horror', 'horror'),
    ('igdb', 'indie', 'indie'),
    ('igdb', 'kids', 'kids'),
    ('igdb', 'music', 'music'),
    ('igdb', 'mystery', 'mystery'),
    ('igdb', 'non-fiction', 'nonfiction'),
    ('igdb', 'party', 'party'),
    ('igdb', 'platform', 'platform'),
    ('igdb', 'puzzle', 'puzzle'),
    ('igdb', 'racing', 'racing'),
    ('igdb', 'role-playing (rpg)', 'role_playing'),
    ('igdb', 'romance', 'romance'),
    ('igdb', 'science fiction', 'science_fiction'),
    ('igdb', 'shooter', 'shooter'),
    ('igdb', 'simulator', 'simulation'),
    ('igdb', 'sport', 'sports'),
    ('igdb', 'stealth', 'stealth'),
    ('igdb', '4x (explore, expand, exploit, and exterminate)', 'strategy'),
    ('igdb', 'moba', 'strategy'),
    ('igdb', 'real time strategy (rts)', 'strategy'),
    ('igdb', 'strategy', 'strategy'),
    ('igdb', 'tactical', 'strategy'),
    ('igdb', 'turn-based strategy (tbs)', 'strategy'),
    ('igdb', 'survival', 'survival'),
    ('igdb', 'thriller', 'thriller'),
    ('igdb', 'quiz/trivia', 'trivia'),
    ('igdb', 'visual novel', 'visual_novel'),
    ('igdb', 'warfare', 'war'),
    ('books', 'adventure', 'adventure'),
    ('books', 'adventure fiction', 'adventure'),
    ('books', 'adventure stories', 'adventure'),
    ('books', 'autobiography', 'biography'),
    ('books', 'biography', 'biography'),
    ('books', 'biography & autobiography', 'biography'),
    ('books', 'memoir', 'biography'),
    ('books', 'memoirs', 'biography'),
    ('books', 'business', 'business'),
    ('books', 'business & economics', 'business'),
    ('books', 'comedy', 'comedy'),
    ('books', 'humor', 'comedy'),
    ('books', 'humour', 'comedy'),
    ('books', 'crime', 'crime'),
    ('books', 'crime fiction', 'crime'),
    ('books', 'true crime', 'crime'),
    ('books', 'epic fantasy', 'fantasy'),
    ('books', 'fantasy', 'fantasy'),
    ('books', 'fantasy fiction', 'fantasy'),
    ('books', 'high fantasy', 'fantasy'),
    ('books', 'urban fantasy', 'fantasy'),
    ('books', 'historical fiction', 'history'),
    ('books', 'history', 'history'),
    ('books', 'horror', 'horror'),
    ('books', 'horror fiction', 'horror'),
    ('books', 'horror tales', 'horror'),
    ('books', 'children''s fiction', 'kids'),
    ('books', 'children''s stories', 'kids'),
    ('books', 'juvenile fiction', 'kids'),
    ('books', 'music', 'music'),
    ('books', 'detective and mystery stories', 'mystery'),
    ('books', 'mystery', 'mystery'),
    ('books', 'mystery fiction', 'mystery'),
    ('books', 'non-fiction', 'nonfiction'),
    ('books', 'nonfiction', 'nonfiction'),
    ('books', 'love stories', 'romance'),
    ('books', 'romance', 'romance'),
    ('books', 'science', 'science'),
    ('books', 'cyberpunk', 'science_fiction'),
    ('books', 'dystopian', 'science_fiction'),
    ('books', 'dystopias', 'science_fiction'),
    ('books', 'sci-fi', 'science_fiction'),
    ('books', 'science fiction', 'science_fiction'),
    ('books', 'science-fiction', 'science_fiction'),
    ('books', 'space opera', 'science_fiction'),
    ('books', 'politics', 'society'),
    ('books', 'social science', 'society'),
    ('books', 'sociology', 'society'),
    ('books', 'sports', 'sports'),
    ('books', 'paranormal', 'supernatural'),
    ('books', 'supernatural', 'supernatural'),
    ('books', 'technology', 'technology'),
    ('books', 'suspense', 'thriller'),
    ('books', 'thriller', 'thriller'),
    ('books', 'thrillers', 'thriller'),
    ('books', 'war', 'war'),
    ('books', 'war stories', 'war'),
    ('books', 'western', 'western'),
    ('books', 'western stories', 'western'),
    ('books', 'westerns', 'western'),
    ('books', 'young adult', 'young_adult'),
    ('books', 'young adult fiction', 'young_adult'),
    ('bgg', 'adventure', 'adventure'),
    ('bgg', 'exploration', 'adventure'),
    ('bgg', 'pirates', 'adventure'),
    ('bgg', 'economic', 'business'),
    ('bgg', 'card game', 'card_game'),
    ('bgg', 'humor', 'comedy'),
    ('bgg', 'mafia', 'crime'),
    ('bgg', 'fantasy', 'fantasy'),
    ('bgg', 'mythology', 'fantasy'),
    ('bgg', 'fighting', 'fighting'),
    ('bgg', 'age of reason', 'history'),
    ('bgg', 'ancient', 'history'),
    ('bgg', 'medieval', 'history'),
    ('bgg', 'napoleonic', 'history'),
    ('bgg', 'pike and shot', 'history'),
    ('bgg', 'post-napoleonic', 'history'),
    ('bgg', 'prehistoric', 'history'),
    ('bgg', 'renaissance', 'history'),
    ('bgg', 'horror', 'horror'),
    ('bgg', 'zombies', 'horror'),
    ('bgg', 'children''s game', 'kids'),
    ('bgg', 'music', 'music'),
    ('bgg', 'deduction', 'mystery'),
    ('bgg', 'murder/mystery', 'mystery'),
    ('bgg', 'party game', 'party'),
    ('bgg', 'puzzle', 'puzzle'),
    ('bgg', 'racing', 'racing'),
    ('bgg', 'science fiction', 'science_fiction'),
    ('bgg', 'space exploration', 'science_fiction'),
    ('bgg', 'sports', 'sports'),
    ('bgg', 'abstract strategy', 'strategy'),
    ('bgg', 'spies/secret agents', 'thriller'),
    ('bgg', 'trivia', 'trivia'),
    ('bgg', 'american civil war', 'war'),
    ('bgg', 'american revolutionary war', 'war'),
    ('bgg', 'civil war', 'war'),
    ('bgg', 'korean war', 'war'),
    ('bgg', 'modern warfare', 'war'),
    ('bgg', 'napoleonic', 'war'),
    ('bgg', 'pike and shot', 'war'),
    ('bgg', 'vietnam war', 'war'),
    ('bgg', 'wargame', 'war'),
    ('bgg', 'world war i', 'war'),
    ('bgg', 'world war ii', 'war'),
    ('bgg', 'american west', 'western'),
    ('podcastindex', 'animation', 'animation'),
    ('podcastindex', 'business', 'business'),
    ('podcastindex', 'comedy', 'comedy'),
    ('podcastindex', 'crime', 'crime'),
    ('podcastindex', 'true crime', 'crime'),
    ('podcastindex', 'documentary', 'documentary'),
    ('podcastindex', 'drama', 'drama'),
    ('podcastindex', 'family', 'family'),
    ('podcastindex', 'history', 'history'),
    ('podcastindex', 'kids', 'kids'),
    ('podcastindex', 'music', 'music'),
    ('podcastindex', 'daily', 'news'),
    ('podcastindex', 'news', 'news'),
    ('podcastindex', 'politics', 'news'),
    ('podcastindex', 'science', 'science'),
    ('podcastindex', 'science-fiction', 'science_fiction'),
    ('podcastindex', 'culture', 'society'),
    ('podcastindex', 'society', 'society'),
    ('podcastindex', 'sports', 'sports'),
    ('podcastindex', 'technology', 'technology');

-- works.genres: the work's genre IDs, a sorted JSON list, NULL when it has
-- none. Like lengths (0033), a column kept from metadata by triggers, so
-- lists filter on it cheaply and it goes with the data at TMDB's age
-- limit. A season carries its show's. Not audited, not exported.
ALTER TABLE works ADD COLUMN genres TEXT;

-- A custom work's genres, as its user picked them (a sorted JSON list of
-- genre IDs, NULL for none); its genres while it's custom. Audited and
-- exported like the rest of what the user typed.
ALTER TABLE works ADD COLUMN custom_genres TEXT;

-- The genre names in each work's provider data, by vocabulary:
-- TMDB's genres; AniList's for a manga or film (Media) and for each
-- season of a walked show, every anime being animation too; IGDB's
-- genres and themes; Hardcover's five most tagged genres and Open
-- Library's subjects; BoardGameGeek's categories; Podcast Index's
-- categories.
CREATE VIEW v_metadata_genres(work_id, vocabulary, name) AS
SELECT w.id, 'tmdb', g.value ->> '$.name' FROM works w, json_each(w.metadata, '$.genres') g
    WHERE g.type = 'object'
UNION ALL
SELECT w.id, 'anilist', g.value FROM works w, json_each(w.metadata, '$.Media.genres') g
UNION ALL
SELECT w.id, 'anilist', g.value FROM works w, json_each(w.metadata, '$.anilist_chain.Seasons') s, json_each(s.value, '$.genres') g
UNION ALL
SELECT w.id, 'anilist', 'animation' FROM works w
    WHERE w.metadata ->> '$.Media.type' = 'ANIME' OR json_type(w.metadata, '$.anilist_chain') = 'object'
UNION ALL
SELECT w.id, 'igdb', g.value ->> '$.name' FROM works w, json_each(w.metadata, '$[0].genres') g
UNION ALL
SELECT w.id, 'igdb', g.value ->> '$.name' FROM works w, json_each(w.metadata, '$[0].themes') g
UNION ALL
SELECT w.id, 'books', g.value ->> '$.tag' FROM works w, json_each(w.metadata, '$.books[0].cached_tags.Genre') g
    WHERE g.key < 5
UNION ALL
SELECT w.id, 'books', g.value FROM works w, json_each(w.metadata, '$.work.subjects') g
UNION ALL
SELECT w.id, 'bgg', g.value ->> '$.value' FROM works w, json_each(w.metadata, '$.links') g
    WHERE g.value ->> '$.type' = 'boardgamecategory'
UNION ALL
SELECT w.id, 'podcastindex', g.value FROM works w, json_each(w.metadata, '$.feed.categories') g;

-- The genres a top-level work's metadata gives.
CREATE VIEW v_work_genres(work_id, genres) AS
SELECT v.work_id, json_group_array(DISTINCT n.genre ORDER BY n.genre)
FROM v_metadata_genres v JOIN genre_names n ON n.vocabulary = v.vocabulary AND n.name = lower(v.name)
GROUP BY v.work_id;

-- What a work's genres are: its show's for a season, those its user
-- picked for a custom work, else its provider data's.
CREATE VIEW v_genres_of(work_id, genres) AS
SELECT w.id, CASE
    WHEN w.parent_id IS NOT NULL THEN (SELECT p.genres FROM works p WHERE p.id = w.parent_id)
    WHEN w.is_custom THEN w.custom_genres
    ELSE (SELECT g.genres FROM v_work_genres g WHERE g.work_id = w.id) END
FROM works w;

-- A show's change reaches its seasons.
CREATE TRIGGER works_genres_insert AFTER INSERT ON works BEGIN
    UPDATE works SET genres = (SELECT genres FROM v_genres_of WHERE work_id = works.id)
    WHERE id = NEW.id;
END;

CREATE TRIGGER works_genres_update AFTER UPDATE OF metadata, parent_id, is_custom, custom_genres ON works BEGIN
    UPDATE works SET genres = (SELECT genres FROM v_genres_of WHERE work_id = works.id)
    WHERE id = NEW.id;
    UPDATE works SET genres = (SELECT p.genres FROM works p WHERE p.id = NEW.id)
    WHERE parent_id = NEW.id;
END;

-- Names in provider data that genre_names doesn't map, with how many
-- works have each: what the vocabulary could grow by.
CREATE VIEW v_unmapped_genres(vocabulary, name, works) AS
SELECT v.vocabulary, lower(v.name), count(DISTINCT v.work_id) FROM v_metadata_genres v
WHERE v.name IS NOT NULL AND NOT EXISTS (SELECT 1 FROM genre_names n WHERE n.vocabulary = v.vocabulary AND n.name = lower(v.name))
GROUP BY 1, 2;

UPDATE works SET genres = (SELECT genres FROM v_genres_of WHERE work_id = works.id)
WHERE parent_id IS NULL;
UPDATE works SET genres = (SELECT p.genres FROM works p WHERE p.id = works.parent_id)
WHERE parent_id IS NOT NULL;
