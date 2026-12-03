-- Part alias queries.
--
-- Aliases carry a source: 'distributor' aliases are replaced wholesale on every
-- enrichment, 'user' aliases (added in the part editor, or an old MPN kept on
-- rename) survive it.

-- name: InsertPartAlias :exec
-- Distributor alias from enrichment. A same-named user alias already present is
-- left as it is (and keeps its user source).
INSERT INTO part_aliases (part_id, alias, source) VALUES ($1, $2, 'distributor') ON CONFLICT DO NOTHING;

-- name: InsertUserPartAlias :exec
-- User alias. Claims an existing distributor alias of the same text, so the user's
-- intent survives the next enrichment.
INSERT INTO part_aliases (part_id, alias, source) VALUES ($1, $2, 'user')
ON CONFLICT (part_id, alias) DO UPDATE SET source = 'user';

-- name: GetPartAliases :many
SELECT alias, source FROM part_aliases WHERE part_id = $1 ORDER BY alias;

-- name: DeleteDistributorPartAliases :exec
-- Enrichment refresh: only the distributor's own aliases are replaced.
DELETE FROM part_aliases WHERE part_id = $1 AND source = 'distributor';

-- name: DeleteUserPartAlias :exec
DELETE FROM part_aliases WHERE part_id = $1 AND alias = $2 AND source = 'user';
