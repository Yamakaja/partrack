package handler_test

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Yamakaja/partrack/internal/testutil"
)

func TestListCheckouts_Empty(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	userID := testutil.CreateUser(t, testDB, "co-list@example.com", "pw", "CO")
	teamID := testutil.CreateTeam(t, testDB, userID, "viewer", "CO Team")
	token := testutil.CreateSession(t, testDB, userID)

	body, status := testutil.Do(t, testEnv.Server, http.MethodGet,
		fmt.Sprintf("/api/v1/teams/%s/checkouts", teamID), nil, token)
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d: %v", status, body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 0 {
		t.Errorf("expected 0 items, got %d", len(items))
	}
}

func TestCreateCheckout_WithInventory(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	userID := testutil.CreateUser(t, testDB, "co-inv@example.com", "pw", "CO")
	teamID := testutil.CreateTeam(t, testDB, userID, "member", "CO Team")
	partID := testutil.CreatePart(t, testDB, "global", "CO-PART-01", nil)
	entryID := testutil.CreateInventoryEntry(t, testDB, teamID, partID)
	testutil.SetStockQty(t, testDB, entryID, 10)
	token := testutil.CreateSession(t, testDB, userID)

	body, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/checkouts", teamID),
		map[string]any{
			"reason": "Lab use",
			"items":  []any{map[string]any{"part_id": partID, "quantity": 3}},
		}, token)
	if status != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %v", status, body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(items))
	}
	item := items[0].(map[string]any)
	if !item["adjusted"].(bool) {
		t.Error("expected adjusted=true when inventory entry exists")
	}

	// Verify stock deduction.
	var qty int32
	testDB.QueryRow(context.Background(),
		`SELECT quantity_on_hand FROM inventory_entries WHERE id = $1`, entryID,
	).Scan(&qty) //nolint:errcheck
	if qty != 7 {
		t.Errorf("expected stock=7 after checkout of 3, got %d", qty)
	}
}

func TestCreateCheckout_WithoutInventory(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	userID := testutil.CreateUser(t, testDB, "co-noinv@example.com", "pw", "CO")
	teamID := testutil.CreateTeam(t, testDB, userID, "member", "CO Team")
	// Part has no inventory entry in this team.
	partID := testutil.CreatePart(t, testDB, "global", "CO-NOINV-01", nil)
	token := testutil.CreateSession(t, testDB, userID)

	body, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/checkouts", teamID),
		map[string]any{
			"items": []any{map[string]any{"part_id": partID, "quantity": 5}},
		}, token)
	if status != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %v", status, body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(items))
	}
	item := items[0].(map[string]any)
	if item["adjusted"].(bool) {
		t.Error("expected adjusted=false when no inventory entry exists")
	}
}

func TestCreateCheckout_EmptyItems(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	userID := testutil.CreateUser(t, testDB, "co-empty@example.com", "pw", "CO")
	teamID := testutil.CreateTeam(t, testDB, userID, "member", "CO Team")
	token := testutil.CreateSession(t, testDB, userID)

	_, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/checkouts", teamID),
		map[string]any{"items": []any{}}, token)
	if status != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", status)
	}
}

func TestGetCheckout(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	userID := testutil.CreateUser(t, testDB, "co-get@example.com", "pw", "CO")
	teamID := testutil.CreateTeam(t, testDB, userID, "member", "CO Team")
	partID := testutil.CreatePart(t, testDB, "global", "CO-GET-01", nil)
	token := testutil.CreateSession(t, testDB, userID)

	// Create checkout via HTTP.
	created, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/checkouts", teamID),
		map[string]any{
			"reason": "Testing",
			"items":  []any{map[string]any{"part_id": partID, "quantity": 2}},
		}, token)
	if status != http.StatusCreated {
		t.Fatalf("create expected 201, got %d: %v", status, created)
	}
	checkoutID := created["id"].(string)

	body, status := testutil.Do(t, testEnv.Server, http.MethodGet,
		fmt.Sprintf("/api/v1/teams/%s/checkouts/%s", teamID, checkoutID), nil, token)
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d: %v", status, body)
	}
	if body["id"] != checkoutID {
		t.Errorf("expected id=%s, got %v", checkoutID, body["id"])
	}
	if body["reason"] != "Testing" {
		t.Errorf("expected reason=Testing, got %v", body["reason"])
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Errorf("expected 1 item, got %d", len(items))
	}
}

// The detail page names every part, says where it is stored, and shows the
// count correction a checkout applied before withdrawing.
func TestGetCheckout_DetailFields(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	ctx := context.Background()

	userID := testutil.CreateUser(t, testDB, "co-detail@example.com", "pw", "Dana")
	teamID := testutil.CreateTeam(t, testDB, userID, "member", "CO Team")
	token := testutil.CreateSession(t, testDB, userID)

	// Tracked part: 2 recorded, shelved in A1. Checking out 5 with an observed
	// count of 8 reconciles +6 first, then withdraws 5 (leaving 3).
	trackedID := testutil.CreatePart(t, testDB, "global", "CO-DETAIL-01", nil)
	entryID := testutil.CreateInventoryEntry(t, testDB, teamID, trackedID)
	testutil.SetStockQty(t, testDB, entryID, 2)
	var locationID string
	if err := testDB.QueryRow(ctx,
		`INSERT INTO storage_locations (team_id, label) VALUES ($1, 'A1') RETURNING id`, teamID,
	).Scan(&locationID); err != nil {
		t.Fatalf("create storage location: %v", err)
	}
	if _, err := testDB.Exec(ctx,
		`UPDATE inventory_entries SET storage_location_id = $2 WHERE id = $1`, entryID, locationID,
	); err != nil {
		t.Fatalf("assign storage location: %v", err)
	}
	// Untracked part: no inventory entry, so nothing is deducted or stored.
	untrackedID := testutil.CreatePart(t, testDB, "global", "CO-DETAIL-02", nil)

	created, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/checkouts", teamID),
		map[string]any{
			"reason": "Bench repair",
			"items": []any{
				map[string]any{"inventory_entry_id": entryID, "quantity": 5, "reconcile_to": 8},
				map[string]any{"part_id": untrackedID, "quantity": 1},
			},
		}, token)
	if status != http.StatusCreated {
		t.Fatalf("create expected 201, got %d: %v", status, created)
	}
	checkoutID := created["id"].(string)

	body, status := testutil.Do(t, testEnv.Server, http.MethodGet,
		fmt.Sprintf("/api/v1/teams/%s/checkouts/%s", teamID, checkoutID), nil, token)
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d: %v", status, body)
	}
	if body["performed_by_display_name"] != "Dana" {
		t.Errorf("performed_by_display_name = %v, want Dana", body["performed_by_display_name"])
	}
	if label, _ := body["label"].(string); !strings.HasPrefix(label, "Checkout · ") || !strings.HasSuffix(label, " · Bench repair") {
		t.Errorf("label = %q, want the checkout's date-and-reason label", label)
	}

	items, _ := body["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("expected 2 items, got %d: %v", len(items), body["items"])
	}
	// Recorded order: the tracked line first.
	tracked, untracked := items[0].(map[string]any), items[1].(map[string]any)

	if tracked["part_id"] != trackedID || tracked["part_mpn"] != "CO-DETAIL-01" {
		t.Errorf("tracked part = %v / %v", tracked["part_id"], tracked["part_mpn"])
	}
	if tracked["part_lifecycle_status"] != "active" {
		t.Errorf("part_lifecycle_status = %v, want active", tracked["part_lifecycle_status"])
	}
	if tracked["id"] == nil || tracked["id"] == "" {
		t.Error("line item has no id")
	}
	if tracked["inventory_entry_id"] != entryID {
		t.Errorf("inventory_entry_id = %v, want %s", tracked["inventory_entry_id"], entryID)
	}
	if tracked["storage_location_id"] != locationID || tracked["storage_location_label"] != "A1" {
		t.Errorf("storage = %v / %v, want %s / A1", tracked["storage_location_id"], tracked["storage_location_label"], locationID)
	}
	if tracked["stock_adjustment_id"] == nil {
		t.Error("tracked line has no stock_adjustment_id")
	}
	if tracked["reconcile_to"] != float64(8) || tracked["reconcile_delta"] != float64(6) {
		t.Errorf("reconcile = to %v delta %v, want to 8 delta 6", tracked["reconcile_to"], tracked["reconcile_delta"])
	}

	// Untracked: identity present, everything ledger- or storage-related
	// present-and-null.
	if untracked["part_mpn"] != "CO-DETAIL-02" {
		t.Errorf("untracked part_mpn = %v", untracked["part_mpn"])
	}
	for _, key := range []string{"inventory_entry_id", "storage_location_id", "storage_location_label", "stock_adjustment_id", "reconcile_to", "reconcile_delta"} {
		v, present := untracked[key]
		if !present || v != nil {
			t.Errorf("untracked %s = %v (present=%v), want present and null", key, v, present)
		}
	}

	// Later stock movement must not change the reconciled count reported.
	testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/checkouts", teamID),
		map[string]any{"items": []any{map[string]any{"inventory_entry_id": entryID, "quantity": 2}}}, token)
	body, _ = testutil.Do(t, testEnv.Server, http.MethodGet,
		fmt.Sprintf("/api/v1/teams/%s/checkouts/%s", teamID, checkoutID), nil, token)
	items, _ = body["items"].([]any)
	if got := items[0].(map[string]any)["reconcile_to"]; got != float64(8) {
		t.Errorf("after a later checkout, reconcile_to = %v, want 8", got)
	}
}

// A checkout without a reconciliation reports none, even when the same user
// made a manual adjustment to the entry at another time.
func TestGetCheckout_NoReconcile(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	userID := testutil.CreateUser(t, testDB, "co-norec@example.com", "pw", "CO")
	teamID := testutil.CreateTeam(t, testDB, userID, "member", "CO Team")
	token := testutil.CreateSession(t, testDB, userID)
	partID := testutil.CreatePart(t, testDB, "global", "CO-NOREC-01", nil)
	entryID := testutil.CreateInventoryEntry(t, testDB, teamID, partID)

	if _, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/inventory/%s/adjustments", teamID, entryID),
		map[string]any{"delta": 10, "reason": "Counted"}, token); status >= 300 {
		t.Fatalf("manual adjustment: got %d", status)
	}
	created, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/checkouts", teamID),
		map[string]any{"items": []any{map[string]any{"inventory_entry_id": entryID, "quantity": 4}}}, token)
	if status != http.StatusCreated {
		t.Fatalf("create expected 201, got %d: %v", status, created)
	}

	body, status := testutil.Do(t, testEnv.Server, http.MethodGet,
		fmt.Sprintf("/api/v1/teams/%s/checkouts/%s", teamID, created["id"]), nil, token)
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d: %v", status, body)
	}
	item := body["items"].([]any)[0].(map[string]any)
	if item["reconcile_to"] != nil || item["reconcile_delta"] != nil {
		t.Errorf("reconcile = to %v delta %v, want both null", item["reconcile_to"], item["reconcile_delta"])
	}
	if label, _ := body["label"].(string); !strings.HasSuffix(label, " · 1 item") {
		t.Errorf("label = %q, want it to fall back to the item count", label)
	}
}

// One team cannot read another team's checkout by id — through its own team
// path (404) or the other team's path (403, not a member).
func TestGetCheckout_CrossTeam(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	ownerID := testutil.CreateUser(t, testDB, "co-owner@example.com", "pw", "Owner")
	ownerTeam := testutil.CreateTeam(t, testDB, ownerID, "member", "Owner Team")
	ownerToken := testutil.CreateSession(t, testDB, ownerID)
	partID := testutil.CreatePart(t, testDB, "global", "CO-XTEAM-01", nil)

	created, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/checkouts", ownerTeam),
		map[string]any{"reason": "Private", "items": []any{map[string]any{"part_id": partID, "quantity": 1}}},
		ownerToken)
	if status != http.StatusCreated {
		t.Fatalf("create expected 201, got %d: %v", status, created)
	}
	checkoutID := created["id"].(string)

	otherID := testutil.CreateUser(t, testDB, "co-other@example.com", "pw", "Other")
	otherTeam := testutil.CreateTeam(t, testDB, otherID, "member", "Other Team")
	otherToken := testutil.CreateSession(t, testDB, otherID)

	if body, status := testutil.Do(t, testEnv.Server, http.MethodGet,
		fmt.Sprintf("/api/v1/teams/%s/checkouts/%s", otherTeam, checkoutID), nil, otherToken); status != http.StatusNotFound {
		t.Errorf("foreign checkout via own team: expected 404, got %d: %v", status, body)
	}
	if body, status := testutil.Do(t, testEnv.Server, http.MethodGet,
		fmt.Sprintf("/api/v1/teams/%s/checkouts/%s", ownerTeam, checkoutID), nil, otherToken); status != http.StatusForbidden {
		t.Errorf("foreign checkout via its team: expected 403, got %d: %v", status, body)
	}
}
