-- Part usage: every place one team uses one part, for the part detail page's
-- "Usage" panel (GET /teams/{teamId}/parts/{partId}/usage). Each query is
-- anchored to @team_id; a part is global, but its usages are team data.

-- name: ListPartBOMUsages :many
-- Every BOM line in the team's projects that names the part, either as the
-- line's resolved (primary) part or as one of its approved substitutes. A
-- substitute's rank is its 1-based position in the line's priority order
-- (priorities may have gaps after removals, so they are re-ranked here).
-- superseded = the project has an active revision and this is not it; a
-- project with no active revision supersedes nothing.
WITH uses AS (
    SELECT li.id AS line_item_id, 'primary'::text AS role, NULL::bigint AS substitute_rank
    FROM bom_line_items li
    WHERE li.resolved_part_id = @part_id
    UNION ALL
    SELECT ranked.bom_line_item_id, 'substitute'::text, ranked.rank
    FROM (
        SELECT s.bom_line_item_id, s.part_id,
               ROW_NUMBER() OVER (PARTITION BY s.bom_line_item_id ORDER BY s.priority, s.part_id) AS rank
        FROM bom_line_item_substitutes s
        WHERE s.bom_line_item_id IN (
            SELECT bom_line_item_id FROM bom_line_item_substitutes WHERE part_id = @part_id
        )
    ) ranked
    WHERE ranked.part_id = @part_id
)
SELECT
    u.role::text AS role,
    COALESCE(u.substitute_rank, 0)::int AS substitute_rank, -- 0 on a primary use
    li.id AS line_item_id,
    li.reference_designators,
    li.quantity,
    li.ignored,
    br.id AS revision_id,
    br.label AS revision_label,
    pr.id AS project_id,
    pr.name AS project_name,
    pr.status::text AS project_status,
    (pr.active_bom_revision_id IS NOT NULL AND pr.active_bom_revision_id = br.id)::boolean AS is_active_revision,
    (pr.active_bom_revision_id IS NOT NULL AND pr.active_bom_revision_id <> br.id)::boolean AS superseded,
    pp.id AS primary_part_id,
    pp.mpn AS primary_part_mpn,
    COALESCE(pp.short_description, pp.description) AS primary_part_description
FROM uses u
JOIN bom_line_items li ON li.id = u.line_item_id
JOIN bom_revisions br ON br.id = li.bom_revision_id
JOIN projects pr ON pr.id = br.project_id
LEFT JOIN parts pp ON u.role = 'substitute' AND pp.id = li.resolved_part_id
WHERE pr.team_id = @team_id
ORDER BY superseded, pr.name, pr.id, br.imported_at DESC, u.role, li.reference_designators;

-- name: ListPartOrderUsages :many
-- Every order line for any of the part's distributor listings, in every status
-- (drafts and cancellations included). placed_at is when the distributor order
-- reference was linked — the moment the order became real; null before that.
SELECT
    o.id AS order_id,
    o.status::text AS status,
    o.created_at,
    o.external_ref_linked_at AS placed_at,
    o.purchase_order_number,
    o.external_reference,
    d.name AS distributor_name,
    dl.sku,
    dl.packaging_type,
    oli.quantity_ordered,
    oli.quantity_received,
    oli.unit_price_snapshot
FROM order_line_items oli
JOIN distributor_listings dl ON dl.id = oli.listing_id
JOIN orders o ON o.id = oli.order_id
JOIN distributors d ON d.id = dl.distributor_id
WHERE dl.part_id = @part_id
  AND o.team_id = @team_id
ORDER BY o.created_at DESC, o.id DESC;

-- name: ListPartBuildUsages :many
-- Every build of the team that touches the part: a reservation against it, a
-- substitute selection that picked it in place of a line's primary part, or
-- stock it consumed (stock_adjustments.build_id on the team's inventory entry
-- for the part — the ledger, so it covers assembled builds whose reservations
-- are spent). consumed is the net quantity taken (positive).
WITH alloc AS (
    SELECT bpa.build_id,
           SUM(bpa.quantity_needed)::int AS quantity_needed,
           SUM(bpa.quantity_reserved)::int AS quantity_reserved
    FROM build_part_allocations bpa
    JOIN builds b ON b.id = bpa.build_id
    WHERE bpa.part_id = @part_id AND b.team_id = @team_id
    GROUP BY bpa.build_id
),
subs AS (
    SELECT bss.build_id, COUNT(*)::int AS lines
    FROM build_substitute_selections bss
    JOIN builds b ON b.id = bss.build_id
    WHERE bss.selected_part_id = @part_id AND b.team_id = @team_id
    GROUP BY bss.build_id
),
consumed AS (
    SELECT sa.build_id, (-SUM(sa.delta))::int AS quantity_consumed
    FROM stock_adjustments sa
    JOIN inventory_entries ie ON ie.id = sa.inventory_entry_id
    WHERE ie.part_id = @part_id AND ie.team_id = @team_id AND sa.build_id IS NOT NULL
    GROUP BY sa.build_id
),
ids AS (
    SELECT build_id FROM alloc
    UNION SELECT build_id FROM subs
    UNION SELECT build_id FROM consumed
)
SELECT
    b.id AS build_id,
    b.status,
    b.quantity,
    b.assembled_quantity,
    b.created_at,
    b.assembled_at,
    pr.id AS project_id,
    pr.name AS project_name,
    br.id AS revision_id,
    br.label AS revision_label,
    COALESCE(alloc.quantity_needed, 0)::int AS quantity_needed,
    COALESCE(alloc.quantity_reserved, 0)::int AS quantity_reserved,
    COALESCE(consumed.quantity_consumed, 0)::int AS quantity_consumed,
    (subs.build_id IS NOT NULL)::boolean AS as_substitute
FROM ids
JOIN builds b ON b.id = ids.build_id
JOIN projects pr ON pr.id = b.project_id
JOIN bom_revisions br ON br.id = b.bom_revision_id
LEFT JOIN alloc ON alloc.build_id = b.id
LEFT JOIN subs ON subs.build_id = b.id
LEFT JOIN consumed ON consumed.build_id = b.id
WHERE b.team_id = @team_id
ORDER BY b.created_at DESC, b.id DESC;

-- name: ListPartCheckoutUsages :many
-- Ad-hoc withdrawals of the part, newest first. A checkout lists each part once,
-- but the quantity is summed so that holds even if it ever stops being true.
SELECT
    gc.id AS checkout_id,
    gc.performed_at,
    gc.reason,
    u.display_name AS performed_by_display_name,
    SUM(gcli.quantity)::int AS quantity
FROM general_checkout_line_items gcli
JOIN general_checkouts gc ON gc.id = gcli.general_checkout_id
JOIN users u ON u.id = gc.performed_by
WHERE gcli.part_id = @part_id
  AND gc.team_id = @team_id
GROUP BY gc.id, u.display_name
ORDER BY gc.performed_at DESC, gc.id DESC;

-- name: ListPartCartUsages :many
-- The part's lines in the team's cart (one per source: shortfall, maintenance,
-- manual), with the listing each is pinned to, if any.
SELECT
    cli.id AS cart_line_item_id,
    cli.quantity,
    cli.source::text AS source,
    cli.listing_id,
    dl.sku AS listing_sku,
    dl.packaging_type AS listing_packaging_type,
    d.name AS listing_distributor_name
FROM cart_line_items cli
JOIN shopping_carts sc ON sc.id = cli.shopping_cart_id
LEFT JOIN distributor_listings dl ON dl.id = cli.listing_id
LEFT JOIN distributors d ON d.id = dl.distributor_id
WHERE cli.part_id = @part_id
  AND sc.team_id = @team_id
ORDER BY cli.source, cli.id;

-- name: ListPartListUsages :many
-- The team's lists that contain the part and that the caller can see: their
-- own, plus lists shared with the team (same rule as the collections queries).
-- Archived shared lists stay hidden from non-owners, as on the Lists page.
SELECT
    pc.id AS collection_id,
    pc.name,
    pc.archived,
    pc.shared,
    (pc.user_id = @user_id)::boolean AS is_owner,
    u.display_name AS owner_name,
    pci.quantity,
    pci.checked_at
FROM part_collection_items pci
JOIN part_collections pc ON pc.id = pci.collection_id
JOIN users u ON u.id = pc.user_id
WHERE pci.part_id = @part_id
  AND pc.team_id = @team_id
  AND (pc.user_id = @user_id OR (pc.shared AND NOT pc.archived))
ORDER BY (pc.user_id = @user_id) DESC, pc.archived, pc.updated_at DESC, pc.id;
