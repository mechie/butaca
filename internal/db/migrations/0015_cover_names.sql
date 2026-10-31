-- Covers are looked up by file name (is the viewer allowed this one?), and
-- each work has its own file.
CREATE UNIQUE INDEX works_cover ON works(cover_path) WHERE cover_path IS NOT NULL;
