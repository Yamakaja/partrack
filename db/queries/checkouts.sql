-- name: ListCheckouts :many
SELECT
    gc.id, gc.performed_at, gc.reason,
    u.display_name AS performed_by_display_name,
    COUNT(gcli.id) AS item_count
FROM general_checkouts gc
JOIN users u ON u.id = gc.performed_by
LEFT JOIN general_checkout_line_items gcli ON gcli.general_checkout_id = gc.id
WHERE gc.team_id = $1
GROUP BY gc.id, u.display_name
ORDER BY gc.performed_at DESC
LIMIT sqlc.arg('limit') OFFSET sqlc.arg('offset');

-- name: CountCheckouts :one
SELECT COUNT(*) FROM general_checkouts WHERE team_id = $1;

-- name: CreateCheckout :one
INSERT INTO general_checkouts (team_id, reason, performed_by)
VALUES ($1, $2, $3)
RETURNING id, team_id, performed_at, reason, performed_by;

-- name: CreateCheckoutLineItem :one
INSERT INTO general_checkout_line_items (general_checkout_id, part_id, quantity)
VALUES ($1, $2, $3)
RETURNING id, general_checkout_id, part_id, quantity;

-- name: GetCheckout :one
SELECT
    gc.id, gc.team_id, gc.performed_at, gc.reason,
    u.display_name AS performed_by_display_name
FROM general_checkouts gc
JOIN users u ON u.id = gc.performed_by
WHERE gc.id = $1 AND gc.team_id = $2;

-- name: GetCheckoutLineItems :many
-- One row per line item, in the order they were recorded. Part identity comes
-- from the catalog; storage is the inventory entry's *current* location (the
-- ledger does not snapshot where stock was taken from).
--
-- The ledger has no line-item reference, so each line is matched to its
-- withdrawal by entry + delta (LIMIT 1 keeps a part listed twice from
-- multiplying rows). The reconciliation a checkout may apply first is a manual
-- adjustment, written in the same transaction: same entry, same author, an
-- adjusted_at equal to performed_at (NOW() is fixed per transaction) and no
-- source reference. reconcile_to is the count the user observed: the entry's
-- balance right after that correction, i.e. today's quantity_on_hand less every
-- ledger movement since (uuidv7 ids order the ledger).
SELECT
    gcli.id,
    gcli.part_id,
    p.mpn AS part_mpn,
    p.manufacturer AS part_manufacturer,
    p.short_description AS part_short_description,
    p.description AS part_description,
    p.lifecycle_status AS part_lifecycle_status,
    p.image_url AS part_image_url,
    gcli.quantity,
    ie.id AS inventory_entry_id,
    sl.id AS storage_location_id,
    sl.label AS storage_location_label,
    wd.id AS stock_adjustment_id,
    rc.id AS reconcile_adjustment_id,
    -- Zero when there was no reconciliation; reconcile_adjustment_id says which.
    COALESCE(rc.delta, 0)::int AS reconcile_delta,
    COALESCE(rc.reconcile_to, 0)::int AS reconcile_to
FROM general_checkout_line_items gcli
JOIN general_checkouts gc ON gc.id = gcli.general_checkout_id
JOIN parts p ON p.id = gcli.part_id
LEFT JOIN inventory_entries ie ON ie.part_id = gcli.part_id AND ie.team_id = gc.team_id
LEFT JOIN storage_locations sl ON sl.id = ie.storage_location_id
LEFT JOIN LATERAL (
    SELECT sa.id
    FROM stock_adjustments sa
    WHERE sa.general_checkout_id = gc.id
      AND sa.inventory_entry_id = ie.id
      AND sa.delta = -gcli.quantity
    ORDER BY sa.id
    LIMIT 1
) wd ON TRUE
LEFT JOIN LATERAL (
    SELECT r.id, r.delta,
           ie.quantity_on_hand - COALESCE((
               SELECT SUM(later.delta)::int
                 FROM stock_adjustments later
                WHERE later.inventory_entry_id = r.inventory_entry_id
                  AND later.id > r.id), 0) AS reconcile_to
    FROM stock_adjustments r
    WHERE r.inventory_entry_id = ie.id
      AND r.adjusted_at = gc.performed_at
      AND r.created_by = gc.performed_by
      AND r.delta > 0
      AND r.general_checkout_id IS NULL
      AND r.order_line_item_id IS NULL
      AND r.build_id IS NULL
    ORDER BY r.id
    LIMIT 1
) rc ON TRUE
WHERE gcli.general_checkout_id = $1 AND gc.team_id = $2
ORDER BY gcli.id;

-- name: GetCheckoutsByIDs :many
-- Batch resolver for checkout object refs (activity subjects, note chips).
SELECT gc.id, gc.performed_at, gc.reason,
       (SELECT COUNT(*) FROM general_checkout_line_items li WHERE li.general_checkout_id = gc.id) AS item_count
FROM general_checkouts gc
WHERE gc.team_id = $1 AND gc.id = ANY(sqlc.arg('ids')::uuid[]);

-- name: CreateCheckoutStockAdjustment :one
WITH adj AS (
    INSERT INTO stock_adjustments (inventory_entry_id, delta, reason, created_by, general_checkout_id)
    VALUES ($1, $2, $3, $4, $5)
    RETURNING id, inventory_entry_id, delta, adjusted_at, reason, created_by, general_checkout_id
), updated AS (
    UPDATE inventory_entries
    SET quantity_on_hand = quantity_on_hand + adj.delta
    FROM adj
    WHERE inventory_entries.id = adj.inventory_entry_id
    RETURNING inventory_entries.quantity_on_hand
)
SELECT adj.id, adj.inventory_entry_id, adj.delta, adj.adjusted_at, adj.reason,
       adj.created_by, adj.general_checkout_id,
       updated.quantity_on_hand AS new_quantity_on_hand
FROM adj
JOIN updated ON TRUE;
