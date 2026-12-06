-- A person's photo: a file in the covers folder (internal/covers,
-- SavePhoto), shown in place of their initial. NULL: none.
ALTER TABLE people ADD COLUMN photo_path TEXT;
