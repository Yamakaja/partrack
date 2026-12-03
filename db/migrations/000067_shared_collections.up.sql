-- Team-shared lists. A list stays owned by its creator, but a single "share
-- with team" switch makes it visible to every member of its team: any member
-- may then tick rows and edit items, while rename / archive / delete / unshare
-- stay with the owner (global admins act as owner on shared lists). Private
-- lists are untouched — still visible to the owner only. See doc/datamodel.md.
ALTER TABLE part_collections ADD COLUMN shared BOOLEAN NOT NULL DEFAULT FALSE;

-- The teammates' half of the lists page: shared lists in a team, recent first.
CREATE INDEX idx_part_collections_shared
    ON part_collections (team_id, archived, updated_at DESC)
    WHERE shared;

-- Who ticked the row. Once a list is shared, "checked" alone no longer says
-- whether *you* dealt with the row or a teammate did. NULL whenever checked_at
-- is NULL; also NULL for rows ticked before this migration and when the user
-- is deleted (the tick outlives its author).
ALTER TABLE part_collection_items
    ADD COLUMN checked_by UUID REFERENCES users(id) ON DELETE SET NULL;
