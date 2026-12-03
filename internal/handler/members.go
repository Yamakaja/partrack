package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	dbgen "github.com/Yamakaja/partrack/internal/db/gen"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// validRoles is the set of accepted role strings.
var validRoles = map[string]bool{
	"viewer": true, "member": true, "purchaser": true, "admin": true,
}

// ListMembers handles GET /api/v1/teams/{teamId}/members
func (h *Handler) ListMembers(w http.ResponseWriter, r *http.Request) {
	var teamID pgtype.UUID
	if err := teamID.Scan(chi.URLParam(r, "teamId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid team ID", "BAD_REQUEST")
		return
	}

	members, err := h.Queries.ListTeamMembers(r.Context(), teamID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	type memberItem struct {
		UserID           string `json:"user_id"`
		DisplayName      string `json:"display_name"`
		Email            string `json:"email"`
		Role             string `json:"role"`
		DirectoryManaged bool   `json:"directory_managed"`
		JoinedAt         string `json:"joined_at"`
	}
	items := make([]memberItem, len(members))
	for i, m := range members {
		items[i] = memberItem{
			UserID:           m.UserID.String(),
			DisplayName:      m.DisplayName,
			Email:            m.Email,
			Role:             string(m.Role),
			DirectoryManaged: m.DirectoryManaged,
			JoinedAt:         m.JoinedAt.Time.UTC().Format(time.RFC3339),
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"total": len(items), "limit": len(items), "offset": 0, "items": items,
	})
}

// AddMember handles POST /api/v1/teams/{teamId}/members
// Body: {user_id, role}
func (h *Handler) AddMember(w http.ResponseWriter, r *http.Request) {
	var teamID pgtype.UUID
	if err := teamID.Scan(chi.URLParam(r, "teamId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid team ID", "BAD_REQUEST")
		return
	}

	var req struct {
		UserID string `json:"user_id"`
		Role   string `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.UserID == "" || req.Role == "" {
		writeError(w, http.StatusBadRequest, "user_id and role are required", "BAD_REQUEST")
		return
	}
	if !validRoles[req.Role] {
		writeError(w, http.StatusBadRequest, "role must be one of: viewer, member, purchaser, admin", "BAD_REQUEST")
		return
	}

	var userID pgtype.UUID
	if err := userID.Scan(req.UserID); err != nil {
		writeError(w, http.StatusBadRequest, "invalid user_id", "BAD_REQUEST")
		return
	}

	// Verify the user exists.
	if _, err := h.Queries.GetUserByID(r.Context(), userID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "user not found", "NOT_FOUND")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	membership, err := h.Queries.CreateTeamMembership(r.Context(), dbgen.CreateTeamMembershipParams{
		TeamID: teamID,
		UserID: userID,
		Role:   dbgen.TeamRole(req.Role),
	})
	if err != nil {
		// pgx wraps unique-constraint violations; check the error message.
		if isUniqueViolation(err) {
			writeError(w, http.StatusConflict, "user is already a member of this team", "CONFLICT")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	w.Header().Set("Location", "/api/v1/teams/"+teamID.String()+"/members/"+userID.String())
	writeJSON(w, http.StatusCreated, map[string]any{
		"team_id":    membership.TeamID.String(),
		"user_id":    membership.UserID.String(),
		"role":       string(membership.Role),
		"created_at": membership.CreatedAt.Time.UTC().Format(time.RFC3339),
	})
}

// UpdateMember handles PATCH /api/v1/teams/{teamId}/members/{userId}
// Body: {role}
func (h *Handler) UpdateMember(w http.ResponseWriter, r *http.Request) {
	var teamID, userID pgtype.UUID
	if err := teamID.Scan(chi.URLParam(r, "teamId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid team ID", "BAD_REQUEST")
		return
	}
	if err := userID.Scan(chi.URLParam(r, "userId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid user ID", "BAD_REQUEST")
		return
	}

	var req struct {
		Role string `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Role == "" {
		writeError(w, http.StatusBadRequest, "role is required", "BAD_REQUEST")
		return
	}
	if !validRoles[req.Role] {
		writeError(w, http.StatusBadRequest, "role must be one of: viewer, member, purchaser, admin", "BAD_REQUEST")
		return
	}

	tx, err := h.DB.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	defer tx.Rollback(r.Context()) //nolint:errcheck
	qtx := h.Queries.WithTx(tx)

	if req.Role != "admin" && !h.guardLastAdmin(w, r, qtx, teamID, userID) {
		return
	}
	membership, err := qtx.UpdateTeamMemberRole(r.Context(), dbgen.UpdateTeamMemberRoleParams{
		TeamID: teamID,
		UserID: userID,
		Role:   dbgen.TeamRole(req.Role),
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "member not found", "NOT_FOUND")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	h.Cache.EvictMembership(teamID.String(), userID.String())
	writeJSON(w, http.StatusOK, map[string]any{
		"team_id":    membership.TeamID.String(),
		"user_id":    membership.UserID.String(),
		"role":       string(membership.Role),
		"created_at": membership.CreatedAt.Time.UTC().Format(time.RFC3339),
	})
}

// RemoveMember handles DELETE /api/v1/teams/{teamId}/members/{userId}
func (h *Handler) RemoveMember(w http.ResponseWriter, r *http.Request) {
	var teamID, userID pgtype.UUID
	if err := teamID.Scan(chi.URLParam(r, "teamId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid team ID", "BAD_REQUEST")
		return
	}
	if err := userID.Scan(chi.URLParam(r, "userId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid user ID", "BAD_REQUEST")
		return
	}

	tx, err := h.DB.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	defer tx.Rollback(r.Context()) //nolint:errcheck
	qtx := h.Queries.WithTx(tx)

	if !h.guardLastAdmin(w, r, qtx, teamID, userID) {
		return
	}
	if err := qtx.RemoveTeamMember(r.Context(), dbgen.RemoveTeamMemberParams{
		TeamID: teamID,
		UserID: userID,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	// Leaving the team ends the user's phone sessions in it.
	scanIDs, err := qtx.DeleteScanSessionsForTeamMember(r.Context(), dbgen.DeleteScanSessionsForTeamMemberParams{
		UserID: userID, TeamID: teamID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	h.Cache.EvictMembership(teamID.String(), userID.String())
	h.disconnectScanSessions(scanIDs)
	w.WriteHeader(http.StatusNoContent)
}

// guardLastAdmin is called inside the roster-change transaction before userID
// stops being an admin of teamID (demotion or removal). It locks the team's
// roster and refuses — 409 LAST_ADMIN — when userID is currently an admin and
// no other active admin remains (a deactivated admin cannot log in, so does
// not count), since a team without an admin can no longer manage
// its roster or settings except through an instance admin. A non-member or
// non-admin target passes (the caller's own write then 404s or no-ops as
// before). Instance admins are held to the same rule: their implicit access
// does not count as a roster admin. Writes the response and returns false on
// refusal or error.
func (h *Handler) guardLastAdmin(w http.ResponseWriter, r *http.Request, qtx *dbgen.Queries, teamID, userID pgtype.UUID) bool {
	if err := qtx.LockTeamRoster(r.Context(), teamID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return false
	}
	md, err := qtx.GetMembershipDetail(r.Context(), dbgen.GetMembershipDetailParams{TeamID: teamID, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return true
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return false
	}
	if md.Role != dbgen.TeamRoleAdmin {
		return true
	}
	others, err := qtx.CountOtherTeamAdmins(r.Context(), dbgen.CountOtherTeamAdminsParams{TeamID: teamID, UserID: userID})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return false
	}
	if others == 0 {
		writeError(w, http.StatusConflict, "a team must keep at least one admin; promote another member to admin first", "LAST_ADMIN")
		return false
	}
	return true
}

// DeactivateUser handles POST /api/v1/teams/{teamId}/members/{userId}/deactivate
// Globally deactivates the user (is_active = false). They cannot log in anywhere.
// Refused with 409 LAST_ADMIN when the user is the last active admin of any team.
func (h *Handler) DeactivateUser(w http.ResponseWriter, r *http.Request) {
	var userID pgtype.UUID
	if err := userID.Scan(chi.URLParam(r, "userId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid user ID", "BAD_REQUEST")
		return
	}

	tx, err := h.DB.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	defer tx.Rollback(r.Context()) //nolint:errcheck
	qtx := h.Queries.WithTx(tx)

	if !guardDeactivateLastAdmin(w, r, qtx, userID) {
		return
	}
	if err := qtx.DeactivateUser(r.Context(), userID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	scanIDs, err := qtx.DeleteScanSessionsForUser(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	h.afterUserDeactivated(userID, scanIDs)
	w.WriteHeader(http.StatusNoContent)
}

// lastAdminTeam names a team a deactivation would leave without an active admin.
type lastAdminTeam struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// guardDeactivateLastAdmin is called inside the deactivation transaction. It
// locks the roster of every team the user administers (serializing with
// guardLastAdmin's demotions/removals and with other deactivations) and refuses
// — 409 LAST_ADMIN with the affected teams in "teams" — when the user is the
// last active admin of any of them. An already-inactive user passes. Writes the
// response and returns false on refusal or error.
func guardDeactivateLastAdmin(w http.ResponseWriter, r *http.Request, qtx *dbgen.Queries, userID pgtype.UUID) bool {
	if err := qtx.LockAdminTeamRosters(r.Context(), userID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return false
	}
	rows, err := qtx.ListTeamsUserIsLastActiveAdmin(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return false
	}
	if len(rows) == 0 {
		return true
	}
	teams := make([]lastAdminTeam, len(rows))
	names := make([]string, len(rows))
	for i, t := range rows {
		teams[i] = lastAdminTeam{ID: t.ID.String(), Name: t.Name}
		names[i] = t.Name
	}
	writeJSON(w, http.StatusConflict, map[string]any{
		"error": "this user is the last active admin of " + strings.Join(names, ", ") +
			"; promote another member to admin there first",
		"code":  "LAST_ADMIN",
		"teams": teams,
	})
	return false
}

// afterUserDeactivated runs after a deactivation commits: it drops the user's
// cached sessions, API tokens and memberships and disconnects their phones
// (whose scan-session rows the transaction deleted).
func (h *Handler) afterUserDeactivated(userID pgtype.UUID, scanSessionIDs []pgtype.UUID) {
	h.Cache.EvictAllSessionsForUser(userID.String())
	h.Cache.EvictAllAPITokensForUser(userID.String())
	h.Cache.EvictAllMembershipsForUser(userID.String())
	h.disconnectScanSessions(scanSessionIDs)
}

// SearchUsers handles GET /api/v1/users/search?q=...
// Requires authentication only; no team role needed.
// Returns up to 10 active users whose display_name or email matches q (min 2 chars).
func (h *Handler) SearchUsers(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	if len(q) < 2 {
		writeJSON(w, http.StatusOK, map[string]any{"users": []any{}})
		return
	}
	rows, err := h.Queries.SearchUsers(r.Context(), &q)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	users := make([]map[string]any, len(rows))
	for i, u := range rows {
		users[i] = map[string]any{
			"id":           u.ID.String(),
			"display_name": u.DisplayName,
			"email":        u.Email,
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users})
}

// isUniqueViolation returns true if err is a PostgreSQL unique constraint violation (SQLSTATE 23505).
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	type pgError interface{ SQLState() string }
	var pg pgError
	return errors.As(err, &pg) && pg.SQLState() == "23505"
}
