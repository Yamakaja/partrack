package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	dbgen "github.com/Yamakaja/partrack/internal/db/gen"
	"github.com/Yamakaja/partrack/internal/middleware"
	"github.com/Yamakaja/partrack/internal/worker"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// Part collections ("Lists") are owned by one user within a team and private
// to that user unless the owner flips the list's single "share with team"
// switch. Visibility is enforced at the data layer: every query that addresses
// a collection filters on team_id AND (owner OR shared), so a teammate's
// private list simply does not resolve (404) — the same IDOR closure the rest
// of the app uses for teams, applied one level down.
//
// On a shared list any member may tick rows and edit items; rename, archive,
// share/unshare and delete stay with the owner (a global admin counts as owner
// on a shared list, never on a private one). Those verbs are narrowed in their
// own WHERE clauses too, so the handler's 403 is a courtesy, not the guard.

type collectionResponse struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	Archived          bool   `json:"archived"`
	Shared            bool   `json:"shared"`
	OwnerID           string `json:"owner_id"`
	OwnerName         string `json:"owner_name"`
	IsOwner           bool   `json:"is_owner"`
	CanManage         bool   `json:"can_manage"`
	CollectCaptureQty *bool  `json:"collect_capture_qty"`
	CreatedAt         string `json:"created_at"`
	UpdatedAt         string `json:"updated_at"`
	ItemCount         int32  `json:"item_count"`
	TotalQuantity     int64  `json:"total_quantity"`
	UnquantifiedCount int32  `json:"unquantified_count"`
	CheckedCount      int32  `json:"checked_count"`
	// The acting user's own organisation state — per user, never another's.
	// Pinned lists sort first; last_opened_at (null = never opened by you)
	// orders the rest. opened_by_me is last_opened_at != null, spelled out so
	// clients can collapse "shared lists I have never looked at".
	Pinned       bool    `json:"pinned"`
	LastOpenedAt *string `json:"last_opened_at"`
	OpenedByMe   bool    `json:"opened_by_me"`
}

type collectionItemResponse struct {
	ID              string  `json:"id"`
	PartID          string  `json:"part_id"`
	Quantity        *int32  `json:"quantity"`
	Note            *string `json:"note"`
	Mpn             *string `json:"mpn"`
	Manufacturer    *string `json:"manufacturer"`
	Description     string  `json:"description"`
	LifecycleStatus string  `json:"lifecycle_status"`
	ImageURL        *string `json:"image_url"`
	// Available (free) stock = on hand − soft reservations. Null when the part
	// has no inventory entry for the team (not tracked). Drives the row's stock
	// dot, compared against the item's own quantity when present.
	AvailableQty *int32 `json:"available_qty"`
	// Selection state. Null = unchecked. Persisted (not a transient UI
	// selection) so the phone's pick mode can write it and the desktop see it.
	CheckedAt *string `json:"checked_at"`
	// Who ticked the row — on a shared list "checked" alone doesn't say whether
	// you or a teammate dealt with it. Null when unchecked, for ticks older
	// than the column, or once the user is deleted.
	CheckedBy     *string `json:"checked_by"`
	CheckedByName *string `json:"checked_by_name"`
}

// collectionActor is the acting user as the collection rules see them: whose
// lists are "mine", and whether owner verbs extend to shared lists of others.
type collectionActor struct {
	ID      pgtype.UUID
	IsAdmin bool
}

// canManage reports whether the actor may use the owner verbs (rename,
// archive, share/unshare, delete) on c. Mirrors the WHERE clause of
// UpdatePartCollection / DeletePartCollection.
func (a collectionActor) canManage(c dbgen.GetPartCollectionRow) bool {
	return c.UserID == a.ID || (c.Shared && a.IsAdmin)
}

func collectionRowToResponse(c dbgen.GetPartCollectionRow, actor collectionActor) collectionResponse {
	return collectionResponse{
		ID:                c.ID.String(),
		Name:              c.Name,
		Archived:          c.Archived,
		Shared:            c.Shared,
		OwnerID:           c.UserID.String(),
		OwnerName:         c.OwnerName,
		IsOwner:           c.UserID == actor.ID,
		CanManage:         actor.canManage(c),
		CollectCaptureQty: c.CollectCaptureQty,
		CreatedAt:         c.CreatedAt.Time.UTC().Format(time.RFC3339),
		UpdatedAt:         c.UpdatedAt.Time.UTC().Format(time.RFC3339),
		Pinned:            c.Pinned,
		LastOpenedAt:      timestamptzString(c.LastOpenedAt),
		OpenedByMe:        c.LastOpenedAt.Valid,
	}
}

// collectionTouch is the TouchPartCollection argument every item / tick write
// uses: bump the list for everyone, record the use for the acting user.
func collectionTouch(r *http.Request, id pgtype.UUID) dbgen.TouchPartCollectionParams {
	var actor pgtype.UUID
	_ = actor.Scan(userIDFromContext(r)) //nolint:errcheck // authenticated route; an invalid id just records nothing
	return dbgen.TouchPartCollectionParams{ID: id, ActorID: actor}
}

// withCollectionUpdate folds the table row an UPDATE returned back onto the
// loaded row (which also carries the owner's display name).
func withCollectionUpdate(c dbgen.GetPartCollectionRow, u dbgen.PartCollection) dbgen.GetPartCollectionRow {
	c.Name = u.Name
	c.Archived = u.Archived
	c.Shared = u.Shared
	c.CollectCaptureQty = u.CollectCaptureQty
	c.UpdatedAt = u.UpdatedAt
	return c
}

func collectionItemToResponse(it dbgen.ListPartCollectionItemsRow) collectionItemResponse {
	return collectionItemResponse{
		ID:              it.ID.String(),
		PartID:          it.PartID.String(),
		Quantity:        it.Quantity,
		Note:            it.Note,
		Mpn:             it.Mpn,
		Manufacturer:    it.Manufacturer,
		Description:     it.PartDescription,
		LifecycleStatus: string(it.LifecycleStatus),
		ImageURL:        it.ImageUrl,
		CheckedAt:       timestamptzString(it.CheckedAt),
		CheckedBy:       uuidPtrString(it.CheckedBy),
		CheckedByName:   checkedByName(it.CheckedBy, it.CheckedByName),
	}
}

// checkedByName drops a stale name when the tick has no author (the LEFT JOIN
// already yields NULL then; this just keeps the pair consistent).
func checkedByName(by pgtype.UUID, name *string) *string {
	if !by.Valid {
		return nil
	}
	return name
}

// collectionItemMutationResponse is the row echo every item write returns.
// The author's name is left to the next read; the echo carries the id only.
func collectionItemMutationResponse(id, partID pgtype.UUID, quantity *int32, note *string, checkedAt pgtype.Timestamptz, checkedBy pgtype.UUID) map[string]any {
	return map[string]any{
		"id":         id.String(),
		"part_id":    partID.String(),
		"quantity":   quantity,
		"note":       note,
		"checked_at": timestamptzString(checkedAt),
		"checked_by": uuidPtrString(checkedBy),
	}
}

// collectionScope parses the team id from the URL and the acting user from the
// context. Both are required for every collection query's visibility filter.
func collectionScope(w http.ResponseWriter, r *http.Request) (actor collectionActor, teamID pgtype.UUID, ok bool) {
	if err := teamID.Scan(chi.URLParam(r, "teamId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid team id", "BAD_REQUEST")
		return actor, teamID, false
	}
	actor, ok = collectionActorFromRequest(w, r)
	return actor, teamID, ok
}

func collectionActorFromRequest(w http.ResponseWriter, r *http.Request) (collectionActor, bool) {
	var actor collectionActor
	u := middleware.UserFromContext(r.Context())
	if u == nil {
		writeError(w, http.StatusUnauthorized, "not authenticated", "UNAUTHORIZED")
		return actor, false
	}
	if err := actor.ID.Scan(u.ID); err != nil {
		writeError(w, http.StatusUnauthorized, "not authenticated", "UNAUTHORIZED")
		return actor, false
	}
	actor.IsAdmin = u.IsAdmin
	return actor, true
}

// loadVisibleCollection loads the collection iff the actor may see it (their
// own, or shared within the team); otherwise writes 404 — a teammate's private
// list is not revealed to exist.
func (h *Handler) loadVisibleCollection(w http.ResponseWriter, r *http.Request, collectionIDStr string, actor collectionActor, teamID pgtype.UUID) (dbgen.GetPartCollectionRow, bool) {
	var collectionID pgtype.UUID
	if err := collectionID.Scan(collectionIDStr); err != nil {
		writeError(w, http.StatusBadRequest, "invalid collection id", "BAD_REQUEST")
		return dbgen.GetPartCollectionRow{}, false
	}
	c, err := h.Queries.GetPartCollection(r.Context(), dbgen.GetPartCollectionParams{
		ID: collectionID, UserID: actor.ID, TeamID: teamID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "collection not found", "NOT_FOUND")
		} else {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		}
		return dbgen.GetPartCollectionRow{}, false
	}
	return c, true
}

// requireCollectionVisible is loadVisibleCollection for the desktop routes,
// which carry the id in {collectionId}.
func (h *Handler) requireCollectionVisible(w http.ResponseWriter, r *http.Request, actor collectionActor, teamID pgtype.UUID) (dbgen.GetPartCollectionRow, bool) {
	return h.loadVisibleCollection(w, r, chi.URLParam(r, "collectionId"), actor, teamID)
}

// requireCollectionManage gates the owner verbs. The list is visible (the
// caller loaded it), so refusing is a 403 rather than a 404.
func requireCollectionManage(w http.ResponseWriter, c dbgen.GetPartCollectionRow, actor collectionActor) bool {
	if !actor.canManage(c) {
		writeError(w, http.StatusForbidden, "only the list's owner can rename, archive, share or delete it", "FORBIDDEN")
		return false
	}
	return true
}

// publishCollectionChanged tells every view of the list to refetch. Routing
// follows visibility:
//   - a private list targets its owner only (TargetUserID reaches every tab
//     and the paired phone of that user and nobody else), so teammates never
//     learn of it;
//   - a shared list — or one that just stopped being shared, whose teammates
//     must drop it — goes to the whole team, actor included: the actor's
//     other devices need it, and unlike publishEvent there is no point skipping
//     the acting tab (it refetches what it already invalidated).
func (h *Handler) publishCollectionChanged(r *http.Request, teamID pgtype.UUID, collectionID pgtype.UUID, teamWide bool) {
	d, _ := json.Marshal(map[string]string{"collection_id": collectionID.String()})
	ev := worker.Event{
		Type:   "collection_changed",
		TeamID: teamID.String(),
		Data:   d,
	}
	if !teamWide {
		ev.TargetUserID = userIDFromContext(r)
	}
	h.Worker.Publish(ev)
}

// ListCollections handles GET /api/v1/teams/{teamId}/collections
// Query params: archived=true to include archived lists. Returns the actor's
// own lists and teammates' shared lists; `is_owner` splits them. Ordered for
// the acting user: their pinned lists first, then the lists they used most
// recently, then by updated_at.
func (h *Handler) ListCollections(w http.ResponseWriter, r *http.Request) {
	actor, teamID, ok := collectionScope(w, r)
	if !ok {
		return
	}
	rows, err := h.Queries.ListPartCollections(r.Context(), dbgen.ListPartCollectionsParams{
		UserID:          actor.ID,
		TeamID:          teamID,
		IncludeArchived: r.URL.Query().Get("archived") == "true",
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	resp := make([]collectionResponse, 0, len(rows))
	for _, c := range rows {
		cr := collectionRowToResponse(dbgen.GetPartCollectionRow{
			ID: c.ID, UserID: c.UserID, Name: c.Name, Archived: c.Archived,
			Shared: c.Shared, CollectCaptureQty: c.CollectCaptureQty,
			CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt, OwnerName: c.OwnerName,
			Pinned: c.Pinned, LastOpenedAt: c.LastOpenedAt,
		}, actor)
		cr.ItemCount = c.ItemCount
		cr.TotalQuantity = c.TotalQuantity
		cr.UnquantifiedCount = c.UnquantifiedCount
		cr.CheckedCount = c.CheckedCount
		resp = append(resp, cr)
	}
	writeJSON(w, http.StatusOK, map[string]any{"collections": resp})
}

// CreateCollection handles POST /api/v1/teams/{teamId}/collections
// Body: {name?, shared?} — blank name gets an auto-name ("Untitled list — Jul 17");
// shared (default false) shares the new list with the team at once.
func (h *Handler) CreateCollection(w http.ResponseWriter, r *http.Request) {
	actor, teamID, ok := collectionScope(w, r)
	if !ok {
		return
	}
	var body struct {
		Name   string `json:"name"`
		Shared bool   `json:"shared"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}
	if body.Name == "" {
		body.Name = "Untitled list — " + time.Now().Format("Jan 2")
	}
	c, err := h.Queries.CreatePartCollection(r.Context(), dbgen.CreatePartCollectionParams{
		UserID: actor.ID, TeamID: teamID, Name: body.Name, Shared: body.Shared,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	// Creating a list is using it: it sorts to the top of the creator's lists.
	opened, err := h.Queries.MarkPartCollectionOpened(r.Context(), dbgen.MarkPartCollectionOpenedParams{
		UserID: actor.ID, CollectionID: c.ID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	h.publishCollectionChanged(r, teamID, c.ID, c.Shared)
	u := middleware.UserFromContext(r.Context())
	writeJSON(w, http.StatusCreated, collectionRowToResponse(withCollectionUpdate(dbgen.GetPartCollectionRow{
		ID: c.ID, UserID: c.UserID, TeamID: c.TeamID, CreatedAt: c.CreatedAt, OwnerName: u.DisplayName,
		LastOpenedAt: opened,
	}, c), actor))
}

// GetCollection handles GET /api/v1/teams/{teamId}/collections/{collectionId}
// Returns the collection plus its items in insertion order.
func (h *Handler) GetCollection(w http.ResponseWriter, r *http.Request) {
	actor, teamID, ok := collectionScope(w, r)
	if !ok {
		return
	}
	c, ok := h.requireCollectionVisible(w, r, actor, teamID)
	if !ok {
		return
	}
	items, err := h.Queries.ListPartCollectionItems(r.Context(), dbgen.ListPartCollectionItemsParams{
		CollectionID: c.ID, TeamID: teamID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	// Available (free) stock per part = on hand − soft reservations for the
	// team's non-terminal builds (same basis as the stock check).
	reservedByPart := make(map[string]int32)
	if len(items) > 0 {
		partIDs := make([]pgtype.UUID, 0, len(items))
		for _, it := range items {
			partIDs = append(partIDs, it.PartID)
		}
		rows, err := h.Queries.GetReservedQtysForParts(r.Context(), dbgen.GetReservedQtysForPartsParams{
			PartIds: partIDs, TeamID: teamID,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
		for _, row := range rows {
			reservedByPart[row.PartID.String()] = row.TotalReserved
		}
	}

	itemsResp := make([]collectionItemResponse, 0, len(items))
	for _, it := range items {
		resp := collectionItemToResponse(it)
		if it.QuantityOnHand != nil {
			avail := *it.QuantityOnHand - reservedByPart[it.PartID.String()]
			resp.AvailableQty = &avail
		}
		itemsResp = append(itemsResp, resp)
	}
	resp := collectionRowToResponse(c, actor)
	writeJSON(w, http.StatusOK, map[string]any{
		"id": resp.ID, "name": resp.Name, "archived": resp.Archived,
		"shared": resp.Shared, "owner_id": resp.OwnerID, "owner_name": resp.OwnerName,
		"is_owner": resp.IsOwner, "can_manage": resp.CanManage,
		"collect_capture_qty": resp.CollectCaptureQty,
		"created_at":          resp.CreatedAt, "updated_at": resp.UpdatedAt,
		"pinned": resp.Pinned, "last_opened_at": resp.LastOpenedAt, "opened_by_me": resp.OpenedByMe,
		"items": itemsResp,
	})
}

// UpdateCollection handles PATCH /api/v1/teams/{teamId}/collections/{collectionId}
// Body: {name?, archived?, shared?, collect_capture_qty?} — all optional.
// name/archived/shared are owner verbs (403 for anyone else who can see the
// list); collect_capture_qty alone is open to anyone who may edit items.
// Archiving unshares the list in the same write (the team-wide event below
// makes teammates drop it); un-archiving leaves it private.
func (h *Handler) UpdateCollection(w http.ResponseWriter, r *http.Request) {
	actor, teamID, ok := collectionScope(w, r)
	if !ok {
		return
	}
	c, ok := h.requireCollectionVisible(w, r, actor, teamID)
	if !ok {
		return
	}
	var body struct {
		Name              *string `json:"name"`
		Archived          *bool   `json:"archived"`
		Shared            *bool   `json:"shared"`
		CollectCaptureQty *bool   `json:"collect_capture_qty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}
	if body.Name != nil && *body.Name == "" {
		writeError(w, http.StatusBadRequest, "name must not be empty", "BAD_REQUEST")
		return
	}

	var updated dbgen.PartCollection
	var err error
	switch {
	case body.Name != nil || body.Archived != nil || body.Shared != nil:
		if !requireCollectionManage(w, c, actor) {
			return
		}
		// An archived list is private (archiving unshares it), so it cannot be
		// shared while it stays archived.
		if body.Shared != nil && *body.Shared && (c.Archived && body.Archived == nil || body.Archived != nil && *body.Archived) {
			writeError(w, http.StatusConflict, "an archived list cannot be shared; restore it first", "COLLECTION_ARCHIVED")
			return
		}
		updated, err = h.Queries.UpdatePartCollection(r.Context(), dbgen.UpdatePartCollectionParams{
			ID: c.ID, TeamID: teamID, ActorID: actor.ID, AsAdmin: actor.IsAdmin,
			Name:              body.Name,
			Archived:          body.Archived,
			Shared:            body.Shared,
			CollectCaptureQty: body.CollectCaptureQty,
		})
	case body.CollectCaptureQty != nil:
		updated, err = h.Queries.SetPartCollectionCaptureQty(r.Context(), dbgen.SetPartCollectionCaptureQtyParams{
			ID: c.ID, TeamID: teamID, ActorID: actor.ID,
			CollectCaptureQty: body.CollectCaptureQty,
		})
	default:
		// Nothing to change.
		writeJSON(w, http.StatusOK, collectionRowToResponse(c, actor))
		return
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Lost a race with an unshare/delete between load and write.
			writeError(w, http.StatusNotFound, "collection not found", "NOT_FOUND")
		} else {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		}
		return
	}
	// Team-wide if it is shared now OR was until this write (an unshare must
	// reach the teammates whose views have to drop it).
	h.publishCollectionChanged(r, teamID, c.ID, c.Shared || updated.Shared)
	writeJSON(w, http.StatusOK, collectionRowToResponse(withCollectionUpdate(c, updated), actor))
}

// DeleteCollection handles DELETE /api/v1/teams/{teamId}/collections/{collectionId}
// Hard delete — lists are scratch data with no audit value. Archive
// (PATCH archived=true) is the soft path the UI prefers. Owner verb (403 for
// teammates on a shared list).
func (h *Handler) DeleteCollection(w http.ResponseWriter, r *http.Request) {
	actor, teamID, ok := collectionScope(w, r)
	if !ok {
		return
	}
	c, ok := h.requireCollectionVisible(w, r, actor, teamID)
	if !ok {
		return
	}
	if !requireCollectionManage(w, c, actor) {
		return
	}
	if _, err := h.Queries.DeletePartCollection(r.Context(), dbgen.DeletePartCollectionParams{
		ID: c.ID, TeamID: teamID, ActorID: actor.ID, AsAdmin: actor.IsAdmin,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	h.publishCollectionChanged(r, teamID, c.ID, c.Shared)
	w.WriteHeader(http.StatusNoContent)
}

// SetCollectionPinned handles PUT (pin) and DELETE (unpin)
// /api/v1/teams/{teamId}/collections/{collectionId}/pin — the acting user's
// own star on any list they can see (their own or a shared one). Idempotent.
// Per-user state: the event goes to this user's tabs and phone only.
func (h *Handler) SetCollectionPinned(w http.ResponseWriter, r *http.Request) {
	actor, teamID, ok := collectionScope(w, r)
	if !ok {
		return
	}
	c, ok := h.requireCollectionVisible(w, r, actor, teamID)
	if !ok {
		return
	}
	pinned := r.Method == http.MethodPut
	if err := h.Queries.SetPartCollectionPinned(r.Context(), dbgen.SetPartCollectionPinnedParams{
		UserID: actor.ID, CollectionID: c.ID, Pinned: pinned,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	h.publishCollectionChanged(r, teamID, c.ID, false)
	writeJSON(w, http.StatusOK, map[string]any{"id": c.ID.String(), "pinned": pinned})
}

// MarkCollectionOpened handles POST /api/v1/teams/{teamId}/collections/{collectionId}/opened
// The client calls it when the user activates a list — picks it in the panel's
// switcher, follows a link to it, opens it from Manage lists. Records the
// acting user's last_opened_at (ordering only; per user, no event — the caller
// refetches its own listing).
func (h *Handler) MarkCollectionOpened(w http.ResponseWriter, r *http.Request) {
	actor, teamID, ok := collectionScope(w, r)
	if !ok {
		return
	}
	c, ok := h.requireCollectionVisible(w, r, actor, teamID)
	if !ok {
		return
	}
	h.markCollectionOpened(w, r, actor.ID, c.ID)
}

// markCollectionOpened records the open and answers {id, last_opened_at}.
func (h *Handler) markCollectionOpened(w http.ResponseWriter, r *http.Request, userID, collectionID pgtype.UUID) {
	at, err := h.Queries.MarkPartCollectionOpened(r.Context(), dbgen.MarkPartCollectionOpenedParams{
		UserID: userID, CollectionID: collectionID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id": collectionID.String(), "last_opened_at": timestamptzString(at),
	})
}

// AddCollectionItem handles POST /api/v1/teams/{teamId}/collections/{collectionId}/items
// Body: {part_id, quantity?, note?}. Adding an existing part merges: a carried
// quantity sums onto the row, a bare add leaves the stored quantity untouched.
func (h *Handler) AddCollectionItem(w http.ResponseWriter, r *http.Request) {
	actor, teamID, ok := collectionScope(w, r)
	if !ok {
		return
	}
	c, ok := h.requireCollectionVisible(w, r, actor, teamID)
	if !ok {
		return
	}
	var body struct {
		PartID   string  `json:"part_id"`
		Quantity *int32  `json:"quantity"`
		Note     *string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}
	var partID pgtype.UUID
	if err := partID.Scan(body.PartID); err != nil {
		writeError(w, http.StatusBadRequest, "invalid part_id", "BAD_REQUEST")
		return
	}
	if body.Quantity != nil && *body.Quantity <= 0 {
		writeError(w, http.StatusBadRequest, "quantity must be positive", "BAD_REQUEST")
		return
	}
	// Lists hold resolved catalog parts only; a team-scoped part of another
	// team must not be reachable through a list.
	if _, ok := h.requirePartInTeamOrGlobal(w, r, partID, teamID); !ok {
		return
	}

	item, err := h.Queries.UpsertPartCollectionItem(r.Context(), dbgen.UpsertPartCollectionItemParams{
		CollectionID: c.ID,
		PartID:       partID,
		Quantity:     body.Quantity,
		Note:         body.Note,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	if err := h.Queries.TouchPartCollection(r.Context(), collectionTouch(r, c.ID)); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	h.publishCollectionChanged(r, teamID, c.ID, c.Shared)
	writeJSON(w, http.StatusCreated, collectionItemMutationResponse(item.ID, item.PartID, item.Quantity, item.Note, item.CheckedAt, item.CheckedBy))
}

// BulkAddCollectionItems handles POST /api/v1/teams/{teamId}/collections/{collectionId}/items/bulk
// Body: {items: [{part_id, quantity?, note?}]}. Upserts every item with the
// collection merge rule in one transaction — the batch counterpart of
// AddCollectionItem, used by "Add from cart" (and later builds/orders).
func (h *Handler) BulkAddCollectionItems(w http.ResponseWriter, r *http.Request) {
	actor, teamID, ok := collectionScope(w, r)
	if !ok {
		return
	}
	c, ok := h.requireCollectionVisible(w, r, actor, teamID)
	if !ok {
		return
	}
	var body struct {
		Items []struct {
			PartID   string  `json:"part_id"`
			Quantity *int32  `json:"quantity"`
			Note     *string `json:"note"`
		} `json:"items"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}
	if len(body.Items) == 0 {
		writeError(w, http.StatusBadRequest, "items is required and must not be empty", "BAD_REQUEST")
		return
	}

	// Parse and authorize everything before writing anything.
	type parsedItem struct {
		PartID   pgtype.UUID
		Quantity *int32
		Note     *string
	}
	parsed := make([]parsedItem, 0, len(body.Items))
	for _, it := range body.Items {
		var pi parsedItem
		if err := pi.PartID.Scan(it.PartID); err != nil {
			writeError(w, http.StatusBadRequest, "invalid part_id: "+it.PartID, "BAD_REQUEST")
			return
		}
		if it.Quantity != nil && *it.Quantity <= 0 {
			writeError(w, http.StatusBadRequest, "item quantity must be positive", "BAD_REQUEST")
			return
		}
		pi.Quantity = it.Quantity
		pi.Note = it.Note
		if _, ok := h.requirePartInTeamOrGlobal(w, r, pi.PartID, teamID); !ok {
			return
		}
		parsed = append(parsed, pi)
	}

	tx, err := h.DB.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	defer tx.Rollback(r.Context()) //nolint:errcheck
	qtx := h.Queries.WithTx(tx)

	for _, pi := range parsed {
		if _, err := qtx.UpsertPartCollectionItem(r.Context(), dbgen.UpsertPartCollectionItemParams{
			CollectionID: c.ID,
			PartID:       pi.PartID,
			Quantity:     pi.Quantity,
			Note:         pi.Note,
		}); err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
	}
	if err := qtx.TouchPartCollection(r.Context(), collectionTouch(r, c.ID)); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	h.publishCollectionChanged(r, teamID, c.ID, c.Shared)
	writeJSON(w, http.StatusOK, map[string]any{"added": len(parsed)})
}

// maxSearchAddToCollection caps how many parts a single search-scoped "add to
// list" can insert, mirroring maxSearchRefreshListings — a personal list is a
// working set, not a dump of the whole catalog.
const maxSearchAddToCollection = 2000

// AddSearchResultsToCollection handles
// POST /api/v1/teams/{teamId}/collections/{collectionId}/items/from-search
// Adds every part matching the current parts-search filter set (same query
// params as ListParts: q, mpn, category, package, lifecycle, scope, stock,
// storage, param_*) to the collection as bare membership (no quantity). Scoped
// to the user's whole search across all pages, not just the visible page.
// Returns {added, matched}, or 400 if the match set exceeds the cap.
func (h *Handler) AddSearchResultsToCollection(w http.ResponseWriter, r *http.Request) {
	actor, teamID, ok := collectionScope(w, r)
	if !ok {
		return
	}
	c, ok := h.requireCollectionVisible(w, r, actor, teamID)
	if !ok {
		return
	}

	f, matchedNone, ok := h.resolvePartFilters(w, r, teamID)
	if !ok {
		return
	}
	if matchedNone {
		writeJSON(w, http.StatusOK, map[string]any{"added": 0, "matched": 0})
		return
	}

	partIDs, err := h.Queries.GetPartIDsForPartSearch(r.Context(), dbgen.GetPartIDsForPartSearchParams{
		TeamID:            f.TeamID,
		Q:                 f.Q,
		MpnExact:          f.MpnExact,
		CategoryID:        f.CategoryID,
		Package:           f.Package,
		LifecycleStatus:   f.LifecycleStatus,
		FilterScope:       f.FilterScope,
		StockStatus:       f.StockStatus,
		StorageLocationID: f.StorageLocationID,
		StorageCells:      f.StorageCells,
		PartIDFilter:      f.PartIDFilter,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	if len(partIDs) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"added": 0, "matched": 0})
		return
	}
	if len(partIDs) > maxSearchAddToCollection {
		writeError(w, http.StatusBadRequest,
			fmt.Sprintf("too many parts to add (%d, max %d) — narrow your search", len(partIDs), maxSearchAddToCollection),
			"TOO_MANY_PARTS")
		return
	}

	tx, err := h.DB.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	defer tx.Rollback(r.Context()) //nolint:errcheck
	qtx := h.Queries.WithTx(tx)

	// Bare membership — quantities are set on the list itself, matching the
	// hover-card "add to list" and BulkAddCollectionItems. Upsert so re-running
	// the same search is idempotent rather than erroring on duplicates.
	for _, pid := range partIDs {
		if _, err := qtx.UpsertPartCollectionItem(r.Context(), dbgen.UpsertPartCollectionItemParams{
			CollectionID: c.ID,
			PartID:       pid,
			Quantity:     nil,
			Note:         nil,
		}); err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
	}
	if err := qtx.TouchPartCollection(r.Context(), collectionTouch(r, c.ID)); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	h.publishCollectionChanged(r, teamID, c.ID, c.Shared)
	writeJSON(w, http.StatusOK, map[string]any{"added": len(partIDs), "matched": len(partIDs)})
}

// UpdateCollectionItem handles PATCH /api/v1/teams/{teamId}/collections/{collectionId}/items/{itemId}
// Body: {quantity?, note?, checked?}. Fields are set-if-present — an explicit
// null clears (quantity back to "no quantity", note removed), an absent field
// is untouched. `checked` is a plain bool (the selection has no third state);
// the timestamp behind it is the server's.
func (h *Handler) UpdateCollectionItem(w http.ResponseWriter, r *http.Request) {
	actor, teamID, ok := collectionScope(w, r)
	if !ok {
		return
	}
	c, ok := h.requireCollectionVisible(w, r, actor, teamID)
	if !ok {
		return
	}
	var itemID pgtype.UUID
	if err := itemID.Scan(chi.URLParam(r, "itemId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid item id", "BAD_REQUEST")
		return
	}
	// Raw messages distinguish "absent" (leave untouched) from "null" (clear).
	var body struct {
		Quantity json.RawMessage `json:"quantity"`
		Note     json.RawMessage `json:"note"`
		Checked  *bool           `json:"checked"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}
	params := dbgen.UpdatePartCollectionItemParams{ID: itemID, CollectionID: c.ID, ActorID: actor.ID}
	if body.Quantity != nil {
		params.SetQuantity = true
		if err := json.Unmarshal(body.Quantity, &params.Quantity); err != nil {
			writeError(w, http.StatusBadRequest, "invalid quantity", "BAD_REQUEST")
			return
		}
		if params.Quantity != nil && *params.Quantity <= 0 {
			writeError(w, http.StatusBadRequest, "quantity must be positive", "BAD_REQUEST")
			return
		}
	}
	if body.Note != nil {
		params.SetNote = true
		if err := json.Unmarshal(body.Note, &params.Note); err != nil {
			writeError(w, http.StatusBadRequest, "invalid note", "BAD_REQUEST")
			return
		}
	}
	if body.Checked != nil {
		params.SetChecked = true
		params.Checked = *body.Checked
	}

	item, err := h.Queries.UpdatePartCollectionItem(r.Context(), params)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "item not found", "NOT_FOUND")
		} else {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		}
		return
	}
	if err := h.Queries.TouchPartCollection(r.Context(), collectionTouch(r, c.ID)); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	h.publishCollectionChanged(r, teamID, c.ID, c.Shared)
	writeJSON(w, http.StatusOK, collectionItemMutationResponse(item.ID, item.PartID, item.Quantity, item.Note, item.CheckedAt, item.CheckedBy))
}

// ClearCollectionItems handles DELETE /api/v1/teams/{teamId}/collections/{collectionId}/items
// Empties the list in one shot (the "Clear items" verb); the collection itself
// survives, unlike DeleteCollection. An optional {item_ids} body narrows the
// delete to those rows — the selection-scoped "Delete selected" verb. An absent
// body clears everything.
func (h *Handler) ClearCollectionItems(w http.ResponseWriter, r *http.Request) {
	actor, teamID, ok := collectionScope(w, r)
	if !ok {
		return
	}
	c, ok := h.requireCollectionVisible(w, r, actor, teamID)
	if !ok {
		return
	}
	var body struct {
		ItemIDs []string `json:"item_ids"`
	}
	// A DELETE with no body is the whole-list clear; only a malformed body is
	// an error.
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}

	var n int64
	var err error
	if body.ItemIDs != nil {
		itemIDs, ok := parseCollectionItemIDs(w, body.ItemIDs)
		if !ok {
			return
		}
		if len(itemIDs) == 0 {
			writeJSON(w, http.StatusOK, map[string]any{"removed": 0})
			return
		}
		n, err = h.Queries.DeletePartCollectionItemsByIDs(r.Context(), dbgen.DeletePartCollectionItemsByIDsParams{
			CollectionID: c.ID, ItemIds: itemIDs,
		})
	} else {
		n, err = h.Queries.ClearPartCollectionItems(r.Context(), c.ID)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	if err := h.Queries.TouchPartCollection(r.Context(), collectionTouch(r, c.ID)); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	h.publishCollectionChanged(r, teamID, c.ID, c.Shared)
	writeJSON(w, http.StatusOK, map[string]any{"removed": n})
}

// DeleteCollectionItem handles DELETE /api/v1/teams/{teamId}/collections/{collectionId}/items/{itemId}
func (h *Handler) DeleteCollectionItem(w http.ResponseWriter, r *http.Request) {
	actor, teamID, ok := collectionScope(w, r)
	if !ok {
		return
	}
	c, ok := h.requireCollectionVisible(w, r, actor, teamID)
	if !ok {
		return
	}
	var itemID pgtype.UUID
	if err := itemID.Scan(chi.URLParam(r, "itemId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid item id", "BAD_REQUEST")
		return
	}
	n, err := h.Queries.DeletePartCollectionItem(r.Context(), dbgen.DeletePartCollectionItemParams{
		ID: itemID, CollectionID: c.ID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	if n == 0 {
		writeError(w, http.StatusNotFound, "item not found", "NOT_FOUND")
		return
	}
	if err := h.Queries.TouchPartCollection(r.Context(), collectionTouch(r, c.ID)); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	h.publishCollectionChanged(r, teamID, c.ID, c.Shared)
	w.WriteHeader(http.StatusNoContent)
}

// parseCollectionItemIDs parses a body-supplied item id list into UUIDs.
func parseCollectionItemIDs(w http.ResponseWriter, ids []string) ([]pgtype.UUID, bool) {
	out := make([]pgtype.UUID, 0, len(ids))
	for _, idStr := range ids {
		var id pgtype.UUID
		if err := id.Scan(idStr); err != nil {
			writeError(w, http.StatusBadRequest, "invalid item id: "+idStr, "BAD_REQUEST")
			return nil, false
		}
		out = append(out, id)
	}
	return out, true
}

// SetCollectionItemsChecked handles
// POST /api/v1/teams/{teamId}/collections/{collectionId}/items/checked
//
// The list's selection ops. Body: {op, item_ids?, checked?} where op is one of
// all | none | invert | set; `set` writes `checked` to `item_ids` only (row
// toggles and shift-click ranges), the rest sweep the whole collection.
//
// This is a persisted selection rather than a transient client one, because
// the phone's pick mode writes it from another device — see the migration.
func (h *Handler) SetCollectionItemsChecked(w http.ResponseWriter, r *http.Request) {
	actor, teamID, ok := collectionScope(w, r)
	if !ok {
		return
	}
	c, ok := h.requireCollectionVisible(w, r, actor, teamID)
	if !ok {
		return
	}
	var body struct {
		Op      string   `json:"op"`
		ItemIDs []string `json:"item_ids"`
		Checked bool     `json:"checked"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}
	switch body.Op {
	case "all", "none", "invert":
	case "set":
		if len(body.ItemIDs) == 0 {
			writeError(w, http.StatusBadRequest, "item_ids is required for op=set", "BAD_REQUEST")
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "op must be all, none, invert, or set", "BAD_REQUEST")
		return
	}
	itemIDs, ok := parseCollectionItemIDs(w, body.ItemIDs)
	if !ok {
		return
	}

	if _, err := h.Queries.SetPartCollectionItemsChecked(r.Context(), dbgen.SetPartCollectionItemsCheckedParams{
		CollectionID: c.ID,
		Op:           body.Op,
		ItemIds:      itemIDs,
		Checked:      body.Checked,
		ActorID:      actor.ID,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	if err := h.Queries.TouchPartCollection(r.Context(), collectionTouch(r, c.ID)); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	tally, err := h.Queries.GetPartCollectionTally(r.Context(), c.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	h.publishCollectionChanged(r, teamID, c.ID, c.Shared)
	writeJSON(w, http.StatusOK, map[string]any{
		"item_count":    tally.ItemCount,
		"checked_count": tally.CheckedCount,
	})
}
