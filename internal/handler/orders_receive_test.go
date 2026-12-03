package handler_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/Yamakaja/partrack/internal/testutil"
)

// TestReceiveOrder_Bulk receives a whole delivery in one call: a partial first
// receipt of one line, then everything still outstanding. It covers the
// auto-created inventory entry, allocation to a linked build, and the order and
// build transitions.
func TestReceiveOrder_Bulk(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	userID := testutil.CreateUser(t, testDB, "ord-bulk@example.com", "pw", "Ord")
	teamID := testutil.CreateTeam(t, testDB, userID, "purchaser", "Ord Team")
	token := testutil.CreateSession(t, testDB, userID)
	distID := testutil.GetTestDistributorID(t, testDB)

	partA := testutil.CreatePart(t, testDB, "global", "BULK-A", nil)
	partB := testutil.CreatePart(t, testDB, "global", "BULK-B", nil)
	listA := testutil.CreateListing(t, testDB, partA, distID, "BULK-A-SKU")
	listB := testutil.CreateListing(t, testDB, partB, distID, "BULK-B-SKU")
	testutil.CreateInventoryEntry(t, testDB, teamID, partA) // partB has none yet

	orderID := testutil.CreateOrder(t, testDB, teamID, distID, userID)
	lineA := testutil.CreateOrderLineItem(t, testDB, orderID, listA, 10)
	testutil.CreateOrderLineItem(t, testDB, orderID, listB, 4)

	projectID := testutil.CreateProject(t, testDB, teamID, userID, "Bulk-PCB")
	revID := testutil.CreateRevision(t, testDB, projectID, userID, "v1")
	buildID := testutil.CreateBuild(t, testDB, projectID, revID, teamID, userID, 1, "ordered")
	testutil.CreateBuildPartAllocation(t, testDB, buildID, partA, 6, 0, 0)
	testutil.CreateBuildPartAllocation(t, testDB, buildID, partB, 4, 0, 0)
	testutil.LinkBuildToOrder(t, testDB, buildID, orderID)

	receive := func(body any) (map[string]any, int) {
		return testutil.Do(t, testEnv.Server, http.MethodPost,
			fmt.Sprintf("/api/v1/teams/%s/orders/%s/receive", teamID, orderID), body, token)
	}

	// Not placed yet.
	if body, status := receive(nil); status != http.StatusConflict || body["code"] != "ORDER_NOT_RECEIVABLE" {
		t.Fatalf("receive draft: %d %v, want 409 ORDER_NOT_RECEIVABLE", status, body)
	}
	testutil.PlaceOrder(t, testDB, orderID)

	// A line that is not on the order is rejected, and nothing is booked.
	if _, status := receive(map[string]any{"items": []map[string]any{
		{"line_item_id": lineA, "quantity_received": 1},
		{"line_item_id": "01a23c92-0000-7000-8000-000000000000", "quantity_received": 1},
	}}); status != http.StatusNotFound {
		t.Fatalf("receive foreign line: %d, want 404", status)
	}

	// Part of one line.
	body, status := receive(map[string]any{"items": []map[string]any{
		{"line_item_id": lineA, "quantity_received": 3},
	}})
	if status != http.StatusOK {
		t.Fatalf("partial receive: %d %v", status, body)
	}
	if body["order_status"] != "partially_received" {
		t.Errorf("order_status = %v, want partially_received", body["order_status"])
	}
	if lines, _ := body["lines"].([]any); len(lines) != 1 {
		t.Errorf("partial receive reported %d lines, want 1", len(lines))
	}

	// Everything outstanding: 7 of A, 4 of B.
	body, status = receive(nil)
	if status != http.StatusOK {
		t.Fatalf("receive rest: %d %v", status, body)
	}
	if body["order_status"] != "received" {
		t.Errorf("order_status = %v, want received", body["order_status"])
	}
	lines, _ := body["lines"].([]any)
	if len(lines) != 2 {
		t.Fatalf("receive rest reported %d lines, want 2: %v", len(lines), body)
	}
	got := map[string]float64{}
	for _, l := range lines {
		m := l.(map[string]any)
		got[m["part_id"].(string)] = m["received"].(float64)
	}
	if got[partA] != 7 || got[partB] != 4 {
		t.Errorf("received per part = %v, want A:7 B:4", got)
	}
	if ready, _ := body["ready_build_ids"].([]any); len(ready) != 1 || ready[0] != buildID {
		t.Errorf("ready_build_ids = %v, want [%s]", body["ready_build_ids"], buildID)
	}

	var qtyA, qtyB int32
	if err := testDB.QueryRow(context.Background(),
		`SELECT
		   (SELECT quantity_on_hand FROM inventory_entries WHERE team_id = $1 AND part_id = $2),
		   (SELECT quantity_on_hand FROM inventory_entries WHERE team_id = $1 AND part_id = $3)`,
		teamID, partA, partB).Scan(&qtyA, &qtyB); err != nil {
		t.Fatalf("stock: %v", err)
	}
	if qtyA != 10 || qtyB != 4 {
		t.Errorf("stock A=%d B=%d, want 10 and 4 (B's entry auto-created)", qtyA, qtyB)
	}
	var buildStatus string
	testDB.QueryRow(context.Background(), `SELECT status FROM builds WHERE id = $1`, buildID).Scan(&buildStatus) //nolint:errcheck
	if buildStatus != "ready" {
		t.Errorf("build status = %s, want ready", buildStatus)
	}

	// Nothing left.
	if body, status := receive(nil); status != http.StatusConflict {
		t.Errorf("receive a received order: %d %v, want 409", status, body)
	}
}
