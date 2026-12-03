package handler_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/Yamakaja/partrack/internal/testutil"
)

// distributorIDByAPIType looks up a seeded distributor.
func distributorIDByAPIType(t *testing.T, apiType string) string {
	t.Helper()
	var id string
	if err := testDB.QueryRow(context.Background(),
		`SELECT id FROM distributors WHERE api_type = $1`, apiType).Scan(&id); err != nil {
		t.Fatalf("distributor %s: %v", apiType, err)
	}
	return id
}

// TestConvertCart_PerDistributor converts a two-distributor cart one
// distributor at a time. The first convert must leave the other distributor's
// item in the cart and the build pending (advancing it would drop the remaining
// shortfall); the second, which empties the shortfalls, links the build to both
// orders.
func TestConvertCart_PerDistributor(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	userID := testutil.CreateUser(t, testDB, "cart-perdist@example.com", "pw", "Cart")
	teamID := testutil.CreateTeam(t, testDB, userID, "purchaser", "Cart Team")
	token := testutil.CreateSession(t, testDB, userID)

	testDist := testutil.GetTestDistributorID(t, testDB)
	mouser := distributorIDByAPIType(t, "mouser")
	testutil.EnableDistributor(t, testDB, teamID, testDist)
	if _, err := testDB.Exec(context.Background(),
		`INSERT INTO distributor_configs (team_id, distributor_id, enabled, preferred) VALUES ($1, $2, TRUE, FALSE)`,
		teamID, mouser); err != nil {
		t.Fatalf("enable mouser: %v", err)
	}

	partA := testutil.CreatePart(t, testDB, "global", "PERDIST-A", nil)
	partB := testutil.CreatePart(t, testDB, "global", "PERDIST-B", nil)
	testutil.CreateListing(t, testDB, partA, testDist, "PERDIST-A-SKU")
	testutil.CreateListing(t, testDB, partB, mouser, "PERDIST-B-SKU")

	projectID := testutil.CreateProject(t, testDB, teamID, userID, "PerDist-PCB")
	revID := testutil.CreateRevision(t, testDB, projectID, userID, "v1")
	for _, l := range []struct {
		refdes string
		part   string
	}{{"R1", partA}, {"U1", partB}} {
		item := testutil.CreateBOMLineItem(t, testDB, revID, l.refdes, 2)
		testutil.ResolveBOMLineItem(t, testDB, item, l.part)
	}

	created, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/builds", teamID),
		map[string]any{"project_id": projectID, "bom_revision_id": revID, "quantity": 3}, token)
	if status != http.StatusCreated {
		t.Fatalf("create build: %d %v", status, created)
	}
	buildID := created["id"].(string)
	testutil.WaitForBuildSelections(t, testEnv.Server, teamID, buildID, token)
	if body, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/builds/%s/submit", teamID, buildID), nil, token); status != http.StatusOK {
		t.Fatalf("submit: %d %v", status, body)
	}

	convert := func(dists ...string) (map[string]any, int) {
		return testutil.Do(t, testEnv.Server, http.MethodPost,
			fmt.Sprintf("/api/v1/teams/%s/cart/convert", teamID),
			map[string]any{"distributor_ids": dists}, token)
	}
	cartCount := func() int {
		body, _ := testutil.Do(t, testEnv.Server, http.MethodGet,
			fmt.Sprintf("/api/v1/teams/%s/cart", teamID), nil, token)
		items, _ := body["items"].([]any)
		return len(items)
	}
	buildStatus := func() string {
		body, _ := testutil.Do(t, testEnv.Server, http.MethodGet,
			fmt.Sprintf("/api/v1/teams/%s/builds/%s", teamID, buildID), nil, token)
		s, _ := body["status"].(string)
		return s
	}

	if n := cartCount(); n != 2 {
		t.Fatalf("cart after submit: %d items, want 2", n)
	}

	// A distributor nothing in the cart comes from converts nothing.
	if body, status := convert(distributorIDByAPIType(t, "lcsc")); status != http.StatusUnprocessableEntity ||
		body["code"] != "NOTHING_TO_CONVERT" {
		t.Errorf("convert lcsc: %d %v, want 422 NOTHING_TO_CONVERT", status, body)
	}
	if body, status := convert("not-a-uuid"); status != http.StatusBadRequest {
		t.Errorf("convert bad id: %d %v, want 400", status, body)
	}

	body, status := convert(testDist)
	if status != http.StatusOK {
		t.Fatalf("convert test distributor: %d %v", status, body)
	}
	if ids, _ := body["order_ids"].([]any); len(ids) != 1 {
		t.Fatalf("first convert: %d orders, want 1: %v", len(ids), body)
	}
	if n := cartCount(); n != 1 {
		t.Errorf("cart after first convert: %d items, want the Mouser item left", n)
	}
	if s := buildStatus(); s != "pending" {
		t.Errorf("build after partial convert: %q, want pending while a shortfall remains", s)
	}

	// A shortfall recompute while the first order is still a draft must not
	// put its part back: the order counts because it is linked to the build.
	recompute := func() {
		if body, status := testutil.Do(t, testEnv.Server, http.MethodPut,
			fmt.Sprintf("/api/v1/teams/%s/builds/%s/excluded-designators", teamID, buildID),
			map[string]any{"designators": []string{}}, token); status >= 300 {
			t.Fatalf("recompute via excluded-designators: %d %v", status, body)
		}
	}
	recompute()
	if n := cartCount(); n != 1 {
		t.Errorf("cart after recompute: %d items, want 1 (the draft order covers the other)", n)
	}

	// Cancelling that order puts its shortfall back; converting again restores
	// the split.
	firstOrder := body["order_ids"].([]any)[0].(string)
	if body, status := testutil.Do(t, testEnv.Server, http.MethodDelete,
		fmt.Sprintf("/api/v1/teams/%s/orders/%s", teamID, firstOrder), nil, token); status != http.StatusNoContent {
		t.Fatalf("cancel order: %d %v", status, body)
	}
	if n := cartCount(); n != 2 {
		t.Errorf("cart after cancelling the partial order: %d items, want 2", n)
	}
	if body, status := convert(testDist); status != http.StatusOK {
		t.Fatalf("re-convert test distributor: %d %v", status, body)
	}

	body, status = convert(mouser)
	if status != http.StatusOK {
		t.Fatalf("convert mouser: %d %v", status, body)
	}
	if n := cartCount(); n != 0 {
		t.Errorf("cart after second convert: %d items, want empty", n)
	}
	if s := buildStatus(); s != "ordered" {
		t.Errorf("build after last convert: %q, want ordered", s)
	}
	var linked int
	if err := testDB.QueryRow(context.Background(),
		`SELECT count(*) FROM build_orders WHERE build_id = $1`, buildID).Scan(&linked); err != nil {
		t.Fatalf("count build_orders: %v", err)
	}
	if linked != 2 {
		t.Errorf("build linked to %d orders, want both", linked)
	}
}
