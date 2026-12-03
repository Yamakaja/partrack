-- Indexes behind the part detail page's "Usage" panel
-- (GET /teams/{teamId}/parts/{partId}/usage), which looks a part up from every
-- table that can reference it. The other lookups it makes are already covered:
-- bom_line_items(resolved_part_id), bom_line_item_substitutes(part_id),
-- distributor_listings(part_id) → order_line_items(listing_id),
-- build_part_allocations(part_id), inventory_entries(team_id, part_id) →
-- stock_adjustments(inventory_entry_id), and the cart / list unique keys that
-- lead with the owning cart or collection. These two were plain sequential
-- scans.
CREATE INDEX IF NOT EXISTS idx_general_checkout_line_items_part_id
    ON general_checkout_line_items (part_id);

CREATE INDEX IF NOT EXISTS idx_build_substitute_selections_selected_part_id
    ON build_substitute_selections (selected_part_id);
