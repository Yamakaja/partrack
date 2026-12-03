-- Per-user organisation of lists: each user's own pin and "last used" time
-- for any list they can see (their own or one shared with the team). One row
-- per (user, list), written only when the user pins or uses the list — absent
-- means "never opened, not pinned". This is the reader's state, not the list's:
-- it never leaks to other users and is not part of the list's visibility.
--
-- Visibility stays with part_collections: a row for a list that later stops
-- being visible (unshared, or moved out of reach) is simply filtered out by the
-- list queries' (owner OR shared) predicate; deleting the list or the user
-- cascades it away.
CREATE TABLE part_collection_user_state (
    user_id        UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    collection_id  UUID NOT NULL REFERENCES part_collections(id) ON DELETE CASCADE,
    -- Last time this user activated or worked the list (panel switch, link,
    -- phone open, item/tick writes). Throttled to one write a minute.
    last_opened_at TIMESTAMPTZ,
    -- Non-null = pinned ("starred"); the timestamp orders pins if ever needed.
    pinned_at      TIMESTAMPTZ,
    PRIMARY KEY (user_id, collection_id)
);

-- Cascade path for list deletes (the PK leads with user_id).
CREATE INDEX idx_part_collection_user_state_collection
    ON part_collection_user_state (collection_id);
