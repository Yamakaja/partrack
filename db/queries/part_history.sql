-- Part edit history: the part-edit activity rows for one part, across every team.
-- Global parts are shared, so an edit made from one team is visible on the part
-- page to all teams. Only part-edit actions are exposed here — nothing else a
-- team logs leaks through this query.

-- name: ListPartEditHistory :many
SELECT al.id, al.team_id, t.name AS team_name, al.actor_label, al.source,
       al.action, al.summary, al.payload, al.created_at
FROM activity_log al
LEFT JOIN teams t ON t.id = al.team_id
WHERE al.subject_type = 'part'
  AND al.subject_id = sqlc.arg('part_id')
  AND al.action = ANY(sqlc.arg('actions')::text[])
ORDER BY al.created_at DESC, al.id DESC
LIMIT sqlc.arg('limit');
