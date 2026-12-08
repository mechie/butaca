-- An AniList season without an English title was stored as
-- "Season N: <romaji>", in English whatever the viewer's language. It is
-- now its own title (the romaji), the number being the season's
-- sort_index; one with no title at all is "Season N", which pages show
-- translated. Walks store the new form; this brings the rest in step.
UPDATE works SET title = CASE
        WHEN trim(substr(title, instr(title, ': ') + 2)) = '' THEN substr(title, 1, instr(title, ':') - 1)
        ELSE substr(title, instr(title, ': ') + 2)
    END
WHERE parent_id IS NOT NULL AND type = 'show'
    AND external_ids ->> '$.anilist' IS NOT NULL
    AND title GLOB 'Season [0-9]*: *';
