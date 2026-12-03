package handler

import (
	"net/http"

	"github.com/Yamakaja/partrack/internal/apitypes"
	dbgen "github.com/Yamakaja/partrack/internal/db/gen"
	"github.com/Yamakaja/partrack/internal/objectref"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// GetPartUsage handles GET /api/v1/teams/{teamId}/parts/{partId}/usage
// (viewer+). It answers "where does this team use this part?" across BOMs,
// orders, builds, checkouts, the cart and the caller's lists — the part detail
// page's Usage panel. A global part is visible to every team, but each section
// is filtered to the URL's team, so one team never sees another's usage.
func (h *Handler) GetPartUsage(w http.ResponseWriter, r *http.Request) {
	var teamID, partID, userID pgtype.UUID
	if err := teamID.Scan(chi.URLParam(r, "teamId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid team id", "BAD_REQUEST")
		return
	}
	if err := partID.Scan(chi.URLParam(r, "partId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid part id", "BAD_REQUEST")
		return
	}
	if err := userID.Scan(userIDFromContext(r)); err != nil {
		writeError(w, http.StatusUnauthorized, "not authenticated", "UNAUTHORIZED")
		return
	}
	if _, ok := h.requirePartInTeamOrGlobal(w, r, partID, teamID); !ok {
		return
	}

	ctx := r.Context()
	fail := func() { writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR") }

	bomRows, err := h.Queries.ListPartBOMUsages(ctx, dbgen.ListPartBOMUsagesParams{PartID: partID, TeamID: teamID})
	if err != nil {
		fail()
		return
	}
	orderRows, err := h.Queries.ListPartOrderUsages(ctx, dbgen.ListPartOrderUsagesParams{PartID: partID, TeamID: teamID})
	if err != nil {
		fail()
		return
	}
	buildRows, err := h.Queries.ListPartBuildUsages(ctx, dbgen.ListPartBuildUsagesParams{PartID: partID, TeamID: teamID})
	if err != nil {
		fail()
		return
	}
	checkoutRows, err := h.Queries.ListPartCheckoutUsages(ctx, dbgen.ListPartCheckoutUsagesParams{PartID: partID, TeamID: teamID})
	if err != nil {
		fail()
		return
	}
	cartRows, err := h.Queries.ListPartCartUsages(ctx, dbgen.ListPartCartUsagesParams{PartID: partID, TeamID: teamID})
	if err != nil {
		fail()
		return
	}
	listRows, err := h.Queries.ListPartListUsages(ctx, dbgen.ListPartListUsagesParams{PartID: partID, TeamID: teamID, UserID: userID})
	if err != nil {
		fail()
		return
	}

	resp := apitypes.PartUsage{
		BOMUsages: make([]apitypes.PartBOMUsage, 0, len(bomRows)),
		Orders:    make([]apitypes.PartOrderUsage, 0, len(orderRows)),
		Builds:    make([]apitypes.PartBuildUsage, 0, len(buildRows)),
		Checkouts: make([]apitypes.PartCheckoutUsage, 0, len(checkoutRows)),
		Cart:      make([]apitypes.PartCartUsage, 0, len(cartRows)),
		Lists:     make([]apitypes.PartListUsage, 0, len(listRows)),
	}

	for _, row := range bomRows {
		u := apitypes.PartBOMUsage{
			ProjectID:        row.ProjectID.String(),
			ProjectName:      row.ProjectName,
			ProjectStatus:    row.ProjectStatus,
			RevisionID:       row.RevisionID.String(),
			RevisionLabel:    row.RevisionLabel,
			IsActiveRevision: row.IsActiveRevision,
			Superseded:       row.Superseded,
			LineItemID:       row.LineItemID.String(),
			Designators:      row.ReferenceDesignators,
			QuantityPerBoard: row.Quantity,
			Ignored:          row.Ignored,
			Role:             row.Role,
		}
		if row.Role == "substitute" {
			rank := row.SubstituteRank
			u.SubstituteRank = &rank
			if row.PrimaryPartID.Valid {
				u.PrimaryPart = &apitypes.PartUsageRef{
					ID:          row.PrimaryPartID.String(),
					Mpn:         row.PrimaryPartMpn,
					Description: row.PrimaryPartDescription,
				}
			}
		}
		if row.Superseded {
			resp.Summary.SupersededBOMUsages++
		} else {
			resp.Summary.BOMUsages++
		}
		resp.BOMUsages = append(resp.BOMUsages, u)
	}

	for _, row := range orderRows {
		orderID := row.OrderID.String()
		resp.Orders = append(resp.Orders, apitypes.PartOrderUsage{
			OrderID:          orderID,
			Label:            objectref.OrderLabel(row.DistributorName, row.PurchaseOrderNumber, row.ExternalReference, orderID),
			Status:           row.Status,
			DistributorName:  row.DistributorName,
			Sku:              row.Sku,
			PackagingType:    row.PackagingType,
			CreatedAt:        derefTime(timestamptzString(row.CreatedAt)),
			PlacedAt:         timestamptzString(row.PlacedAt),
			QuantityOrdered:  row.QuantityOrdered,
			QuantityReceived: row.QuantityReceived,
			UnitPrice:        numericString(row.UnitPriceSnapshot),
		})
	}

	for _, row := range buildRows {
		resp.Builds = append(resp.Builds, apitypes.PartBuildUsage{
			BuildID:           row.BuildID.String(),
			Label:             objectref.RevisionLabel(row.ProjectName, row.RevisionLabel),
			Status:            row.Status,
			ProjectID:         row.ProjectID.String(),
			ProjectName:       row.ProjectName,
			RevisionID:        row.RevisionID.String(),
			RevisionLabel:     row.RevisionLabel,
			Boards:            row.Quantity,
			AssembledQuantity: row.AssembledQuantity,
			CreatedAt:         derefTime(timestamptzString(row.CreatedAt)),
			AssembledAt:       timestamptzString(row.AssembledAt),
			QuantityNeeded:    row.QuantityNeeded,
			QuantityReserved:  row.QuantityReserved,
			QuantityConsumed:  row.QuantityConsumed,
			AsSubstitute:      row.AsSubstitute,
		})
	}

	for _, row := range checkoutRows {
		resp.Checkouts = append(resp.Checkouts, apitypes.PartCheckoutUsage{
			CheckoutID:             row.CheckoutID.String(),
			PerformedAt:            derefTime(timestamptzString(row.PerformedAt)),
			PerformedByDisplayName: row.PerformedByDisplayName,
			Reason:                 row.Reason,
			Quantity:               row.Quantity,
		})
	}

	for _, row := range cartRows {
		c := apitypes.PartCartUsage{
			CartLineItemID:  row.CartLineItemID.String(),
			Quantity:        row.Quantity,
			Source:          row.Source,
			DistributorName: row.ListingDistributorName,
			Sku:             row.ListingSku,
			PackagingType:   row.ListingPackagingType,
		}
		if row.ListingID.Valid {
			s := row.ListingID.String()
			c.ListingID = &s
		}
		resp.Cart = append(resp.Cart, c)
	}

	for _, row := range listRows {
		resp.Lists = append(resp.Lists, apitypes.PartListUsage{
			CollectionID: row.CollectionID.String(),
			Name:         row.Name,
			Archived:     row.Archived,
			Shared:       row.Shared,
			IsOwner:      row.IsOwner,
			OwnerName:    row.OwnerName,
			Quantity:     row.Quantity,
			Checked:      row.CheckedAt.Valid,
			CheckedAt:    timestamptzString(row.CheckedAt),
		})
	}

	resp.Summary.Orders = len(resp.Orders)
	resp.Summary.Builds = len(resp.Builds)
	resp.Summary.Checkouts = len(resp.Checkouts)
	resp.Summary.Cart = len(resp.Cart)
	resp.Summary.Lists = len(resp.Lists)

	writeJSON(w, http.StatusOK, resp)
}

// derefTime unwraps a formatted timestamp from a NOT NULL column.
func derefTime(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
