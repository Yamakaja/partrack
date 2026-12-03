ALTER TABLE part_collection_items DROP COLUMN checked_by;
DROP INDEX IF EXISTS idx_part_collections_shared;
ALTER TABLE part_collections DROP COLUMN shared;
