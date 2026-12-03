package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	dbgen "github.com/Yamakaja/partrack/internal/db/gen"
	"github.com/Yamakaja/partrack/internal/middleware"
	"github.com/Yamakaja/partrack/internal/worker"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// AddListing handles POST /api/v1/teams/{teamId}/parts/{partId}/listings
// Attaches a distributor listing to a part and triggers enrichment. Returns 202 with job_id.
// Body: {sku, distributor_id} (both required).
func (h *Handler) AddListing(w http.ResponseWriter, r *http.Request) {
	var partID pgtype.UUID
	if err := partID.Scan(chi.URLParam(r, "partId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid part ID", "BAD_REQUEST")
		return
	}

	teamIDStr := chi.URLParam(r, "teamId")
	var teamID pgtype.UUID
	if err := teamID.Scan(teamIDStr); err != nil {
		writeError(w, http.StatusBadRequest, "invalid team ID", "BAD_REQUEST")
		return
	}

	var req struct {
		SKU           string `json:"sku"`
		DistributorID string `json:"distributor_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.SKU == "" || req.DistributorID == "" {
		writeError(w, http.StatusBadRequest, "sku and distributor_id are required", "BAD_REQUEST")
		return
	}

	if _, ok := h.requirePartInTeamOrGlobal(w, r, partID, teamID); !ok {
		return
	}

	user := middleware.UserFromContext(r.Context())
	jobID := h.enqueueEnrich(teamIDStr, partID.String(), req.SKU, req.DistributorID, user.ID)
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
}

// DeleteListing handles DELETE /api/v1/teams/{teamId}/parts/{partId}/listings/{listingId}
// Removes a distributor listing and its distributor-sourced parameters. Returns 204.
func (h *Handler) DeleteListing(w http.ResponseWriter, r *http.Request) {
	var partID pgtype.UUID
	if err := partID.Scan(chi.URLParam(r, "partId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid part ID", "BAD_REQUEST")
		return
	}
	var listingID pgtype.UUID
	if err := listingID.Scan(chi.URLParam(r, "listingId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid listing ID", "BAD_REQUEST")
		return
	}

	teamIDStr := chi.URLParam(r, "teamId")
	var teamID pgtype.UUID
	if err := teamID.Scan(teamIDStr); err != nil {
		writeError(w, http.StatusBadRequest, "invalid team ID", "BAD_REQUEST")
		return
	}
	if _, ok := h.requirePartInTeamOrGlobal(w, r, partID, teamID); !ok {
		return
	}

	listing, err := h.Queries.GetListingByPartAndID(r.Context(), dbgen.GetListingByPartAndIDParams{
		ID:     listingID,
		PartID: partID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "listing not found", "NOT_FOUND")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	tx, err := h.DB.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	defer tx.Rollback(r.Context()) //nolint:errcheck

	qtx := h.Queries.WithTx(tx)
	if err := qtx.DeleteDistributorParameters(r.Context(), dbgen.DeleteDistributorParametersParams{
		PartID:              partID,
		SourceDistributorID: listing.DistributorID,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	if err := qtx.DeleteListing(r.Context(), listingID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	h.publishEvent(r, "part_changed", teamIDStr, map[string]string{"part_id": partID.String()})
	w.WriteHeader(http.StatusNoContent)
}

// ListListings handles GET /api/v1/parts/{partId}/listings
func (h *Handler) ListListings(w http.ResponseWriter, r *http.Request) {
	var partID pgtype.UUID
	if err := partID.Scan(chi.URLParam(r, "partId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid part ID", "BAD_REQUEST")
		return
	}
	if _, ok := h.requirePartVisible(w, r, partID); !ok {
		return
	}

	listings, err := h.Queries.ListListings(r.Context(), partID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	type item struct {
		ID              string          `json:"id"`
		DistributorID   string          `json:"distributor_id"`
		DistributorName string          `json:"distributor_name"`
		Sku             string          `json:"sku"`
		PackagingType   string          `json:"packaging_type"`
		UnitPrice       *string         `json:"unit_price"`
		StockAvailable  *int32          `json:"stock_available"`
		Moq             int32           `json:"moq"`
		FixedOrderCost  *string         `json:"fixed_order_cost"`
		PriceBreaks     json.RawMessage `json:"price_breaks"`
		LastRefreshedAt *string         `json:"last_refreshed_at"`
	}
	items := make([]item, len(listings))
	for i, l := range listings {
		var lastRef *string
		if l.LastRefreshedAt.Valid {
			s := l.LastRefreshedAt.Time.UTC().Format(time.RFC3339)
			lastRef = &s
		}
		items[i] = item{
			ID:              l.ID.String(),
			DistributorID:   l.DistributorID.String(),
			DistributorName: l.DistributorName,
			Sku:             l.Sku,
			PackagingType:   l.PackagingType,
			UnitPrice:       numericString(l.UnitPrice),
			StockAvailable:  l.StockAvailable,
			Moq:             l.Moq,
			FixedOrderCost:  numericString(l.FixedOrderCost),
			PriceBreaks:     json.RawMessage(l.PriceBreaks),
			LastRefreshedAt: lastRef,
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

// RefreshListing handles POST /api/v1/teams/{teamId}/parts/{partId}/listings/{listingId}/refresh
// Triggers price/stock refresh for one listing. Returns 202 with job_id.
func (h *Handler) RefreshListing(w http.ResponseWriter, r *http.Request) {
	var partID pgtype.UUID
	if err := partID.Scan(chi.URLParam(r, "partId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid part ID", "BAD_REQUEST")
		return
	}
	var listingID pgtype.UUID
	if err := listingID.Scan(chi.URLParam(r, "listingId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid listing ID", "BAD_REQUEST")
		return
	}
	teamID := chi.URLParam(r, "teamId")
	var teamUUID pgtype.UUID
	if err := teamUUID.Scan(teamID); err != nil {
		writeError(w, http.StatusBadRequest, "invalid team ID", "BAD_REQUEST")
		return
	}
	if _, ok := h.requirePartInTeamOrGlobal(w, r, partID, teamUUID); !ok {
		return
	}

	// The listing must belong to the part in the URL, which the guard above
	// bound to this team (or the shared catalog).
	listing, err := h.Queries.GetListingByPartAndID(r.Context(), dbgen.GetListingByPartAndIDParams{
		ID:     listingID,
		PartID: partID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "listing not found", "NOT_FOUND")
			return
		}
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	jobID := h.Worker.Enqueue(worker.JobListingRefresh, teamID, worker.ListingRefreshPayload{
		ListingID: listing.ID.String(),
		PartID:    partID.String(),
		UserID:    userIDFromContext(r),
	})
	writeJSON(w, http.StatusAccepted, map[string]string{"job_id": jobID})
}

// RefreshAllListings handles POST /api/v1/teams/{teamId}/parts/{partId}/listings/refresh
// Enqueues a stock/price refresh for every listing on the part. Returns 202 with job IDs.
func (h *Handler) RefreshAllListings(w http.ResponseWriter, r *http.Request) {
	var partID pgtype.UUID
	if err := partID.Scan(chi.URLParam(r, "partId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid part ID", "BAD_REQUEST")
		return
	}
	teamID := chi.URLParam(r, "teamId")
	var teamUUID pgtype.UUID
	if err := teamUUID.Scan(teamID); err != nil {
		writeError(w, http.StatusBadRequest, "invalid team ID", "BAD_REQUEST")
		return
	}
	if _, ok := h.requirePartInTeamOrGlobal(w, r, partID, teamUUID); !ok {
		return
	}

	listings, err := h.Queries.ListListings(r.Context(), partID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	listingIDs := make([]string, len(listings))
	for i, l := range listings {
		listingIDs[i] = l.ID.String()
	}
	jobID := h.Worker.Enqueue(worker.JobListingRefresh, teamID, worker.ListingRefreshPayload{
		ListingIDs: listingIDs,
		UserID:     userIDFromContext(r),
	})
	writeJSON(w, http.StatusAccepted, map[string]any{"job_id": jobID, "listing_count": len(listings)})
}

// maxSearchRefreshListings caps how many listings a single search-scoped refresh
// may enqueue, so an unfiltered "refresh the whole catalog" can't hammer
// distributor APIs. Callers should narrow their search when this is exceeded.
const maxSearchRefreshListings = 1000

// RefreshSearchListings handles POST /api/v1/teams/{teamId}/parts/refresh-listings
// It refreshes price/stock for every refreshable listing (distributor has an API
// integration) belonging to a part that matches the same filter set as ListParts
// (q, mpn, category, package, lifecycle, scope, stock, storage, param_*), scoping
// the refresh to the user's current search. Returns 202 {"job_id","listing_count"},
// 204 if nothing is refreshable, or 400 if the match set exceeds the cap.
func (h *Handler) RefreshSearchListings(w http.ResponseWriter, r *http.Request) {
	var teamID pgtype.UUID
	if err := teamID.Scan(chi.URLParam(r, "teamId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid team id", "BAD_REQUEST")
		return
	}

	f, matchedNone, ok := h.resolvePartFilters(w, r, teamID)
	if !ok {
		return
	}
	if matchedNone {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	listingIDs, err := h.Queries.GetRefreshableListingsForPartSearch(r.Context(), dbgen.GetRefreshableListingsForPartSearchParams{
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
	if len(listingIDs) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if len(listingIDs) > maxSearchRefreshListings {
		writeError(w, http.StatusBadRequest,
			fmt.Sprintf("too many listings to refresh (%d, max %d) — narrow your search", len(listingIDs), maxSearchRefreshListings),
			"TOO_MANY_LISTINGS")
		return
	}

	ids := make([]string, len(listingIDs))
	for i, id := range listingIDs {
		ids[i] = id.String()
	}
	jobID := h.Worker.Enqueue(worker.JobListingRefresh, teamID.String(), worker.ListingRefreshPayload{
		ListingIDs: ids,
		UserID:     userIDFromContext(r),
	})
	writeJSON(w, http.StatusAccepted, map[string]any{"job_id": jobID, "listing_count": len(ids)})
}
