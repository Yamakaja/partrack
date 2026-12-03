package handler

import (
	"context"

	"github.com/Yamakaja/partrack/internal/activity"
	dbgen "github.com/Yamakaja/partrack/internal/db/gen"
	"github.com/Yamakaja/partrack/internal/objectref"
	"github.com/jackc/pgx/v5/pgtype"
)

// Resolvers for the snapshot labels carried on activity-log subjects, so the
// feed reads "Cancelled DigiKey #PO-1042" rather than "Cancelled the order".
// Formatting lives in internal/objectref so every call site — the feed, note
// chips, the object-refs endpoint — agrees on how an entity is named.
//
// Each is a single indexed read on the write path, run after the operation's
// transaction has committed. A lookup failure yields "" rather than an error:
// logging must never fail the thing it logs, and the frontend degrades to its
// generic wording.

func (h *Handler) partLabel(ctx context.Context, partID pgtype.UUID) string {
	row, err := h.Queries.GetPartLabelFields(ctx, partID)
	if err != nil {
		return ""
	}
	return objectref.PartLabel(row.Mpn, row.ShortDescription, row.Description)
}

func (h *Handler) orderLabel(ctx context.Context, orderID, teamID pgtype.UUID) string {
	row, err := h.Queries.GetOrderLabelFields(ctx, dbgen.GetOrderLabelFieldsParams{
		ID:     orderID,
		TeamID: teamID,
	})
	if err != nil {
		return ""
	}
	return objectref.OrderLabel(row.DistributorName, row.PurchaseOrderNumber, row.ExternalReference, orderID.String())
}

func (h *Handler) storageLabel(ctx context.Context, locationID, teamID pgtype.UUID) string {
	rows, err := h.Queries.GetStorageLocationsByIDs(ctx, dbgen.GetStorageLocationsByIDsParams{
		TeamID: teamID,
		Ids:    []pgtype.UUID{locationID},
	})
	if err != nil || len(rows) == 0 {
		return ""
	}
	return rows[0].Label
}

func (h *Handler) buildLabel(ctx context.Context, buildID, teamID pgtype.UUID) string {
	row, err := h.Queries.GetBuildLabelFields(ctx, dbgen.GetBuildLabelFieldsParams{
		ID:     buildID,
		TeamID: teamID,
	})
	if err != nil {
		return ""
	}
	return objectref.RevisionLabel(row.ProjectName, row.BomRevisionLabel)
}

// kittingBuildRef is the build a kitting session is picking for, as an activity
// ref. The session row already carries the label fields, so it costs no read.
func kittingBuildRef(ks *dbgen.GetKittingSessionRow) map[string]activity.Ref {
	return map[string]activity.Ref{"build": {
		Type:  "build",
		ID:    ks.BuildID.String(),
		Label: objectref.RevisionLabel(ks.ProjectName, ks.BomRevisionLabel),
	}}
}
