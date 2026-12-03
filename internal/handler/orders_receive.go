package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/Yamakaja/partrack/internal/activity"
	dbgen "github.com/Yamakaja/partrack/internal/db/gen"
	"github.com/Yamakaja/partrack/internal/middleware"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// allocationBreakdownItem is how much of one receipt went to one linked build.
type allocationBreakdownItem struct {
	BuildID   string `json:"build_id"`
	Allocated int32  `json:"allocated"`
}

// lineReceipt is what booking a quantity against one order line did.
type lineReceipt struct {
	LineItemID          string                    `json:"line_item_id"`
	PartID              string                    `json:"part_id"`
	Received            int32                     `json:"received"`          // this receipt
	QuantityOrdered     int32                     `json:"quantity_ordered"`  // on the line
	QuantityReceived    int32                     `json:"quantity_received"` // on the line, cumulative
	NewQuantityOnHand   int32                     `json:"new_quantity_on_hand"`
	AllocationBreakdown []allocationBreakdownItem `json:"allocation_breakdown"`

	allocatedBuilds []pgtype.UUID
}

// receiveOrderLine books qty against one order line inside the caller's
// transaction: it bumps the line's quantity_received, writes the receipt to the
// stock ledger, and hands the received units to the order's linked builds in
// order (US-B7, US-B8), the remainder staying general stock. Order status and
// build readiness are the caller's, since a bulk receipt settles them once.
func receiveOrderLine(ctx context.Context, qtx *dbgen.Queries, orderID, lineItemID, partID, entryID, userID pgtype.UUID,
	qty int32, linkedBuildIDs []pgtype.UUID,
) (lineReceipt, error) {
	updated, err := qtx.ReceiveOrderLineItem(ctx, dbgen.ReceiveOrderLineItemParams{
		ID:               lineItemID,
		QuantityReceived: qty,
	})
	if err != nil {
		return lineReceipt{}, err
	}

	reason := fmt.Sprintf("Received from order %s", orderID.String())
	adj, err := qtx.CreateOrderStockAdjustment(ctx, dbgen.CreateOrderStockAdjustmentParams{
		InventoryEntryID: entryID,
		Delta:            qty,
		Reason:           &reason,
		CreatedBy:        userID,
		OrderLineItemID:  lineItemID,
	})
	if err != nil {
		return lineReceipt{}, err
	}

	out := lineReceipt{
		LineItemID:          updated.ID.String(),
		PartID:              partID.String(),
		Received:            qty,
		QuantityOrdered:     updated.QuantityOrdered,
		QuantityReceived:    updated.QuantityReceived,
		NewQuantityOnHand:   adj.NewQuantityOnHand,
		AllocationBreakdown: []allocationBreakdownItem{},
	}

	// Fetch all allocations for (order, part) once, then distribute in order.
	allocs, err := qtx.GetLinkedBuildAllocationsForOrderPart(ctx, dbgen.GetLinkedBuildAllocationsForOrderPartParams{
		OrderID: orderID,
		PartID:  partID,
	})
	if err != nil {
		return lineReceipt{}, err
	}
	allocByBuild := make(map[string]dbgen.GetLinkedBuildAllocationsForOrderPartRow, len(allocs))
	for _, a := range allocs {
		allocByBuild[a.BuildID.String()] = a
	}

	remaining := qty
	for _, bid := range linkedBuildIDs {
		if remaining <= 0 {
			break
		}
		a, ok := allocByBuild[bid.String()]
		if !ok {
			continue
		}
		stillNeeded := a.QuantityNeeded - a.QuantityReserved - a.QuantityReceived
		if stillNeeded <= 0 {
			continue
		}
		allocate := min(remaining, stillNeeded)
		if err := qtx.IncrementBuildPartAllocationReceived(ctx, dbgen.IncrementBuildPartAllocationReceivedParams{
			BuildID:          bid,
			PartID:           partID,
			QuantityReceived: allocate,
		}); err != nil {
			return lineReceipt{}, err
		}
		remaining -= allocate
		out.AllocationBreakdown = append(out.AllocationBreakdown, allocationBreakdownItem{
			BuildID: bid.String(), Allocated: allocate,
		})
		out.allocatedBuilds = append(out.allocatedBuilds, bid)
	}
	return out, nil
}

// ReceiveOrder handles POST /api/v1/teams/{teamId}/orders/{orderId}/receive —
// receiving a whole delivery in one call.
//
// Body (optional): {items: [{line_item_id, quantity_received}]}. Without items,
// every line's outstanding quantity (ordered − received) is received. All lines
// are booked in one transaction, so a failure leaves the order as it was. A part
// with no inventory entry gets a zero-quantity one first — unlike the per-line
// endpoint, which refuses — since a delivery is exactly when a part becomes
// relevant to the team.
func (h *Handler) ReceiveOrder(w http.ResponseWriter, r *http.Request) {
	var teamID, orderID pgtype.UUID
	if err := teamID.Scan(chi.URLParam(r, "teamId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid team id", "BAD_REQUEST")
		return
	}
	if err := orderID.Scan(chi.URLParam(r, "orderId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid order id", "BAD_REQUEST")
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

	var body struct {
		Items []struct {
			LineItemID       string `json:"line_item_id"`
			QuantityReceived int32  `json:"quantity_received"`
		} `json:"items"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}

	ctx := r.Context()
	order, err := h.Queries.GetOrder(ctx, dbgen.GetOrderParams{ID: orderID, TeamID: teamID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "order not found", "NOT_FOUND")
			return
		}
		serverError(w, r, err)
		return
	}
	if order.Status != dbgen.OrderStatusPlaced && order.Status != dbgen.OrderStatusPartiallyReceived {
		writeError(w, http.StatusConflict,
			"order must be in placed or partially_received status to receive items", "ORDER_NOT_RECEIVABLE")
		return
	}

	lines, err := h.Queries.GetOrderLineItems(ctx, orderID)
	if err != nil {
		serverError(w, r, err)
		return
	}

	// The plan, in the order's own line order: line id → quantity to book.
	plan := make(map[string]int32, len(lines))
	if len(body.Items) == 0 {
		for _, li := range lines {
			if out := li.QuantityOrdered - li.QuantityReceived; out > 0 {
				plan[li.ID.String()] = out
			}
		}
		if len(plan) == 0 {
			writeError(w, http.StatusConflict, "every line on this order is already fully received", "NOTHING_TO_RECEIVE")
			return
		}
	} else {
		onOrder := make(map[string]bool, len(lines))
		for _, li := range lines {
			onOrder[li.ID.String()] = true
		}
		for _, it := range body.Items {
			var id pgtype.UUID
			if err := id.Scan(it.LineItemID); err != nil || !onOrder[id.String()] {
				writeError(w, http.StatusNotFound, "line item "+it.LineItemID+" is not on this order", "NOT_FOUND")
				return
			}
			if it.QuantityReceived <= 0 {
				writeError(w, http.StatusBadRequest, "quantity_received must be positive", "BAD_REQUEST")
				return
			}
			plan[id.String()] += it.QuantityReceived
		}
	}

	tx, err := h.DB.Begin(ctx)
	if err != nil {
		serverError(w, r, err)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	qtx := h.Queries.WithTx(tx)

	linkedBuildIDs, err := qtx.GetLinkedBuildIDsForOrder(ctx, orderID)
	if err != nil {
		serverError(w, r, err)
		return
	}

	receipts := make([]lineReceipt, 0, len(plan))
	entryByPart := map[string]string{}
	toCheck := map[string]pgtype.UUID{}
	for _, li := range lines {
		qty, ok := plan[li.ID.String()]
		if !ok {
			continue
		}
		entry, err := qtx.GetInventoryEntryByPartID(ctx, dbgen.GetInventoryEntryByPartIDParams{TeamID: teamID, PartID: li.PartID})
		var entryID pgtype.UUID
		switch {
		case err == nil:
			entryID = entry.ID
		case errors.Is(err, pgx.ErrNoRows):
			created, err := qtx.CreateInventoryEntry(ctx, dbgen.CreateInventoryEntryParams{TeamID: teamID, PartID: li.PartID})
			if err != nil {
				serverError(w, r, err)
				return
			}
			entryID = created.ID
		default:
			serverError(w, r, err)
			return
		}
		receipt, err := receiveOrderLine(ctx, qtx, orderID, li.ID, li.PartID, entryID, userID, qty, linkedBuildIDs)
		if err != nil {
			serverError(w, r, err)
			return
		}
		receipts = append(receipts, receipt)
		entryByPart[li.PartID.String()] = entryID.String()
		for _, bid := range receipt.allocatedBuilds {
			toCheck[bid.String()] = bid
		}
	}

	receiptStatus, err := qtx.GetOrderReceiptStatus(ctx, orderID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	newStatus := dbgen.OrderStatusPartiallyReceived
	if receiptStatus.Total > 0 && receiptStatus.FullyReceived == receiptStatus.Total {
		newStatus = dbgen.OrderStatusReceived
	}
	if err := qtx.TransitionOrderStatus(ctx, dbgen.TransitionOrderStatusParams{ID: orderID, Status: newStatus}); err != nil {
		serverError(w, r, err)
		return
	}

	readyBuildIDs := []string{}
	for _, bid := range toCheck {
		isReady, err := qtx.CheckBuildReadiness(ctx, bid)
		if err != nil {
			serverError(w, r, err)
			return
		}
		if !isReady {
			continue
		}
		if err := qtx.UpdateBuildStatus(ctx, dbgen.UpdateBuildStatusParams{ID: bid, Status: "ready", TeamID: teamID}); err != nil {
			serverError(w, r, err)
			return
		}
		readyBuildIDs = append(readyBuildIDs, bid.String())
	}

	if err := tx.Commit(ctx); err != nil {
		serverError(w, r, err)
		return
	}

	h.publishEvent(r, "order_changed", teamID.String(), map[string]string{"order_id": orderID.String()})
	for partID, entryID := range entryByPart {
		h.publishEvent(r, "inventory_changed", teamID.String(), map[string]string{"part_id": partID, "entry_id": entryID})
	}
	for _, bid := range readyBuildIDs {
		h.publishEvent(r, "build_changed", teamID.String(), map[string]string{"build_id": bid})
	}

	orderRefLabel := h.orderLabel(ctx, orderID, teamID)
	for _, rc := range receipts {
		var partID pgtype.UUID
		_ = partID.Scan(rc.PartID)
		h.record(r, activity.Event{
			TeamID:  teamID,
			Action:  "order.item_received",
			Feed:    activity.FeedTeam,
			Subject: &activity.Ref{Type: "order", ID: orderID.String(), Label: orderRefLabel},
			Refs: map[string]activity.Ref{
				"part": {Type: "part", ID: rc.PartID, Label: h.partLabel(ctx, partID)},
			},
			Values:  map[string]any{"qty": rc.Received},
			Summary: fmt.Sprintf("Received %d unit(s) on an order", rc.Received),
		})
	}
	if newStatus == dbgen.OrderStatusReceived {
		h.record(r, activity.Event{
			TeamID:  teamID,
			Action:  "order.received",
			Feed:    activity.FeedTeam,
			Subject: &activity.Ref{Type: "order", ID: orderID.String(), Label: orderRefLabel},
			Values:  map[string]any{"lines": receiptStatus.Total},
			Summary: fmt.Sprintf("Received all %d line(s) on an order", receiptStatus.Total),
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"order_id":        orderID.String(),
		"order_status":    string(newStatus),
		"lines":           receipts,
		"ready_build_ids": readyBuildIDs,
	})
}
