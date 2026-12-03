-- Part collections ("Lists"): bags of parts owned by one user within a team,
-- optionally shared with the whole team. Every query that addresses a
-- collection carries the visibility rule — team_id plus (owner OR shared) — so
-- another user's private list fails at the data layer (ErrNoRows -> 404), never
-- in handler logic. Owner-only verbs (rename / archive / share / delete)
-- narrow that further to (owner OR shared-and-admin) in the same WHERE.

-- name: CreatePartCollection :one
INSERT INTO part_collections (user_id, team_id, name, shared)
VALUES ($1, $2, $3, $4)
RETURNING *;

-- Every list the user can see in the team: their own (private or shared) plus
-- teammates' shared lists. The client splits "My lists" from "Shared with
-- team" on user_id. The acting user's own pin / last-use state rides along
-- (LEFT JOIN on *their* row only — never another user's), and orders the
-- result: pinned first, then most recently used by this user, then most
-- recently changed by anyone. A state row for a list the user can no longer
-- see is filtered out with the list by the visibility predicate.
-- name: ListPartCollections :many
SELECT pc.id, pc.user_id, pc.name, pc.archived, pc.shared, pc.collect_capture_qty,
       pc.created_at, pc.updated_at,
       u.display_name                                            AS owner_name,
       (s.pinned_at IS NOT NULL)::bool                           AS pinned,
       s.last_opened_at,
       COUNT(pci.id)::int                                        AS item_count,
       COALESCE(SUM(pci.quantity), 0)::bigint                    AS total_quantity,
       COUNT(pci.id) FILTER (WHERE pci.quantity IS NULL)::int    AS unquantified_count,
       COUNT(pci.id) FILTER (WHERE pci.checked_at IS NOT NULL)::int AS checked_count
FROM part_collections pc
JOIN users u ON u.id = pc.user_id
LEFT JOIN part_collection_user_state s
       ON s.collection_id = pc.id AND s.user_id = sqlc.arg('user_id')
LEFT JOIN part_collection_items pci ON pci.collection_id = pc.id
WHERE pc.team_id = sqlc.arg('team_id')
  AND (pc.user_id = sqlc.arg('user_id') OR pc.shared)
  AND (sqlc.arg('include_archived')::bool OR pc.archived = FALSE)
GROUP BY pc.id, u.display_name, s.pinned_at, s.last_opened_at
ORDER BY (s.pinned_at IS NOT NULL) DESC, s.last_opened_at DESC NULLS LAST, pc.updated_at DESC, pc.id;

-- Load one list iff the user may see it: their own, or a shared one in the team.
-- Carries the acting user's own pin / last-use state, like the listing.
-- name: GetPartCollection :one
SELECT pc.id, pc.user_id, pc.team_id, pc.name, pc.archived, pc.shared,
       pc.collect_capture_qty, pc.created_at, pc.updated_at,
       u.display_name AS owner_name,
       (s.pinned_at IS NOT NULL)::bool AS pinned,
       s.last_opened_at
FROM part_collections pc
JOIN users u ON u.id = pc.user_id
LEFT JOIN part_collection_user_state s
       ON s.collection_id = pc.id AND s.user_id = sqlc.arg('user_id')
WHERE pc.id = sqlc.arg('id')
  AND pc.team_id = sqlc.arg('team_id')
  AND (pc.user_id = sqlc.arg('user_id') OR pc.shared);

-- The owner's verbs: rename, archive, share/unshare (and the capture toggle
-- alongside them). A global admin may manage a *shared* list it does not own;
-- nobody but the owner ever reaches a private one.
-- An archived list is always private: archiving a shared list unshares it in the
-- same write, and un-archiving leaves it private.
-- name: UpdatePartCollection :one
UPDATE part_collections
SET name                = COALESCE(sqlc.narg('name'), name),
    archived            = COALESCE(sqlc.narg('archived'), archived),
    shared              = CASE WHEN COALESCE(sqlc.narg('archived'), archived) THEN FALSE
                               ELSE COALESCE(sqlc.narg('shared'), shared) END,
    collect_capture_qty = COALESCE(sqlc.narg('collect_capture_qty'), collect_capture_qty),
    updated_at          = now()
WHERE id = sqlc.arg('id')
  AND team_id = sqlc.arg('team_id')
  AND (user_id = sqlc.arg('actor_id') OR (shared AND sqlc.arg('as_admin')::bool))
RETURNING *;

-- Scanner Collect's quantity-capture toggle is a working preference of the
-- list, not an owner verb: anyone who may add items may set it.
-- name: SetPartCollectionCaptureQty :one
UPDATE part_collections
SET collect_capture_qty = sqlc.arg('collect_capture_qty'),
    updated_at          = now()
WHERE id = sqlc.arg('id')
  AND team_id = sqlc.arg('team_id')
  AND (user_id = sqlc.arg('actor_id') OR shared)
RETURNING *;

-- name: DeletePartCollection :execrows
DELETE FROM part_collections
WHERE id = sqlc.arg('id')
  AND team_id = sqlc.arg('team_id')
  AND (user_id = sqlc.arg('actor_id') OR (shared AND sqlc.arg('as_admin')::bool));

-- Every item / tick write ends here: bump the list's updated_at (for
-- everyone) and record that the acting user worked the list (for them only).
-- The use stamp is throttled to one write a minute per user and list, so a
-- scanning session does not rewrite the row on every bag; explicit opens
-- (MarkPartCollectionOpened) are not throttled.
-- name: TouchPartCollection :exec
WITH touched AS (
    UPDATE part_collections SET updated_at = now()
    WHERE part_collections.id = sqlc.arg('id')
    RETURNING part_collections.id
)
INSERT INTO part_collection_user_state (user_id, collection_id, last_opened_at)
SELECT sqlc.arg('actor_id')::uuid, touched.id, now() FROM touched
ON CONFLICT (user_id, collection_id) DO UPDATE
SET last_opened_at = now()
WHERE part_collection_user_state.last_opened_at IS NULL
   OR part_collection_user_state.last_opened_at < now() - interval '1 minute';

-- The user activated the list: switched to it in the panel, followed a link
-- to it, opened it on the phone, or created it. Per-user; the caller has
-- already checked the list is visible to them.
-- name: MarkPartCollectionOpened :one
INSERT INTO part_collection_user_state (user_id, collection_id, last_opened_at)
VALUES (sqlc.arg('user_id'), sqlc.arg('collection_id'), now())
ON CONFLICT (user_id, collection_id) DO UPDATE
SET last_opened_at = now()
RETURNING last_opened_at;

-- Pin ("star") or unpin a list for one user. Re-pinning keeps the original
-- pin time. The caller has already checked the list is visible to them.
-- name: SetPartCollectionPinned :exec
INSERT INTO part_collection_user_state (user_id, collection_id, pinned_at)
VALUES (sqlc.arg('user_id'), sqlc.arg('collection_id'),
        CASE WHEN sqlc.arg('pinned')::bool THEN now() END)
ON CONFLICT (user_id, collection_id) DO UPDATE
SET pinned_at = CASE WHEN sqlc.arg('pinned')::bool
                     THEN COALESCE(part_collection_user_state.pinned_at, now())
                     ELSE NULL END;

-- Add = upsert with the collection merge rule: an incoming quantity sums onto
-- the existing one (NULL existing counts as 0); a bare add (NULL quantity)
-- leaves the existing quantity untouched. An incoming note replaces the note.
-- name: UpsertPartCollectionItem :one
INSERT INTO part_collection_items (collection_id, part_id, quantity, note)
VALUES ($1, $2, sqlc.narg('quantity'), sqlc.narg('note'))
ON CONFLICT (collection_id, part_id) DO UPDATE
SET quantity = CASE
        WHEN EXCLUDED.quantity IS NULL THEN part_collection_items.quantity
        ELSE COALESCE(part_collection_items.quantity, 0) + EXCLUDED.quantity
    END,
    note = COALESCE(EXCLUDED.note, part_collection_items.note)
RETURNING id, collection_id, part_id, quantity, note, checked_at, checked_by;

-- Set-style item edit: explicit flags so quantity/note can be cleared to NULL
-- (a COALESCE-narg update could never write NULL back).
-- name: UpdatePartCollectionItem :one
UPDATE part_collection_items
SET quantity   = CASE WHEN sqlc.arg('set_quantity')::bool THEN sqlc.narg('quantity') ELSE quantity END,
    note       = CASE WHEN sqlc.arg('set_note')::bool THEN sqlc.narg('note') ELSE note END,
    -- Checking an already-checked row keeps the original timestamp and
    -- author, so a redundant write never reorders "most recently checked" nor
    -- steals a teammate's tick. (SET expressions see the pre-update row.)
    checked_at = CASE
        WHEN NOT sqlc.arg('set_checked')::bool THEN checked_at
        WHEN sqlc.arg('checked')::bool         THEN COALESCE(checked_at, now())
        ELSE NULL
    END,
    checked_by = CASE
        WHEN NOT sqlc.arg('set_checked')::bool THEN checked_by
        WHEN sqlc.arg('checked')::bool         THEN (CASE WHEN checked_at IS NULL THEN sqlc.narg('actor_id')::uuid ELSE checked_by END)
        ELSE NULL
    END
WHERE id = $1 AND collection_id = $2
RETURNING id, collection_id, part_id, quantity, note, checked_at, checked_by;

-- name: DeletePartCollectionItem :execrows
DELETE FROM part_collection_items
WHERE id = $1 AND collection_id = $2;

-- Empty the list in one statement (the "Clear items" verb); the collection row survives.
-- name: ClearPartCollectionItems :execrows
DELETE FROM part_collection_items
WHERE collection_id = $1;

-- Scoped delete: the "Delete selected" verb. Ids outside the collection are
-- silently ignored (the collection_id predicate is the authorization).
-- name: DeletePartCollectionItemsByIDs :execrows
DELETE FROM part_collection_items
WHERE collection_id = $1 AND id = ANY(sqlc.arg('item_ids')::uuid[]);

-- The selection ops behind the header checkbox and its menu. 'all'/'none'/
-- 'invert' sweep the whole collection; 'set' writes @checked to @item_ids only
-- (row toggles and shift-click ranges). Checking preserves an existing
-- checked_at (and checked_by) for the same reason UpdatePartCollectionItem does.
-- name: SetPartCollectionItemsChecked :execrows
UPDATE part_collection_items
SET checked_at = CASE
        WHEN sqlc.arg('op')::text = 'none'                              THEN NULL
        WHEN sqlc.arg('op')::text = 'invert'                            THEN (CASE WHEN checked_at IS NULL THEN now() ELSE NULL END)
        WHEN sqlc.arg('op')::text = 'set' AND NOT sqlc.arg('checked')::bool THEN NULL
        ELSE COALESCE(checked_at, now())
    END,
    checked_by = CASE
        WHEN sqlc.arg('op')::text = 'none'                              THEN NULL
        WHEN sqlc.arg('op')::text = 'invert'                            THEN (CASE WHEN checked_at IS NULL THEN sqlc.narg('actor_id')::uuid ELSE NULL END)
        WHEN sqlc.arg('op')::text = 'set' AND NOT sqlc.arg('checked')::bool THEN NULL
        ELSE (CASE WHEN checked_at IS NULL THEN sqlc.narg('actor_id')::uuid ELSE checked_by END)
    END
WHERE collection_id = sqlc.arg('collection_id')
  AND (sqlc.arg('op')::text <> 'set' OR id = ANY(sqlc.arg('item_ids')::uuid[]));

-- Phone list view: rows with team stock + storage location — the "where do
-- these parts live?" lens. The phone resolves location labels from its cached
-- storage tree, so ids + coordinates suffice.
-- name: ListPartCollectionItemsWithStock :many
SELECT pci.id, pci.part_id, pci.quantity, pci.note, pci.checked_at,
       pci.checked_by, cu.display_name AS checked_by_name,
       p.mpn, COALESCE(p.short_description, p.description, '') AS part_description,
       ie.quantity_on_hand, ie.storage_location_id, ie.storage_coordinate
FROM part_collection_items pci
JOIN parts p ON p.id = pci.part_id
LEFT JOIN users cu ON cu.id = pci.checked_by
LEFT JOIN inventory_entries ie
       ON ie.part_id = pci.part_id AND ie.team_id = sqlc.arg('team_id')
WHERE pci.collection_id = sqlc.arg('collection_id')
ORDER BY pci.id;

-- Running tally for one collection (scan Collect responses + summaries).
-- name: GetPartCollectionTally :one
SELECT COUNT(pci.id)::int                                     AS item_count,
       COALESCE(SUM(pci.quantity), 0)::bigint                 AS total_quantity,
       COUNT(pci.id) FILTER (WHERE pci.quantity IS NULL)::int AS unquantified_count,
       COUNT(pci.id) FILTER (WHERE pci.checked_at IS NOT NULL)::int AS checked_count
FROM part_collection_items pci
WHERE pci.collection_id = $1;

-- Panel rows: the PartCell render contract (mpn, manufacturer, description,
-- lifecycle) joined in; everything richer comes from the part hover card's
-- lazy fetch. uuidv7 PK order = insertion order.
-- name: ListPartCollectionItems :many
SELECT pci.id, pci.part_id, pci.quantity, pci.note, pci.checked_at,
       pci.checked_by, cu.display_name AS checked_by_name,
       p.mpn, p.manufacturer, p.lifecycle_status, p.image_url,
       COALESCE(p.short_description, p.description, '') AS part_description,
       ie.quantity_on_hand
FROM part_collection_items pci
JOIN parts p ON p.id = pci.part_id
LEFT JOIN users cu ON cu.id = pci.checked_by
LEFT JOIN inventory_entries ie
       ON ie.part_id = pci.part_id AND ie.team_id = sqlc.arg('team_id')
WHERE pci.collection_id = sqlc.arg('collection_id')
ORDER BY pci.id;

-- Pick mode's tick, conditional in SQL: it only writes a row that is still
-- unchecked. Two phones scanning duplicate bags at the same moment both race
-- here; the row lock serialises them and the loser re-evaluates the WHERE,
-- finds the row ticked, and gets no row back — so exactly one scan reports
-- `checked` and the other `already_checked`. (A read-then-write would have let
-- both report `checked`.)
-- name: TickPartCollectionItemByPart :one
UPDATE part_collection_items
SET checked_at = now(),
    checked_by = sqlc.narg('actor_id')::uuid
WHERE collection_id = sqlc.arg('collection_id')
  AND part_id = sqlc.arg('part_id')
  AND checked_at IS NULL
RETURNING id, collection_id, part_id, quantity, note, checked_at, checked_by;

-- Pick's fallback after a tick wrote nothing: is the part on the list at all
-- (already_checked, and by whom) or not (not_on_list)? The uniqueness of
-- (collection_id, part_id) makes this the row the scan would have ticked.
-- name: GetPartCollectionItemByPart :one
SELECT pci.id, pci.collection_id, pci.part_id, pci.quantity, pci.note,
       pci.checked_at, pci.checked_by, cu.display_name AS checked_by_name
FROM part_collection_items pci
LEFT JOIN users cu ON cu.id = pci.checked_by
WHERE pci.collection_id = $1 AND pci.part_id = $2;
