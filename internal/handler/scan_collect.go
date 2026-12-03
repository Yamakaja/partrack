package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	dbgen "github.com/Yamakaja/partrack/internal/db/gen"
	"github.com/Yamakaja/partrack/internal/scanner"
	"github.com/Yamakaja/partrack/internal/worker"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// Scanner Collect mode: scan a pile of bags INTO a part collection ("list").
// The scan token resolves to its user, so the same visibility rule the desktop
// handlers use (own lists + the team's shared lists) applies verbatim here.
//
// Collect is resolve-only on the catalog side: it reuses the barcode→SKU→
// listing→part lookup chain but deliberately NOT writeLookupFound — collecting
// onto a list must never auto-create inventory entries. The only write is the
// list upsert.

// resolvedScanPart is the part identity produced by barcode resolution.
type resolvedScanPart struct {
	ID           pgtype.UUID
	Mpn          *string
	Manufacturer *string
	Description  *string
}

// resolveBarcodePart runs the lookup chain (distributor-scoped SKU → any-
// distributor SKU → MPN+manufacturer → MPN) without side effects. Returns nil
// when no catalog part matches.
func (h *Handler) resolveBarcodePart(ctx context.Context, teamID pgtype.UUID, parsed *scanner.ParsedBarcode) (*resolvedScanPart, error) {
	if parsed.SKU != "" {
		if parsed.Distributor != "" {
			row, err := h.Queries.GetPartBySKUAndDistributorWithInventory(ctx, dbgen.GetPartBySKUAndDistributorWithInventoryParams{
				Sku:             parsed.SKU,
				TeamID:          teamID,
				DistributorName: parsed.Distributor,
			})
			if err == nil {
				return &resolvedScanPart{ID: row.ID, Mpn: row.Mpn, Manufacturer: row.Manufacturer, Description: row.ShortDescription}, nil
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return nil, err
			}
		}
		row, err := h.Queries.GetPartBySKUWithInventory(ctx, dbgen.GetPartBySKUWithInventoryParams{
			Sku:    parsed.SKU,
			TeamID: teamID,
		})
		if err == nil {
			return &resolvedScanPart{ID: row.ID, Mpn: row.Mpn, Manufacturer: row.Manufacturer, Description: row.ShortDescription}, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	if parsed.MPN != "" {
		if parsed.Manufacturer != "" {
			mfrName := h.canonicalManufacturer(parsed.Manufacturer)
			row, err := h.Queries.GetPartByMPNAndManufacturerWithInventory(ctx, dbgen.GetPartByMPNAndManufacturerWithInventoryParams{
				Mpn:          &parsed.MPN,
				Manufacturer: &mfrName,
				TeamID:       teamID,
			})
			if err == nil {
				return &resolvedScanPart{ID: row.ID, Mpn: row.Mpn, Manufacturer: row.Manufacturer, Description: row.ShortDescription}, nil
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return nil, err
			}
		}
		row, err := h.Queries.GetPartByMPNWithInventory(ctx, dbgen.GetPartByMPNWithInventoryParams{
			Mpn:    &parsed.MPN,
			TeamID: teamID,
		})
		if err == nil {
			return &resolvedScanPart{ID: row.ID, Mpn: row.Mpn, Manufacturer: row.Manufacturer, Description: row.ShortDescription}, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
	}
	return nil, nil
}

// scanCollectionVisible loads a collection the scan token's user may see —
// their own or one shared with the session's team; writes 404 otherwise.
func (h *Handler) scanCollectionVisible(w http.ResponseWriter, r *http.Request, sess *dbgen.ScanSession, collectionIDStr string) (dbgen.GetPartCollectionRow, bool) {
	actor, ok := collectionActorFromRequest(w, r)
	if !ok {
		return dbgen.GetPartCollectionRow{}, false
	}
	return h.loadVisibleCollection(w, r, collectionIDStr, actor, sess.TeamID)
}

// phoneStreamEvent picks the team-hub events the phone's /scan/stream should
// carry and flattens them into the stream's {type, ...} message shape.
//
// Only collection_changed is forwarded: the phone's list views (Pick's
// outstanding sheet, the read-only list, the picker) refetch on it, so a tick
// made at the desktop — or by a teammate on a shared list — shows up without
// leaving the screen. Everything else on the hub is desktop-only.
func phoneStreamEvent(ev worker.Event) ([]byte, bool) {
	if ev.Type != "collection_changed" {
		return nil, false
	}
	data := map[string]any{}
	if len(ev.Data) > 0 {
		if err := json.Unmarshal(ev.Data, &data); err != nil {
			return nil, false
		}
	}
	data["type"] = ev.Type
	msg, err := json.Marshal(data)
	if err != nil {
		return nil, false
	}
	return msg, true
}

// publishCollectActivity emits the standardized scanner_activity event for the
// future live-activity island. It describes this user's own scanner, so it is
// targeted at them even when the list is shared.
func (h *Handler) publishCollectActivity(r *http.Request, sess *dbgen.ScanSession, listName, state, lastLabel string) {
	var last any
	if lastLabel != "" {
		last = map[string]string{"label": lastLabel, "at": time.Now().UTC().Format(time.RFC3339)}
	}
	d, _ := json.Marshal(map[string]any{
		"type":     "collect",
		"ref":      listName,
		"state":    state,
		"progress": nil, // no target set — collect is indeterminate
		"last":     last,
	})
	h.Worker.Publish(worker.Event{
		Type:         "scanner_activity",
		TeamID:       sess.TeamID.String(),
		TargetUserID: userIDFromContext(r),
		Data:         d,
	})
}

// ListScanCollections handles GET /api/v1/scan/collections — the phone's list
// picker: the token user's active lists in the session's team, plus the
// team's shared lists (`is_owner` false, with `owner_name`). Same per-user
// order as the desktop: pinned, then recently used by this user, then updated.
func (h *Handler) ListScanCollections(w http.ResponseWriter, r *http.Request) {
	sess, err := h.scanSessionFromScanToken(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	if sess == nil {
		w.WriteHeader(http.StatusGone)
		return
	}
	if !h.requireScanMember(w, r, sess) {
		return
	}
	actor, ok := collectionActorFromRequest(w, r)
	if !ok {
		return
	}
	rows, err := h.Queries.ListPartCollections(r.Context(), dbgen.ListPartCollectionsParams{
		UserID: actor.ID, TeamID: sess.TeamID, IncludeArchived: false,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	type item struct {
		ID                string  `json:"id"`
		Name              string  `json:"name"`
		CollectCaptureQty *bool   `json:"collect_capture_qty"`
		ItemCount         int32   `json:"item_count"`
		TotalQuantity     int64   `json:"total_quantity"`
		CheckedCount      int32   `json:"checked_count"`
		UpdatedAt         string  `json:"updated_at"`
		Shared            bool    `json:"shared"`
		IsOwner           bool    `json:"is_owner"`
		OwnerName         string  `json:"owner_name"`
		Pinned            bool    `json:"pinned"`
		LastOpenedAt      *string `json:"last_opened_at"`
		OpenedByMe        bool    `json:"opened_by_me"`
	}
	resp := make([]item, 0, len(rows))
	for _, c := range rows {
		resp = append(resp, item{
			ID:                c.ID.String(),
			Name:              c.Name,
			CollectCaptureQty: c.CollectCaptureQty,
			ItemCount:         c.ItemCount,
			TotalQuantity:     c.TotalQuantity,
			CheckedCount:      c.CheckedCount,
			UpdatedAt:         c.UpdatedAt.Time.UTC().Format(time.RFC3339),
			Shared:            c.Shared,
			IsOwner:           c.UserID == actor.ID,
			OwnerName:         c.OwnerName,
			Pinned:            c.Pinned,
			LastOpenedAt:      timestamptzString(c.LastOpenedAt),
			OpenedByMe:        c.LastOpenedAt.Valid,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"collections": resp})
}

// CreateScanCollection handles POST /api/v1/scan/collections — "new list" on
// the phone. Body: {name?} (blank auto-names, same as desktop).
func (h *Handler) CreateScanCollection(w http.ResponseWriter, r *http.Request) {
	sess, err := h.scanSessionFromScanToken(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	if sess == nil {
		w.WriteHeader(http.StatusGone)
		return
	}
	if !h.requireScanMember(w, r, sess) {
		return
	}
	var userID pgtype.UUID
	if err := userID.Scan(userIDFromContext(r)); err != nil {
		writeError(w, http.StatusUnauthorized, "not authenticated", "UNAUTHORIZED")
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}
	if body.Name == "" {
		body.Name = "Untitled list — " + time.Now().Format("Jan 2")
	}
	c, err := h.Queries.CreatePartCollection(r.Context(), dbgen.CreatePartCollectionParams{
		UserID: userID, TeamID: sess.TeamID, Name: body.Name,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	if _, err := h.Queries.MarkPartCollectionOpened(r.Context(), dbgen.MarkPartCollectionOpenedParams{
		UserID: userID, CollectionID: c.ID,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	h.publishCollectionChanged(r, sess.TeamID, c.ID, false)
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": c.ID.String(), "name": c.Name, "collect_capture_qty": c.CollectCaptureQty,
		"shared": false, "is_owner": true,
	})
}

// MarkScanCollectionOpened handles POST /api/v1/scan/collections/{collectionId}/opened —
// the phone opened a list (tapped it in the picker, or took a desktop push).
// Same per-user last-use stamp as the desktop's POST .../opened.
func (h *Handler) MarkScanCollectionOpened(w http.ResponseWriter, r *http.Request) {
	sess, err := h.scanSessionFromScanToken(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	if sess == nil {
		w.WriteHeader(http.StatusGone)
		return
	}
	if !h.requireScanMember(w, r, sess) {
		return
	}
	actor, ok := collectionActorFromRequest(w, r)
	if !ok {
		return
	}
	c, ok := h.loadVisibleCollection(w, r, chi.URLParam(r, "collectionId"), actor, sess.TeamID)
	if !ok {
		return
	}
	h.markCollectionOpened(w, r, actor.ID, c.ID)
}

// UpdateScanCollection handles PATCH /api/v1/scan/collections/{collectionId} —
// the phone persists the first-scan quantity-capture decision.
// Body: {collect_capture_qty}.
func (h *Handler) UpdateScanCollection(w http.ResponseWriter, r *http.Request) {
	sess, err := h.scanSessionFromScanToken(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	if sess == nil {
		w.WriteHeader(http.StatusGone)
		return
	}
	if !h.requireScanMember(w, r, sess) {
		return
	}
	c, ok := h.scanCollectionVisible(w, r, sess, chi.URLParam(r, "collectionId"))
	if !ok {
		return
	}
	var body struct {
		CollectCaptureQty *bool `json:"collect_capture_qty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.CollectCaptureQty == nil {
		writeError(w, http.StatusBadRequest, "collect_capture_qty is required", "BAD_REQUEST")
		return
	}
	var actorID pgtype.UUID
	_ = actorID.Scan(userIDFromContext(r)) //nolint:errcheck // validated by scanCollectionVisible
	updated, err := h.Queries.SetPartCollectionCaptureQty(r.Context(), dbgen.SetPartCollectionCaptureQtyParams{
		ID: c.ID, TeamID: sess.TeamID, ActorID: actorID,
		CollectCaptureQty: body.CollectCaptureQty,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "collection not found", "NOT_FOUND")
		} else {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		}
		return
	}
	h.publishCollectionChanged(r, sess.TeamID, c.ID, c.Shared)
	writeJSON(w, http.StatusOK, map[string]any{
		"id": updated.ID.String(), "collect_capture_qty": updated.CollectCaptureQty,
	})
}

// ListScanCollectionItems handles GET /api/v1/scan/collections/{collectionId}/items —
// the phone's read-only list view: rows with on-hand stock and storage
// location (the "where do these parts live?" lens).
func (h *Handler) ListScanCollectionItems(w http.ResponseWriter, r *http.Request) {
	sess, err := h.scanSessionFromScanToken(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	if sess == nil {
		w.WriteHeader(http.StatusGone)
		return
	}
	c, ok := h.scanCollectionVisible(w, r, sess, chi.URLParam(r, "collectionId"))
	if !ok {
		return
	}
	rows, err := h.Queries.ListPartCollectionItemsWithStock(r.Context(), dbgen.ListPartCollectionItemsWithStockParams{
		TeamID:       sess.TeamID,
		CollectionID: c.ID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	type location struct {
		ID         string  `json:"id"`
		Coordinate []int32 `json:"coordinate"`
	}
	type item struct {
		ID              string    `json:"id"`
		PartID          string    `json:"part_id"`
		Quantity        *int32    `json:"quantity"`
		Note            *string   `json:"note"`
		CheckedAt       *string   `json:"checked_at"`
		CheckedBy       *string   `json:"checked_by"`
		CheckedByName   *string   `json:"checked_by_name"`
		Mpn             *string   `json:"mpn"`
		Description     string    `json:"description"`
		QuantityOnHand  *int32    `json:"quantity_on_hand"`
		StorageLocation *location `json:"storage_location"`
	}
	items := make([]item, 0, len(rows))
	for _, row := range rows {
		it := item{
			ID:             row.ID.String(),
			PartID:         row.PartID.String(),
			Quantity:       row.Quantity,
			Note:           row.Note,
			CheckedAt:      timestamptzString(row.CheckedAt),
			CheckedBy:      uuidPtrString(row.CheckedBy),
			CheckedByName:  checkedByName(row.CheckedBy, row.CheckedByName),
			Mpn:            row.Mpn,
			Description:    row.PartDescription,
			QuantityOnHand: row.QuantityOnHand,
		}
		if row.StorageLocationID.Valid {
			it.StorageLocation = &location{ID: row.StorageLocationID.String(), Coordinate: row.StorageCoordinate}
		}
		items = append(items, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name": c.Name, "items": items,
		// The phone needs these to word whole-list confirmations ("this
		// clears ticks other people made") and to label the owner.
		"shared": c.Shared, "owner_name": c.OwnerName,
		"is_owner":  c.UserID.String() == userIDFromContext(r),
		"viewer_id": userIDFromContext(r),
	})
}

// CollectScan handles POST /api/v1/scan/collect — one scan of the Collect loop.
//
// Body: {collection_id, barcode?, part_id?, quantity?}
//   - barcode: first phase. Resolves to a catalog part; per the list's
//     collect_capture_qty toggle either upserts immediately (OFF → bare
//     membership; ON + barcode carries a piece qty → that qty) or answers
//     {status:"quantity_required"} without writing (ON + no qty) so the phone
//     can prompt.
//   - part_id (+quantity?): second phase after the prompt. quantity absent =
//     Skip = bare membership (never a silent +1).
//
// Responses: added | quantity_required | unknown (with parsed fields).
func (h *Handler) CollectScan(w http.ResponseWriter, r *http.Request) {
	sess, err := h.scanSessionFromScanToken(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	if sess == nil {
		w.WriteHeader(http.StatusGone)
		return
	}
	if !h.requireScanMember(w, r, sess) {
		return
	}

	var body struct {
		CollectionID string `json:"collection_id"`
		Barcode      string `json:"barcode"`
		PartID       string `json:"part_id"`
		Quantity     *int32 `json:"quantity"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.CollectionID == "" {
		writeError(w, http.StatusBadRequest, "collection_id is required", "BAD_REQUEST")
		return
	}
	if body.Quantity != nil && *body.Quantity <= 0 {
		writeError(w, http.StatusBadRequest, "quantity must be positive", "BAD_REQUEST")
		return
	}
	c, ok := h.scanCollectionVisible(w, r, sess, body.CollectionID)
	if !ok {
		return
	}

	var part *resolvedScanPart
	quantity := body.Quantity

	switch {
	case body.PartID != "":
		// Second phase: the phone resolved already and prompted for a count.
		var partID pgtype.UUID
		if err := partID.Scan(body.PartID); err != nil {
			writeError(w, http.StatusBadRequest, "invalid part_id", "BAD_REQUEST")
			return
		}
		p, ok := h.requirePartInTeamOrGlobal(w, r, partID, sess.TeamID)
		if !ok {
			return
		}
		part = &resolvedScanPart{ID: p.ID, Mpn: p.Mpn, Manufacturer: p.Manufacturer, Description: p.ShortDescription}

	case strings.TrimSpace(body.Barcode) != "":
		parsed, parseErr := scanner.ParseAny(body.Barcode)
		if parseErr != nil || (parsed.SKU == "" && parsed.MPN == "") {
			writeJSON(w, http.StatusOK, map[string]any{
				"status": "unknown", "reason": "unparsed", "raw": body.Barcode,
			})
			return
		}
		part, err = h.resolveBarcodePart(r.Context(), sess.TeamID, parsed)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
			return
		}
		if part == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"status":              "unknown",
				"reason":              "not_in_catalog",
				"parsed_mpn":          parsed.MPN,
				"parsed_sku":          parsed.SKU,
				"parsed_manufacturer": parsed.Manufacturer,
				"parsed_distributor":  parsed.Distributor,
				"parsed_qty":          parsed.Quantity,
			})
			return
		}
		// Quantity per the per-list toggle (NULL toggle = capture off).
		captureOn := c.CollectCaptureQty != nil && *c.CollectCaptureQty
		if captureOn && quantity == nil {
			if parsed.Quantity > 0 {
				q := int32(parsed.Quantity) //nolint:gosec // barcode pack quantities are small
				quantity = &q
			} else {
				// Never invent a quantity: the phone prompts (skippable numpad).
				writeJSON(w, http.StatusOK, map[string]any{
					"status": "quantity_required",
					"part": map[string]any{
						"id": part.ID.String(), "mpn": part.Mpn,
						"manufacturer": part.Manufacturer, "description": part.Description,
					},
				})
				return
			}
		}
		if !captureOn {
			quantity = nil // bare membership regardless of what the barcode carried
		}

	default:
		writeError(w, http.StatusBadRequest, "barcode or part_id is required", "BAD_REQUEST")
		return
	}

	item, err := h.Queries.UpsertPartCollectionItem(r.Context(), dbgen.UpsertPartCollectionItemParams{
		CollectionID: c.ID,
		PartID:       part.ID,
		Quantity:     quantity,
	})
	if err != nil {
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

	h.publishCollectionChanged(r, sess.TeamID, c.ID, c.Shared)
	label := ""
	if part.Mpn != nil {
		label = *part.Mpn
	}
	h.publishCollectActivity(r, sess, c.Name, "in_progress", label)

	writeJSON(w, http.StatusOK, map[string]any{
		"status": "added",
		"part": map[string]any{
			"id": part.ID.String(), "mpn": part.Mpn,
			"manufacturer": part.Manufacturer, "description": part.Description,
		},
		"quantity_added": quantity,
		"item_quantity":  item.Quantity,
		"tally": map[string]any{
			"item_count":         tally.ItemCount,
			"total_quantity":     tally.TotalQuantity,
			"unquantified_count": tally.UnquantifiedCount,
		},
	})
}
