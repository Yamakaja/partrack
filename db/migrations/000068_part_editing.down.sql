DROP INDEX IF EXISTS part_aliases_alias_idx;
ALTER TABLE part_aliases DROP COLUMN IF EXISTS source;
ALTER TABLE parts DROP COLUMN IF EXISTS user_edited_fields;
