-- Genres: one vocabulary for every provider (decision "Genres"). Each
-- provider's own genre names (TMDB's, AniList's, IGDB's genres and
-- themes, book subjects and tags, BoardGameGeek categories, Podcast
-- Index categories) map onto Butaca's genre IDs in genre_names; names it
-- doesn't list are dropped. Pages name a genre by its message,
-- genre.<id>.
CREATE TABLE genre_names (
    vocabulary TEXT NOT NULL, -- tmdb, anilist, igdb, books (Hardcover and Open Library), bgg, podcastindex
    key TEXT NOT NULL,        -- the provider's ID for TMDB ('18') and IGDB ('genres/12', 'themes/17'), else its name in lower case
    genre TEXT NOT NULL,
    name TEXT,                -- the provider's name for an ID, to read and to check live
    PRIMARY KEY (vocabulary, key, genre)
);

INSERT INTO genre_names (vocabulary, key, genre, name) VALUES
    ('tmdb', '10759', 'action', 'Action & Adventure'),
    ('tmdb', '28', 'action', 'Action'),
    ('tmdb', '10759', 'adventure', 'Action & Adventure'),
    ('tmdb', '12', 'adventure', 'Adventure'),
    ('tmdb', '16', 'animation', 'Animation'),
    ('tmdb', '35', 'comedy', 'Comedy'),
    ('tmdb', '80', 'crime', 'Crime'),
    ('tmdb', '99', 'documentary', 'Documentary'),
    ('tmdb', '10766', 'drama', 'Soap'),
    ('tmdb', '18', 'drama', 'Drama'),
    ('tmdb', '10751', 'family', 'Family'),
    ('tmdb', '10765', 'fantasy', 'Sci-Fi & Fantasy'),
    ('tmdb', '14', 'fantasy', 'Fantasy'),
    ('tmdb', '36', 'history', 'History'),
    ('tmdb', '27', 'horror', 'Horror'),
    ('tmdb', '10762', 'kids', 'Kids'),
    ('tmdb', '10402', 'music', 'Music'),
    ('tmdb', '9648', 'mystery', 'Mystery'),
    ('tmdb', '10763', 'news', 'News'),
    ('tmdb', '10764', 'reality', 'Reality'),
    ('tmdb', '10749', 'romance', 'Romance'),
    ('tmdb', '10765', 'science_fiction', 'Sci-Fi & Fantasy'),
    ('tmdb', '878', 'science_fiction', 'Science Fiction'),
    ('tmdb', '53', 'thriller', 'Thriller'),
    ('tmdb', '10752', 'war', 'War'),
    ('tmdb', '10768', 'war', 'War & Politics'),
    ('tmdb', '37', 'western', 'Western'),
    ('anilist', 'action', 'action', NULL),
    ('anilist', 'adventure', 'adventure', NULL),
    ('anilist', 'animation', 'animation', NULL),
    ('anilist', 'comedy', 'comedy', NULL),
    ('anilist', 'drama', 'drama', NULL),
    ('anilist', 'fantasy', 'fantasy', NULL),
    ('anilist', 'mahou shoujo', 'fantasy', NULL),
    ('anilist', 'horror', 'horror', NULL),
    ('anilist', 'mecha', 'mecha', NULL),
    ('anilist', 'music', 'music', NULL),
    ('anilist', 'mystery', 'mystery', NULL),
    ('anilist', 'psychological', 'psychological', NULL),
    ('anilist', 'romance', 'romance', NULL),
    ('anilist', 'sci-fi', 'science_fiction', NULL),
    ('anilist', 'slice of life', 'slice_of_life', NULL),
    ('anilist', 'sports', 'sports', NULL),
    ('anilist', 'supernatural', 'supernatural', NULL),
    ('anilist', 'thriller', 'thriller', NULL),
    ('igdb', 'genres/25', 'action', 'Hack and slash/Beat ''em up'),
    ('igdb', 'themes/1', 'action', 'Action'),
    ('igdb', 'genres/2', 'adventure', 'Point-and-click'),
    ('igdb', 'genres/31', 'adventure', 'Adventure'),
    ('igdb', 'genres/30', 'arcade', 'Pinball'),
    ('igdb', 'genres/33', 'arcade', 'Arcade'),
    ('igdb', 'themes/28', 'business', 'Business'),
    ('igdb', 'genres/35', 'card_game', 'Card & Board Game'),
    ('igdb', 'themes/27', 'comedy', 'Comedy'),
    ('igdb', 'themes/31', 'drama', 'Drama'),
    ('igdb', 'themes/17', 'fantasy', 'Fantasy'),
    ('igdb', 'genres/4', 'fighting', 'Fighting'),
    ('igdb', 'themes/22', 'history', 'Historical'),
    ('igdb', 'themes/19', 'horror', 'Horror'),
    ('igdb', 'genres/32', 'indie', 'Indie'),
    ('igdb', 'themes/35', 'kids', 'Kids'),
    ('igdb', 'genres/7', 'music', 'Music'),
    ('igdb', 'themes/43', 'mystery', 'Mystery'),
    ('igdb', 'themes/32', 'nonfiction', 'Non-fiction'),
    ('igdb', 'themes/40', 'party', 'Party'),
    ('igdb', 'genres/8', 'platform', 'Platform'),
    ('igdb', 'genres/9', 'puzzle', 'Puzzle'),
    ('igdb', 'genres/10', 'racing', 'Racing'),
    ('igdb', 'genres/12', 'role_playing', 'Role-playing (RPG)'),
    ('igdb', 'themes/44', 'romance', 'Romance'),
    ('igdb', 'themes/18', 'science_fiction', 'Science fiction'),
    ('igdb', 'genres/5', 'shooter', 'Shooter'),
    ('igdb', 'genres/13', 'simulation', 'Simulator'),
    ('igdb', 'genres/14', 'sports', 'Sport'),
    ('igdb', 'themes/23', 'stealth', 'Stealth'),
    ('igdb', 'genres/11', 'strategy', 'Real Time Strategy (RTS)'),
    ('igdb', 'genres/15', 'strategy', 'Strategy'),
    ('igdb', 'genres/16', 'strategy', 'Turn-based strategy (TBS)'),
    ('igdb', 'genres/24', 'strategy', 'Tactical'),
    ('igdb', 'genres/36', 'strategy', 'MOBA'),
    ('igdb', 'themes/41', 'strategy', '4X (explore, expand, exploit, and exterminate)'),
    ('igdb', 'themes/21', 'survival', 'Survival'),
    ('igdb', 'themes/20', 'thriller', 'Thriller'),
    ('igdb', 'genres/26', 'trivia', 'Quiz/Trivia'),
    ('igdb', 'genres/34', 'visual_novel', 'Visual Novel'),
    ('igdb', 'themes/39', 'war', 'Warfare'),
    ('books', 'adventure', 'adventure', NULL),
    ('books', 'adventure fiction', 'adventure', NULL),
    ('books', 'adventure stories', 'adventure', NULL),
    ('books', 'autobiography', 'biography', NULL),
    ('books', 'biography', 'biography', NULL),
    ('books', 'biography & autobiography', 'biography', NULL),
    ('books', 'memoir', 'biography', NULL),
    ('books', 'memoirs', 'biography', NULL),
    ('books', 'business', 'business', NULL),
    ('books', 'business & economics', 'business', NULL),
    ('books', 'comedy', 'comedy', NULL),
    ('books', 'humor', 'comedy', NULL),
    ('books', 'humour', 'comedy', NULL),
    ('books', 'crime', 'crime', NULL),
    ('books', 'crime fiction', 'crime', NULL),
    ('books', 'true crime', 'crime', NULL),
    ('books', 'epic fantasy', 'fantasy', NULL),
    ('books', 'fantasy', 'fantasy', NULL),
    ('books', 'fantasy fiction', 'fantasy', NULL),
    ('books', 'high fantasy', 'fantasy', NULL),
    ('books', 'urban fantasy', 'fantasy', NULL),
    ('books', 'historical fiction', 'history', NULL),
    ('books', 'history', 'history', NULL),
    ('books', 'horror', 'horror', NULL),
    ('books', 'horror fiction', 'horror', NULL),
    ('books', 'horror tales', 'horror', NULL),
    ('books', 'children''s fiction', 'kids', NULL),
    ('books', 'children''s stories', 'kids', NULL),
    ('books', 'juvenile fiction', 'kids', NULL),
    ('books', 'music', 'music', NULL),
    ('books', 'detective and mystery stories', 'mystery', NULL),
    ('books', 'mystery', 'mystery', NULL),
    ('books', 'mystery fiction', 'mystery', NULL),
    ('books', 'non-fiction', 'nonfiction', NULL),
    ('books', 'nonfiction', 'nonfiction', NULL),
    ('books', 'love stories', 'romance', NULL),
    ('books', 'romance', 'romance', NULL),
    ('books', 'science', 'science', NULL),
    ('books', 'cyberpunk', 'science_fiction', NULL),
    ('books', 'dystopian', 'science_fiction', NULL),
    ('books', 'dystopias', 'science_fiction', NULL),
    ('books', 'sci-fi', 'science_fiction', NULL),
    ('books', 'science fiction', 'science_fiction', NULL),
    ('books', 'science-fiction', 'science_fiction', NULL),
    ('books', 'space opera', 'science_fiction', NULL),
    ('books', 'politics', 'society', NULL),
    ('books', 'social science', 'society', NULL),
    ('books', 'sociology', 'society', NULL),
    ('books', 'sports', 'sports', NULL),
    ('books', 'paranormal', 'supernatural', NULL),
    ('books', 'supernatural', 'supernatural', NULL),
    ('books', 'technology', 'technology', NULL),
    ('books', 'suspense', 'thriller', NULL),
    ('books', 'thriller', 'thriller', NULL),
    ('books', 'thrillers', 'thriller', NULL),
    ('books', 'war', 'war', NULL),
    ('books', 'war stories', 'war', NULL),
    ('books', 'western', 'western', NULL),
    ('books', 'western stories', 'western', NULL),
    ('books', 'westerns', 'western', NULL),
    ('books', 'young adult', 'young_adult', NULL),
    ('books', 'young adult fiction', 'young_adult', NULL),
    ('bgg', 'adventure', 'adventure', NULL),
    ('bgg', 'exploration', 'adventure', NULL),
    ('bgg', 'pirates', 'adventure', NULL),
    ('bgg', 'economic', 'business', NULL),
    ('bgg', 'animals', 'nature', NULL),
    ('bgg', 'environmental', 'nature', NULL),
    ('bgg', 'medical', 'science', NULL),
    ('bgg', 'card game', 'card_game', NULL),
    ('bgg', 'humor', 'comedy', NULL),
    ('bgg', 'mafia', 'crime', NULL),
    ('bgg', 'fantasy', 'fantasy', NULL),
    ('bgg', 'mythology', 'fantasy', NULL),
    ('bgg', 'fighting', 'fighting', NULL),
    ('bgg', 'age of reason', 'history', NULL),
    ('bgg', 'ancient', 'history', NULL),
    ('bgg', 'medieval', 'history', NULL),
    ('bgg', 'napoleonic', 'history', NULL),
    ('bgg', 'pike and shot', 'history', NULL),
    ('bgg', 'post-napoleonic', 'history', NULL),
    ('bgg', 'prehistoric', 'history', NULL),
    ('bgg', 'renaissance', 'history', NULL),
    ('bgg', 'horror', 'horror', NULL),
    ('bgg', 'zombies', 'horror', NULL),
    ('bgg', 'children''s game', 'kids', NULL),
    ('bgg', 'music', 'music', NULL),
    ('bgg', 'deduction', 'mystery', NULL),
    ('bgg', 'murder / mystery', 'mystery', NULL),
    ('bgg', 'party game', 'party', NULL),
    ('bgg', 'puzzle', 'puzzle', NULL),
    ('bgg', 'racing', 'racing', NULL),
    ('bgg', 'science fiction', 'science_fiction', NULL),
    ('bgg', 'space exploration', 'science_fiction', NULL),
    ('bgg', 'political', 'society', NULL),
    ('bgg', 'sports', 'sports', NULL),
    ('bgg', 'abstract strategy', 'strategy', NULL),
    ('bgg', 'spies / secret agents', 'thriller', NULL),
    ('bgg', 'trivia', 'trivia', NULL),
    ('bgg', 'american civil war', 'war', NULL),
    ('bgg', 'american revolutionary war', 'war', NULL),
    ('bgg', 'civil war', 'war', NULL),
    ('bgg', 'korean war', 'war', NULL),
    ('bgg', 'modern warfare', 'war', NULL),
    ('bgg', 'napoleonic', 'war', NULL),
    ('bgg', 'pike and shot', 'war', NULL),
    ('bgg', 'vietnam war', 'war', NULL),
    ('bgg', 'wargame', 'war', NULL),
    ('bgg', 'world war i', 'war', NULL),
    ('bgg', 'world war ii', 'war', NULL),
    ('bgg', 'american west', 'western', NULL),
    ('podcastindex', 'business', 'business', NULL),
    ('podcastindex', 'comedy', 'comedy', NULL),
    ('podcastindex', 'true crime', 'crime', NULL),
    ('podcastindex', 'documentary', 'documentary', NULL),
    ('podcastindex', 'drama', 'drama', NULL),
    ('podcastindex', 'family', 'family', NULL),
    ('podcastindex', 'history', 'history', NULL),
    ('podcastindex', 'kids', 'kids', NULL),
    ('podcastindex', 'music', 'music', NULL),
    ('podcastindex', 'daily', 'news', NULL),
    ('podcastindex', 'news', 'news', NULL),
    ('podcastindex', 'animals', 'nature', NULL),
    ('podcastindex', 'nature', 'nature', NULL),
    ('podcastindex', 'government', 'society', NULL),
    ('podcastindex', 'science', 'science', NULL),
    ('podcastindex', 'culture', 'society', NULL),
    ('podcastindex', 'politics', 'society', NULL),
    ('podcastindex', 'society', 'society', NULL),
    ('podcastindex', 'sports', 'sports', NULL),
    ('podcastindex', 'technology', 'technology', NULL);

-- works.genres: the work's genre IDs, a sorted JSON list, NULL when it has
-- none. Like lengths (0033), a column kept from metadata by triggers, so
-- lists filter on it cheaply and it goes with the data at TMDB's age
-- limit. A season carries its show's. Not audited, not exported.
ALTER TABLE works ADD COLUMN genres TEXT;

-- A custom work's genres, as its user picked them (a sorted JSON list of
-- genre IDs, NULL for none); its genres while it's custom. Audited and
-- exported like the rest of what the user typed.
ALTER TABLE works ADD COLUMN custom_genres TEXT;

-- The genres in each work's provider data, by vocabulary, as the key
-- genre_names matches and the provider's name: TMDB's (by ID);
-- AniList's for a manga or film (Media) and for each season of a walked
-- show, every anime being animation too; IGDB's genres and themes (by
-- ID); Hardcover's five most tagged genres and Open Library's subjects;
-- BoardGameGeek's categories; Podcast Index's categories. Each branch
-- reads works by id, so a query on one work_id reads that work alone.
CREATE VIEW v_metadata_genres(work_id, vocabulary, key, name) AS
SELECT w.id, 'tmdb', CAST(g.value ->> '$.id' AS TEXT), g.value ->> '$.name' FROM works w, json_each(w.metadata, '$.genres') g
    WHERE g.type = 'object'
UNION ALL
SELECT w.id, 'anilist', lower(g.value), g.value FROM works w, json_each(w.metadata, '$.Media.genres') g
UNION ALL
SELECT w.id, 'anilist', lower(g.value), g.value FROM works w, json_each(w.metadata, '$.anilist_chain.Seasons') s, json_each(s.value, '$.genres') g
UNION ALL
SELECT w.id, 'anilist', 'animation', 'Animation' FROM works w
    WHERE w.metadata ->> '$.Media.type' = 'ANIME' OR json_type(w.metadata, '$.anilist_chain') = 'object'
UNION ALL
SELECT w.id, 'igdb', 'genres/' || (g.value ->> '$.id'), g.value ->> '$.name' FROM works w, json_each(w.metadata, '$[0].genres') g
    WHERE g.type = 'object'
UNION ALL
SELECT w.id, 'igdb', 'themes/' || (g.value ->> '$.id'), g.value ->> '$.name' FROM works w, json_each(w.metadata, '$[0].themes') g
    WHERE g.type = 'object'
UNION ALL
SELECT w.id, 'books', lower(g.value ->> '$.tag'), g.value ->> '$.tag' FROM works w, json_each(w.metadata, '$.books[0].cached_tags.Genre') g
    WHERE g.key < 5
UNION ALL
SELECT w.id, 'books', lower(g.value), g.value FROM works w, json_each(w.metadata, '$.work.subjects') g
UNION ALL
SELECT w.id, 'bgg', lower(g.value ->> '$.value'), g.value ->> '$.value' FROM works w, json_each(w.metadata, '$.links') g
    WHERE g.value ->> '$.type' = 'boardgamecategory'
UNION ALL
SELECT w.id, 'podcastindex', lower(g.value), g.value FROM works w, json_each(w.metadata, '$.feed.categories') g;

-- Each provider work's genres, for the whole catalog in one pass (works
-- with none are left out): the first fill reads it. It reads every work,
-- so filtering it by work_id doesn't make it cheap; the triggers below
-- compute one work's on their own.
CREATE VIEW v_work_genres(work_id, genres) AS
SELECT v.work_id, json_group_array(DISTINCT n.genre ORDER BY n.genre)
FROM v_metadata_genres v JOIN genre_names n ON n.vocabulary = v.vocabulary AND n.key = v.key
GROUP BY v.work_id;

-- Each trigger works out its one work's genres; a show's reach its
-- seasons.
CREATE TRIGGER works_genres_insert AFTER INSERT ON works BEGIN
    UPDATE works SET genres = CASE
        WHEN NEW.parent_id IS NOT NULL THEN (SELECT p.genres FROM works p WHERE p.id = NEW.parent_id)
        WHEN NEW.is_custom THEN NEW.custom_genres
        ELSE (SELECT nullif(json_group_array(DISTINCT n.genre ORDER BY n.genre), '[]')
            FROM v_metadata_genres v JOIN genre_names n ON n.vocabulary = v.vocabulary AND n.key = v.key
            WHERE v.work_id = NEW.id) END
    WHERE id = NEW.id;
END;

CREATE TRIGGER works_genres_update AFTER UPDATE OF metadata, parent_id, is_custom, custom_genres ON works BEGIN
    UPDATE works SET genres = CASE
        WHEN NEW.parent_id IS NOT NULL THEN (SELECT p.genres FROM works p WHERE p.id = NEW.parent_id)
        WHEN NEW.is_custom THEN NEW.custom_genres
        ELSE (SELECT nullif(json_group_array(DISTINCT n.genre ORDER BY n.genre), '[]')
            FROM v_metadata_genres v JOIN genre_names n ON n.vocabulary = v.vocabulary AND n.key = v.key
            WHERE v.work_id = NEW.id) END
    WHERE id = NEW.id;
    UPDATE works SET genres = (SELECT p.genres FROM works p WHERE p.id = NEW.id)
    WHERE parent_id = NEW.id;
END;

-- Genres in provider data that genre_names doesn't map, with how many
-- works have each: what the vocabulary could grow by.
CREATE VIEW v_unmapped_genres(vocabulary, key, name, works) AS
SELECT v.vocabulary, v.key, min(v.name), count(DISTINCT v.work_id) FROM v_metadata_genres v
WHERE v.key IS NOT NULL AND NOT EXISTS (SELECT 1 FROM genre_names n WHERE n.vocabulary = v.vocabulary AND n.key = v.key)
GROUP BY 1, 2;

-- The first fill. A later migration that changes genre_names runs these
-- three again: the triggers only fire when a work is written.
UPDATE works SET genres = NULL WHERE parent_id IS NULL AND NOT is_custom AND genres IS NOT NULL;
UPDATE works SET genres = g.genres FROM v_work_genres g
WHERE g.work_id = works.id AND works.parent_id IS NULL AND NOT works.is_custom;
UPDATE works SET genres = (SELECT p.genres FROM works p WHERE p.id = works.parent_id)
WHERE parent_id IS NOT NULL;

-- How many of each user's live entries of each work type have each
-- genre, kept by triggers so the library filter lists the genres of the
-- types it shows without reading every entry's work. A count can reach
-- 0; readers skip those.
CREATE TABLE genre_counts (
    user_id INTEGER NOT NULL REFERENCES users(id),
    type    TEXT NOT NULL,
    genre   TEXT NOT NULL,
    entries INTEGER NOT NULL,
    PRIMARY KEY (user_id, type, genre)
) STRICT;

INSERT INTO genre_counts (user_id, type, genre, entries)
SELECT e.user_id, w.type, g.value, count(DISTINCT e.id)
FROM library_entries e JOIN works w ON w.id = e.work_id, json_each(w.genres) g
WHERE e.deleted_at IS NULL AND g.type = 'text'
GROUP BY 1, 2, 3;

CREATE TRIGGER genre_counts_entry_insert AFTER INSERT ON library_entries WHEN NEW.deleted_at IS NULL BEGIN
    INSERT INTO genre_counts (user_id, type, genre, entries)
    SELECT DISTINCT NEW.user_id, w.type, g.value, 1 FROM works w, json_each(w.genres) g WHERE w.id = NEW.work_id AND g.type = 'text'
    ON CONFLICT DO UPDATE SET entries = entries + 1;
END;

CREATE TRIGGER genre_counts_entry_update AFTER UPDATE OF user_id, work_id, deleted_at ON library_entries BEGIN
    UPDATE genre_counts SET entries = entries - 1
    WHERE OLD.deleted_at IS NULL AND user_id = OLD.user_id
        AND (type, genre) IN (SELECT w.type, g.value FROM works w, json_each(w.genres) g WHERE w.id = OLD.work_id);
    INSERT INTO genre_counts (user_id, type, genre, entries)
    SELECT DISTINCT NEW.user_id, w.type, g.value, 1 FROM works w, json_each(w.genres) g
    WHERE NEW.deleted_at IS NULL AND w.id = NEW.work_id AND g.type = 'text'
    ON CONFLICT DO UPDATE SET entries = entries + 1;
END;

CREATE TRIGGER genre_counts_entry_delete AFTER DELETE ON library_entries WHEN OLD.deleted_at IS NULL BEGIN
    UPDATE genre_counts SET entries = entries - 1
    WHERE user_id = OLD.user_id
        AND (type, genre) IN (SELECT w.type, g.value FROM works w, json_each(w.genres) g WHERE w.id = OLD.work_id);
END;

-- A work's new genres, or new type, move its live entries' counts. A
-- user has at most one live entry per work.
CREATE TRIGGER genre_counts_work_update AFTER UPDATE OF genres, type ON works
WHEN OLD.genres IS NOT NEW.genres OR OLD.type IS NOT NEW.type BEGIN
    UPDATE genre_counts SET entries = entries - 1
    WHERE type = OLD.type AND genre IN (SELECT value FROM json_each(OLD.genres))
        AND user_id IN (SELECT user_id FROM library_entries WHERE work_id = NEW.id AND deleted_at IS NULL);
    INSERT INTO genre_counts (user_id, type, genre, entries)
    SELECT DISTINCT e.user_id, NEW.type, g.value, 1 FROM library_entries e, json_each(NEW.genres) g
    WHERE e.work_id = NEW.id AND e.deleted_at IS NULL AND g.type = 'text'
    ON CONFLICT DO UPDATE SET entries = entries + 1;
END;
