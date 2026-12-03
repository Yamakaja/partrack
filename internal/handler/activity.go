package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/Yamakaja/partrack/internal/activity"
	dbgen "github.com/Yamakaja/partrack/internal/db/gen"
	"github.com/Yamakaja/partrack/internal/middleware"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// ListActivity handles GET /api/v1/teams/{teamId}/activity-log.
// Default scope returns the caller's own activity. ?scope=team returns the
// team-wide feed (feed='team' rows), gated to purchaser+. Cursor-paginated.
func (h *Handler) ListActivity(w http.ResponseWriter, r *http.Request) {
	var teamID pgtype.UUID
	if err := teamID.Scan(chi.URLParam(r, "teamId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid team id", "BAD_REQUEST")
		return
	}

	user := middleware.UserFromContext(r.Context())
	if user == nil {
		writeError(w, http.StatusUnauthorized, "not authenticated", "UNAUTHORIZED")
		return
	}
	var userID pgtype.UUID
	if err := userID.Scan(user.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	// Team-wide feed is gated to purchaser+. Instance admins bypass the team-role
	// check (consistent with requireTeamMembership in authz.go).
	scopeTeam := r.URL.Query().Get("scope") == "team"
	if scopeTeam && !user.IsAdmin {
		membership, err := h.checkTeamMembership(r.Context(), teamID, userID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
		if membership == nil || !roleAtLeast(membership.Role, "purchaser") {
			writeError(w, http.StatusForbidden, "purchaser role required for team activity", "FORBIDDEN")
			return
		}
	}

	var actions []string
	if raw := r.URL.Query().Get("action"); raw != "" {
		for _, s := range strings.Split(raw, ",") {
			if t := strings.TrimSpace(s); t != "" {
				actions = append(actions, t)
			}
		}
	}

	limit := int32(50)
	if s := r.URL.Query().Get("limit"); s != "" {
		var v int32
		if _, err := fmt.Sscanf(s, "%d", &v); err == nil && v > 0 {
			limit = min(v, 100)
		}
	}

	var cursorTime pgtype.Timestamptz
	var cursorID pgtype.UUID
	if ct := r.URL.Query().Get("cursor_time"); ct != "" {
		t, err := time.Parse(time.RFC3339Nano, ct)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid cursor_time", "BAD_REQUEST")
			return
		}
		cursorTime.Scan(t) //nolint:errcheck
		if ci := r.URL.Query().Get("cursor_id"); ci != "" {
			cursorID.Scan(ci) //nolint:errcheck
		}
	}

	rows, err := h.Queries.ListActivity(r.Context(), dbgen.ListActivityParams{
		TeamID:      teamID,
		ScopeTeam:   scopeTeam,
		ActorUserID: userID,
		Actions:     actions,
		CursorTime:  cursorTime,
		CursorID:    cursorID,
		Limit:       limit + 1, // fetch one extra to detect a next page
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	type activityItem struct {
		ID                      string           `json:"id"`
		Action                  string           `json:"action"`
		Feed                    string           `json:"feed"`
		Source                  string           `json:"source"`
		ActorLabel              *string          `json:"actor_label"`
		Subject                 *activitySubject `json:"subject"`
		Summary                 *string          `json:"summary"`
		Payload                 json.RawMessage  `json:"payload,omitempty"`
		CreatedAt               string           `json:"created_at"`
		PartManufacturer        *string          `json:"part_manufacturer"`
		PartImageURL            *string          `json:"part_image_url"`
		InventoryEntryID        *string          `json:"inventory_entry_id"`
		InventoryQuantityOnHand *int32           `json:"inventory_quantity_on_hand"`
	}

	hasMore := len(rows) > int(limit)
	if hasMore {
		rows = rows[:limit]
	}

	items := make([]activityItem, len(rows))
	for i, row := range rows {
		item := activityItem{
			ID:               row.ID.String(),
			Action:           row.Action,
			Feed:             row.Feed,
			Source:           row.Source,
			ActorLabel:       row.ActorLabel,
			Summary:          row.Summary,
			Payload:          row.Payload,
			CreatedAt:        row.CreatedAt.Time.UTC().Format(time.RFC3339Nano),
			PartManufacturer: row.PartManufacturer,
			PartImageURL:     row.PartImageUrl,
		}
		item.Subject = buildActivitySubject(row.SubjectType, row.SubjectID, row.SubjectLabel,
			row.Payload, row.SubjectRevisionProjectID)
		if row.InventoryEntryID.Valid {
			s := row.InventoryEntryID.String()
			item.InventoryEntryID = &s
			item.InventoryQuantityOnHand = row.InventoryQuantityOnHand
		}
		items[i] = item
	}

	var nextCursorTime, nextCursorID *string
	if hasMore && len(rows) > 0 {
		last := rows[len(rows)-1]
		t := last.CreatedAt.Time.UTC().Format(time.RFC3339Nano)
		id := last.ID.String()
		nextCursorTime = &t
		nextCursorID = &id
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"items":            items,
		"next_cursor_time": nextCursorTime,
		"next_cursor_id":   nextCursorID,
	})
}

// activitySubject is an activity row's primary entity as the feed renders it.
// Parent is the context some kinds need to be routed at all — a revision's page
// nests under its project — and is omitted for kinds that stand alone.
type activitySubject struct {
	Type   string             `json:"type"`
	ID     string             `json:"id"`
	Label  string             `json:"label"`
	Parent *activitySubjectID `json:"parent,omitempty"`
}

type activitySubjectID struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Label string `json:"label,omitempty"`
}

// activityParentKind maps a subject kind to the kind of the parent its route
// nests under — the kinds whose parent the read path recovers by join.
var activityParentKind = map[string]string{
	"revision": "project",
}

// buildActivitySubject assembles a row's subject, or nil when it has none.
//
// The parent recorded with the row (payload.subject_parent) wins: it is the
// snapshot taken at write time. Rows written before the recorder kept it fall
// back to joinedParentID — the parent looked up at read time — so they link
// without a backfill.
func buildActivitySubject(subjectType *string, subjectID pgtype.UUID, label *string, payload []byte, joinedParentID pgtype.UUID) *activitySubject {
	if !subjectID.Valid || subjectType == nil {
		return nil
	}
	out := &activitySubject{Type: *subjectType, ID: subjectID.String(), Label: derefStr(label)}
	if len(payload) > 0 {
		var p map[string]json.RawMessage
		if json.Unmarshal(payload, &p) == nil {
			var parent activity.Ref
			if raw, ok := p[activity.PayloadSubjectParent]; ok &&
				json.Unmarshal(raw, &parent) == nil && parent.Type != "" && parent.ID != "" {
				out.Parent = &activitySubjectID{Type: parent.Type, ID: parent.ID, Label: parent.Label}
				return out
			}
		}
	}
	if kind, ok := activityParentKind[out.Type]; ok && joinedParentID.Valid {
		out.Parent = &activitySubjectID{Type: kind, ID: joinedParentID.String()}
	}
	return out
}
