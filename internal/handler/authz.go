package handler

import (
	"context"
	"errors"
	"net/http"

	dbgen "github.com/Yamakaja/partrack/internal/db/gen"
	"github.com/Yamakaja/partrack/internal/middleware"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// Object-level authorization guards for the project/revision/BOM subtree.
//
// RequireTeamRole only proves the caller belongs to the {teamId} in the URL; it
// does not check that nested path/body IDs belong to that team. These helpers
// anchor the chain to the team, fail-closed: a foreign or non-existent id yields
// 404 and false, and the caller must return immediately. The owning team is
// resolved through the immutable resource-owner cache (DB only on a miss), so the
// common case is a map lookup, not a query.

// ownerLoader resolves the owning team for a resource id on a cache miss.
type ownerLoader func(ctx context.Context, id pgtype.UUID) (pgtype.UUID, error)

// resolveOwnerTeam returns the owning teamID string for a resource, consulting
// the resource-owner cache before falling back to load. found is false when the
// resource does not exist.
func (h *Handler) resolveOwnerTeam(ctx context.Context, resourceID pgtype.UUID, load ownerLoader) (team string, found bool, err error) {
	id := resourceID.String()
	if cached, ok := h.Cache.LookupResourceOwner(id); ok {
		return cached, true, nil
	}
	teamID, err := load(ctx, resourceID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, nil
		}
		return "", false, err
	}
	h.Cache.StoreResourceOwner(id, teamID.String())
	return teamID.String(), true, nil
}

// guardOwner resolves the owning team for resourceID and verifies it equals
// teamID. On mismatch / not-found it writes 404, on DB error 500; returns false
// in both cases. notFoundMsg names the resource for the 404 body.
func (h *Handler) guardOwner(w http.ResponseWriter, r *http.Request, resourceID, teamID pgtype.UUID, load ownerLoader, notFoundMsg string) bool {
	owner, found, err := h.resolveOwnerTeam(r.Context(), resourceID, load)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return false
	}
	if !found || owner != teamID.String() {
		writeError(w, http.StatusNotFound, notFoundMsg, "NOT_FOUND")
		return false
	}
	return true
}

// requireProjectInTeam verifies projectID belongs to teamID.
func (h *Handler) requireProjectInTeam(w http.ResponseWriter, r *http.Request, projectID, teamID pgtype.UUID) bool {
	return h.guardOwner(w, r, projectID, teamID, h.Queries.ProjectTeam, "project not found")
}

// requireRevisionInTeam verifies revID belongs to teamID (revision→project→team).
func (h *Handler) requireRevisionInTeam(w http.ResponseWriter, r *http.Request, revID, teamID pgtype.UUID) bool {
	return h.guardOwner(w, r, revID, teamID, h.Queries.RevisionTeam, "revision not found")
}

// requireLineItemInTeam verifies itemID belongs to teamID (item→revision→project→team).
func (h *Handler) requireLineItemInTeam(w http.ResponseWriter, r *http.Request, itemID, teamID pgtype.UUID) bool {
	return h.guardOwner(w, r, itemID, teamID, h.Queries.BOMLineItemTeam, "item not found")
}

// effectiveTeamRole returns userID's role in teamID with RequireTeamRole's
// semantics: an instance admin counts as team admin whether or not they are on
// the roster; anyone else gets their stored role, or "" when not a member.
// Every handler-level role check (routes outside /teams/{teamId}, and the phone
// scan channel, which RequireTeamRole never sees) goes through this so the
// instance-admin rule cannot be forgotten in one place.
func (h *Handler) effectiveTeamRole(ctx context.Context, teamID, userID pgtype.UUID, isAdmin bool) (string, error) {
	if isAdmin {
		return "admin", nil
	}
	m, err := h.checkTeamMembership(ctx, teamID, userID)
	if err != nil || m == nil {
		return "", err
	}
	return m.Role, nil
}

// requireTeamRole is RequireTeamRole for handlers that learn the team from a
// query parameter, the body, or a loaded resource rather than the URL: the
// authenticated user must hold at least minRole in teamID (instance admins
// pass). Writes 401/403/500 and returns false on failure.
func (h *Handler) requireTeamRole(w http.ResponseWriter, r *http.Request, teamID pgtype.UUID, minRole string) bool {
	user := middleware.UserFromContext(r.Context())
	if user == nil {
		writeError(w, http.StatusUnauthorized, "not authenticated", "UNAUTHORIZED")
		return false
	}
	var userID pgtype.UUID
	if err := userID.Scan(user.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return false
	}
	role, err := h.effectiveTeamRole(r.Context(), teamID, userID, user.IsAdmin)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return false
	}
	if role == "" {
		writeError(w, http.StatusForbidden, "not a member of this team", "FORBIDDEN")
		return false
	}
	if !roleAtLeast(role, minRole) {
		writeError(w, http.StatusForbidden, minRole+" role required", "FORBIDDEN")
		return false
	}
	return true
}

// requireTeamMembership verifies the authenticated user is a member of teamID
// (any role). Used by global (non-/teams) routes that accept a ?team_id=
// parameter and would otherwise expose team-scoped data without a
// RequireTeamRole middleware. Site admins pass implicitly.
func (h *Handler) requireTeamMembership(w http.ResponseWriter, r *http.Request, teamID pgtype.UUID) bool {
	return h.requireTeamRole(w, r, teamID, "viewer")
}

// loadPart fetches a part by id, writing 404/500 and returning false on failure.
func (h *Handler) loadPart(w http.ResponseWriter, r *http.Request, partID pgtype.UUID) (dbgen.Part, bool) {
	part, err := h.Queries.GetPart(r.Context(), partID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "part not found", "NOT_FOUND")
		} else {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		}
		return dbgen.Part{}, false
	}
	return part, true
}

// requirePartVisible authorizes a READ of a part addressed by bare id (the
// /parts/{partId}* routes, which sit outside any team guard). A global part is
// visible to every authenticated user; a team-scoped part only to members of its
// owning team (any role) and instance admins. An invisible part answers 404,
// exactly like a missing one, so the route is no existence oracle for other
// teams' parts.
//
// Soft-deleted parts stay readable: deletion only hides a part from catalog
// listing, search and matching. Inventory entries, the stock ledger, BOM lines,
// orders and activity entries keep pointing at it, and the UI renders all of
// those through this read.
func (h *Handler) requirePartVisible(w http.ResponseWriter, r *http.Request, partID pgtype.UUID) (dbgen.Part, bool) {
	part, ok := h.loadPart(w, r, partID)
	if !ok {
		return dbgen.Part{}, false
	}
	if part.Scope == dbgen.PartScopeGlobal {
		return part, true
	}
	user := middleware.UserFromContext(r.Context())
	if user == nil {
		writeError(w, http.StatusUnauthorized, "not authenticated", "UNAUTHORIZED")
		return dbgen.Part{}, false
	}
	var userID pgtype.UUID
	if err := userID.Scan(user.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return dbgen.Part{}, false
	}
	role, err := h.effectiveTeamRole(r.Context(), part.TeamID, userID, user.IsAdmin)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return dbgen.Part{}, false
	}
	if role == "" {
		writeError(w, http.StatusNotFound, "part not found", "NOT_FOUND")
		return dbgen.Part{}, false
	}
	return part, true
}

// requirePartManualEdit authorizes a MANUAL edit (user-specified parameter, or a
// field edit) to a part addressed by bare id. It is requirePartEdit without the
// team context; see there for the rules.
func (h *Handler) requirePartManualEdit(w http.ResponseWriter, r *http.Request, partID pgtype.UUID) (dbgen.Part, bool) {
	part, _, ok := h.requirePartEdit(w, r, partID)
	return part, ok
}

// requirePartEdit authorizes a MANUAL edit to a part and resolves the team the
// edit acts on behalf of, which is where the edit is attributed (activity log).
// The userbase is assumed cooperative: anyone who can work with a part may
// correct it, and every edit is traceable to a person and a team.
//
//   - Team-scoped part: member+ of the owning team (viewers are read-only);
//     instance admins pass. The acting team is always the owning team — a
//     ?team_id= on the request is ignored.
//   - Global part: member+ of the team named by the ?team_id= query parameter,
//     which is required (400 when missing or malformed, 403 when the caller is
//     below member there). Instance admins pass without a team_id; the returned
//     team id is then invalid (Valid=false) and the edit has no team context.
//
// On success returns the part, the acting team id and true; otherwise writes
// 400/401/403/404/500 and returns false.
func (h *Handler) requirePartEdit(w http.ResponseWriter, r *http.Request, partID pgtype.UUID) (dbgen.Part, pgtype.UUID, bool) {
	part, ok := h.loadPart(w, r, partID)
	if !ok {
		return dbgen.Part{}, pgtype.UUID{}, false
	}
	user := middleware.UserFromContext(r.Context())
	if user == nil {
		writeError(w, http.StatusUnauthorized, "not authenticated", "UNAUTHORIZED")
		return dbgen.Part{}, pgtype.UUID{}, false
	}

	if part.Scope != dbgen.PartScopeGlobal {
		if !h.requireTeamRole(w, r, part.TeamID, "member") {
			return dbgen.Part{}, pgtype.UUID{}, false
		}
		return part, part.TeamID, true
	}

	var teamID pgtype.UUID
	if raw := r.URL.Query().Get("team_id"); raw != "" {
		if err := teamID.Scan(raw); err != nil {
			writeError(w, http.StatusBadRequest, "invalid team_id", "BAD_REQUEST")
			return dbgen.Part{}, pgtype.UUID{}, false
		}
	}
	if !teamID.Valid {
		if user.IsAdmin {
			return part, pgtype.UUID{}, true
		}
		writeError(w, http.StatusBadRequest, "team_id is required to edit a global part", "BAD_REQUEST")
		return dbgen.Part{}, pgtype.UUID{}, false
	}
	if !h.requireTeamRole(w, r, teamID, "member") {
		return dbgen.Part{}, pgtype.UUID{}, false
	}
	return part, teamID, true
}

// requirePartInTeamOrGlobal authorizes a catalog edit (distributor listing)
// reached from a /teams/{teamId} route. Distributor listings are objective
// catalog data, so global (shared) parts are allowed — but a team-scoped part
// belonging to a *different* team is not. Returns the part and true, else writes
// 403/404/500 and returns false.
func (h *Handler) requirePartInTeamOrGlobal(w http.ResponseWriter, r *http.Request, partID, teamID pgtype.UUID) (dbgen.Part, bool) {
	part, err := h.Queries.GetPart(r.Context(), partID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "part not found", "NOT_FOUND")
		} else {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		}
		return dbgen.Part{}, false
	}
	if string(part.Scope) == "global" || part.TeamID == teamID {
		return part, true
	}
	writeError(w, http.StatusForbidden, "part belongs to another team", "FORBIDDEN")
	return dbgen.Part{}, false
}
