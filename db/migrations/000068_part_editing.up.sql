-- Part editing: protect user edits from enrichment, give aliases a source, and
-- clean up anonymous empty-string identities.

-- Fields a user has edited by hand. SetPartEnriched skips every field named here,
-- so a corrected MPN / description / package is not reverted by the next
-- distributor refresh. One text[] rather than a source column per field: the set
-- of protectable fields is small and grows with the editor, and the enrichment
-- query only ever asks "is this field pinned?". Category keeps its own
-- category_source mechanism (it predates this and is shared with categorisation).
ALTER TABLE parts
    ADD COLUMN user_edited_fields TEXT[] NOT NULL DEFAULT '{}';

-- Alias provenance. Distributor aliases are replaced wholesale on every
-- enrichment; user aliases (added in the editor, or an old MPN kept on rename)
-- survive it. Existing rows all came from enrichment.
ALTER TABLE part_aliases
    ADD COLUMN source TEXT NOT NULL DEFAULT 'distributor'
        CHECK (source IN ('distributor', 'user'));

-- Exact alias lookups (BOM resolution and the scanner fall back to an alias after
-- an exact MPN miss). The existing trigram index serves substring search only.
CREATE INDEX part_aliases_alias_idx ON part_aliases (alias);

-- Order import used to store "" when neither the distributor nor the order line
-- carried an MPN. "" is not an identity: it made those parts match each other in
-- exact-MPN lookups. The unique indexes exclude NULL mpn/manufacturer, so turning
-- "" into NULL can only remove index entries, never create a clash.
UPDATE parts SET mpn = NULL WHERE btrim(mpn) = '';
UPDATE parts SET manufacturer = NULL WHERE btrim(manufacturer) = '';
