package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	dbgen "github.com/Yamakaja/partrack/internal/db/gen"
	"github.com/jackc/pgx/v5/pgtype"
)

// Per-distributor cart conversion (POST /cart/convert with distributor_ids).
//
// Converting the whole cart at once forces every distributor's order to be
// raised together. A purchaser who places the DigiKey order today and the
// Mouser one next week converts one distributor at a time instead: only the
// items whose listing — chosen by hand or resolved by the sourcing policy —
// comes from a selected distributor become orders, and the rest stay put.

// parseConvertDistributors reads the optional {distributor_ids} body. An absent
// body, or an empty list, means the whole cart. It writes the 400 itself and
// reports false when the body is malformed.
func parseConvertDistributors(w http.ResponseWriter, r *http.Request) (map[string]bool, bool) {
	var body struct {
		DistributorIDs []string `json:"distributor_ids"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return nil, false
	}
	only := make(map[string]bool, len(body.DistributorIDs))
	for _, raw := range body.DistributorIDs {
		var id pgtype.UUID
		if err := id.Scan(strings.TrimSpace(raw)); err != nil {
			writeError(w, http.StatusBadRequest, "invalid distributor id: "+raw, "BAD_REQUEST")
			return nil, false
		}
		only[id.String()] = true
	}
	return only, true
}

// convertSelects reports whether a cart item belongs to the selected
// distributors. An explicitly chosen listing decides by its own distributor;
// otherwise the auto-resolved listing does. An item with neither cannot be
// ordered from anyone, so it is never selected — it stays in the cart, where
// the whole-cart convert will still refuse it.
func convertSelects(only map[string]bool, listingID, listingDistributorID pgtype.UUID, resolved *resolvedListing) bool {
	if listingID.Valid {
		return only[listingDistributorID.String()]
	}
	if resolved == nil {
		return false
	}
	return only[resolved.DistributorID.String()]
}

// holdBuildsWhileShortfallsRemain decides which pending builds a partial convert
// may advance. Cart shortfalls are recomputed from pending builds alone, so
// moving a build to ordered while some of its shortfall is still in the cart
// would silently drop that remainder. Builds therefore stay pending until the
// convert that leaves no shortfall behind.
//
// A held build is linked to the orders this convert raised. That link is what
// makes those orders count while they are still drafts: the shortfall
// recompute treats them as on order (GetUnallocatedOnOrderForParts), and the
// convert that finally advances the build absorbs them as existing orders
// (GetOrdersWithQtyForPart) — both only for orders linked to a pending build.
func holdBuildsWhileShortfallsRemain(ctx context.Context, q *dbgen.Queries, teamID pgtype.UUID,
	pending []dbgen.GetPendingBuildsForTeamCartRow, orderIDs []string,
) ([]dbgen.GetPendingBuildsForTeamCartRow, error) {
	remaining, err := q.GetCartItems(ctx, teamID)
	if err != nil {
		return nil, err
	}
	shortfallLeft := false
	for _, it := range remaining {
		if it.Source == dbgen.CartItemSourceBomShortfall {
			shortfallLeft = true
			break
		}
	}
	if !shortfallLeft {
		return pending, nil
	}
	for _, pb := range pending {
		for _, raw := range orderIDs {
			var orderID pgtype.UUID
			if err := orderID.Scan(raw); err != nil {
				return nil, err
			}
			if err := q.CreateBuildOrder(ctx, dbgen.CreateBuildOrderParams{BuildID: pb.ID, OrderID: orderID}); err != nil {
				return nil, err
			}
		}
	}
	return nil, nil
}
