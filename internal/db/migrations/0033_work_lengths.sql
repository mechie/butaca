-- How long a work is, read from its provider data: a film's runtime, a
-- season's episodes and their runtime, a show's totals over its live
-- seasons. minutes counts what has aired; episodes is how many the
-- provider lists (NULL: unknown, for a show when any season's is),
-- aired_episodes how many were out when it was fetched.
-- Columns rather than reads of metadata at query time, so lists can sort
-- by length; triggers keep them in step with metadata, so data dropped
-- at TMDB's age limit takes them with it. Not audited, not exported.
ALTER TABLE works ADD COLUMN minutes INTEGER;
ALTER TABLE works ADD COLUMN episodes INTEGER;
ALTER TABLE works ADD COLUMN aired_episodes INTEGER;

-- The lengths of films and seasons in their provider data: a TMDB film's
-- runtime, an AniList film's duration times its episodes (a short OVA); a TMDB season's episodes (stored
-- trimmed to number, air date and runtime), or an AniList season's entry
-- in its show's walk (episodes, aired, minutes per episode).
CREATE VIEW v_metadata_lengths(work_id, minutes, episodes, aired_episodes) AS
SELECT w.id,
    CASE
        WHEN w.type = 'movie' THEN nullif(coalesce(w.metadata ->> '$.runtime',
            (w.metadata ->> '$.Media.duration') * coalesce(w.metadata ->> '$.Media.episodes', 1)), 0)
        WHEN json_type(w.metadata, '$.episodes') = 'array' THEN
            (SELECT nullif(sum(e.value ->> '$.runtime'), 0) FROM json_each(w.metadata, '$.episodes') e
             WHERE e.value ->> '$.air_date' <= coalesce(substr(w.metadata_at, 1, 10), date('now')))
        ELSE nullif((a.value ->> '$.duration') * (a.value ->> '$.aired'), 0)
    END,
    CASE
        WHEN w.type = 'movie' THEN NULL
        WHEN json_type(w.metadata, '$.episodes') = 'array' THEN json_array_length(w.metadata, '$.episodes')
        ELSE a.value ->> '$.episodes'
    END,
    CASE
        WHEN w.type = 'movie' THEN NULL
        WHEN json_type(w.metadata, '$.episodes') = 'array' THEN
            (SELECT count(*) FROM json_each(w.metadata, '$.episodes') e
             WHERE e.value ->> '$.air_date' <= coalesce(substr(w.metadata_at, 1, 10), date('now')))
        ELSE a.value ->> '$.aired'
    END
FROM works w
LEFT JOIN works p ON p.id = w.parent_id
LEFT JOIN json_each(p.metadata, '$.anilist_chain.Seasons') a ON a.value ->> '$.id' = w.external_ids ->> '$.anilist'
WHERE w.type = 'movie' OR (w.type = 'show' AND w.parent_id IS NOT NULL);

CREATE TRIGGER works_lengths_insert AFTER INSERT ON works BEGIN
    UPDATE works SET (minutes, episodes, aired_episodes) =
        (SELECT minutes, episodes, aired_episodes FROM v_metadata_lengths WHERE work_id = works.id)
    WHERE id = NEW.id AND (type = 'movie' OR (type = 'show' AND parent_id IS NOT NULL));
    UPDATE works SET (minutes, episodes, aired_episodes) =
        (SELECT sum(c.minutes), iif(count(*) = count(c.episodes), sum(c.episodes)), sum(c.aired_episodes) FROM works c
         WHERE c.parent_id = works.id AND c.deleted_at IS NULL)
    WHERE id = NEW.parent_id;
END;

-- A season's lengths can come from its show's metadata, so a show's
-- change recomputes its seasons, then the show's totals.
CREATE TRIGGER works_lengths_update AFTER UPDATE OF metadata, metadata_at, parent_id, deleted_at, external_ids, type ON works BEGIN
    UPDATE works SET (minutes, episodes, aired_episodes) =
        (SELECT minutes, episodes, aired_episodes FROM v_metadata_lengths WHERE work_id = works.id)
    WHERE (id = NEW.id OR parent_id = NEW.id)
        AND (type = 'movie' OR (type = 'show' AND parent_id IS NOT NULL));
    UPDATE works SET minutes = NULL, episodes = NULL, aired_episodes = NULL
    WHERE id = NEW.id AND NOT (type = 'movie' OR type = 'show');
    UPDATE works SET (minutes, episodes, aired_episodes) =
        (SELECT sum(c.minutes), iif(count(*) = count(c.episodes), sum(c.episodes)), sum(c.aired_episodes) FROM works c
         WHERE c.parent_id = works.id AND c.deleted_at IS NULL)
    WHERE id IN (NEW.id, NEW.parent_id, OLD.parent_id) AND type = 'show' AND parent_id IS NULL;
END;

UPDATE works SET (minutes, episodes, aired_episodes) =
    (SELECT minutes, episodes, aired_episodes FROM v_metadata_lengths WHERE work_id = works.id)
WHERE type = 'movie' OR (type = 'show' AND parent_id IS NOT NULL);
UPDATE works SET (minutes, episodes, aired_episodes) =
    (SELECT sum(c.minutes), iif(count(*) = count(c.episodes), sum(c.episodes)), sum(c.aired_episodes) FROM works c
     WHERE c.parent_id = works.id AND c.deleted_at IS NULL)
WHERE type = 'show' AND parent_id IS NULL;
