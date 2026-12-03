-- lifecycle_status is no longer a protectable field: it follows the distributor
-- even after a manual edit. Drop any pin a part editor recorded for it.
UPDATE parts
SET user_edited_fields = array_remove(user_edited_fields, 'lifecycle_status')
WHERE 'lifecycle_status' = ANY(user_edited_fields);

-- An archived list is private: archiving a shared list now unshares it.
UPDATE part_collections SET shared = FALSE WHERE archived AND shared;
