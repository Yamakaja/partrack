package handler_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/Yamakaja/partrack/internal/apitypes"
	"github.com/Yamakaja/partrack/internal/testutil"
)

// usageSeed holds the ids seedPrimaryUsage created: a project whose active
// revision uses the part as primary (with a superseded revision that also does),
// an order line, an assembled build that consumed it, a checkout, a cart line,
// and a list owned by the seeding user.
type usageSeed struct {
	projectID, activeRevID, oldRevID, orderID, buildID, checkoutID, cartItemID, listID string
}

func seedPrimaryUsage(t *testing.T, teamID, userID, partID, distID, projectName string) usageSeed {
	t.Helper()
	ctx := context.Background()
	var s usageSeed

	s.projectID = testutil.CreateProject(t, testDB, teamID, userID, projectName)
	s.oldRevID = testutil.CreateRevision(t, testDB, s.projectID, userID, "A")
	oldLine := testutil.CreateBOMLineItem(t, testDB, s.oldRevID, "R1", 1)
	testutil.ResolveBOMLineItem(t, testDB, oldLine, partID)
	s.activeRevID = testutil.CreateRevision(t, testDB, s.projectID, userID, "B")
	line := testutil.CreateBOMLineItem(t, testDB, s.activeRevID, "R1, R2", 2)
	testutil.ResolveBOMLineItem(t, testDB, line, partID)
	testutil.SetActiveBOM(t, testDB, s.projectID, s.activeRevID)

	listing := testutil.CreateListing(t, testDB, partID, distID, "SKU-"+projectName)
	s.orderID = testutil.CreateOrder(t, testDB, teamID, distID, userID)
	testutil.CreateOrderLineItem(t, testDB, s.orderID, listing, 10)

	entryID := testutil.CreateInventoryEntry(t, testDB, teamID, partID)
	s.buildID = testutil.CreateBuild(t, testDB, s.projectID, s.activeRevID, teamID, userID, 2, "assembled")
	testutil.CreateBuildPartAllocation(t, testDB, s.buildID, partID, 4, 0, 0)
	if _, err := testDB.Exec(ctx,
		`INSERT INTO stock_adjustments (inventory_entry_id, delta, created_by, build_id) VALUES ($1, -4, $2, $3)`,
		entryID, userID, s.buildID); err != nil {
		t.Fatal(err)
	}

	if err := testDB.QueryRow(ctx,
		`INSERT INTO general_checkouts (team_id, reason, performed_by) VALUES ($1, 'bench repair', $2) RETURNING id`,
		teamID, userID).Scan(&s.checkoutID); err != nil {
		t.Fatal(err)
	}
	if _, err := testDB.Exec(ctx,
		`INSERT INTO general_checkout_line_items (general_checkout_id, part_id, quantity) VALUES ($1, $2, 2)`,
		s.checkoutID, partID); err != nil {
		t.Fatal(err)
	}

	var cartID string
	if err := testDB.QueryRow(ctx,
		`INSERT INTO shopping_carts (team_id) VALUES ($1) RETURNING id`, teamID).Scan(&cartID); err != nil {
		t.Fatal(err)
	}
	if err := testDB.QueryRow(ctx,
		`INSERT INTO cart_line_items (shopping_cart_id, part_id, quantity, listing_id, source)
		 VALUES ($1, $2, 7, $3, 'manual') RETURNING id`,
		cartID, partID, listing).Scan(&s.cartItemID); err != nil {
		t.Fatal(err)
	}

	s.listID = seedList(t, teamID, userID, partID, projectName+" pile")
	return s
}

func seedList(t *testing.T, teamID, userID, partID, name string) string {
	t.Helper()
	ctx := context.Background()
	var id string
	if err := testDB.QueryRow(ctx,
		`INSERT INTO part_collections (user_id, team_id, name) VALUES ($1, $2, $3) RETURNING id`,
		userID, teamID, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := testDB.Exec(ctx,
		`INSERT INTO part_collection_items (collection_id, part_id, quantity, checked_at) VALUES ($1, $2, 3, NOW())`,
		id, partID); err != nil {
		t.Fatal(err)
	}
	return id
}

func getPartUsage(t *testing.T, teamID, partID, token string) (apitypes.PartUsage, int) {
	t.Helper()
	resp := testutil.DoRaw(t, testEnv.Server, http.MethodGet,
		fmt.Sprintf("/api/v1/teams/%s/parts/%s/usage", teamID, partID), nil, token)
	defer resp.Body.Close()
	var u apitypes.PartUsage
	if resp.StatusCode == http.StatusOK {
		if err := json.NewDecoder(resp.Body).Decode(&u); err != nil {
			t.Fatalf("decode usage: %v", err)
		}
	}
	return u, resp.StatusCode
}

func TestPartUsage_AllSectionsAndTeamIsolation(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	ctx := context.Background()

	alice := testutil.CreateUser(t, testDB, "usage-alice@example.com", "pw", "Alice")
	carol := testutil.CreateUser(t, testDB, "usage-carol@example.com", "pw", "Carol")
	bob := testutil.CreateUser(t, testDB, "usage-bob@example.com", "pw", "Bob")
	teamA := testutil.CreateTeam(t, testDB, alice, "viewer", "Team A")
	testutil.AddMember(t, testDB, teamA, carol, "member")
	teamB := testutil.CreateTeam(t, testDB, bob, "member", "Team B")
	aliceTok := testutil.CreateSession(t, testDB, alice)

	distID := testutil.GetTestDistributorID(t, testDB)
	part := testutil.CreatePart(t, testDB, "global", "USAGE-P", nil)
	primary := testutil.CreatePart(t, testDB, "global", "USAGE-Q", nil)
	other := testutil.CreatePart(t, testDB, "global", "USAGE-X", nil)

	a := seedPrimaryUsage(t, teamA, alice, part, distID, "Alpha")
	// Team B uses the same global part in every way; none of it may leak into
	// Team A's view.
	seedPrimaryUsage(t, teamB, bob, part, distID, "Bravo")
	// Carol shares Team A. Her private list stays hidden; her list shared with
	// the team shows up (marked as hers); a shared list she archived does not.
	seedList(t, teamA, carol, part, "Carol pile")
	carolShared := seedList(t, teamA, carol, part, "Carol shared pile")
	carolArchived := seedList(t, teamA, carol, part, "Carol old pile")
	if _, err := testDB.Exec(ctx,
		`UPDATE part_collections SET shared = true, archived = (id = $2) WHERE id IN ($1, $2)`,
		carolShared, carolArchived); err != nil {
		t.Fatal(err)
	}

	// Beta: the part is the second-ranked substitute for USAGE-Q on U3, and a
	// pending build selected it for that line.
	beta := testutil.CreateProject(t, testDB, teamA, alice, "Beta")
	betaRev := testutil.CreateRevision(t, testDB, beta, alice, "1")
	betaLine := testutil.CreateBOMLineItem(t, testDB, betaRev, "U3", 1)
	testutil.ResolveBOMLineItem(t, testDB, betaLine, primary)
	testutil.SetActiveBOM(t, testDB, beta, betaRev)
	if _, err := testDB.Exec(ctx,
		`INSERT INTO bom_line_item_substitutes (bom_line_item_id, part_id, priority) VALUES ($1, $2, 0), ($1, $3, 5)`,
		betaLine, other, part); err != nil {
		t.Fatal(err)
	}
	betaBuild := testutil.CreateBuild(t, testDB, beta, betaRev, teamA, alice, 3, "pending")
	testutil.CreateBuildPartAllocation(t, testDB, betaBuild, part, 3, 3, 0)
	if _, err := testDB.Exec(ctx,
		`INSERT INTO build_substitute_selections (build_id, bom_line_item_id, selected_part_id) VALUES ($1, $2, $3)`,
		betaBuild, betaLine, part); err != nil {
		t.Fatal(err)
	}

	// A viewer can read usage.
	u, status := getPartUsage(t, teamA, part, aliceTok)
	if status != http.StatusOK {
		t.Fatalf("GET usage: status %d", status)
	}

	want := apitypes.PartUsageSummary{
		BOMUsages: 2, SupersededBOMUsages: 1, Orders: 1, Builds: 2, Checkouts: 1, Cart: 1, Lists: 2,
	}
	if u.Summary != want {
		t.Errorf("summary = %+v, want %+v", u.Summary, want)
	}

	// BOM: current rows sort before superseded ones; the superseded flag is
	// what the panel's "Include superseded revisions" toggle filters on.
	if len(u.BOMUsages) != 3 {
		t.Fatalf("bom_usages: got %d rows, want 3: %+v", len(u.BOMUsages), u.BOMUsages)
	}
	byRev := map[string]apitypes.PartBOMUsage{}
	for _, b := range u.BOMUsages {
		if b.ProjectID != a.projectID && b.ProjectID != beta {
			t.Errorf("bom usage from a foreign project %s (%s)", b.ProjectID, b.ProjectName)
		}
		byRev[b.RevisionID] = b
	}
	if u.BOMUsages[2].RevisionID != a.oldRevID {
		t.Errorf("superseded row should sort last, got %+v", u.BOMUsages[2])
	}
	if r := byRev[a.activeRevID]; r.Superseded || !r.IsActiveRevision || r.Role != "primary" ||
		r.QuantityPerBoard != 2 || r.Designators != "R1, R2" || r.SubstituteRank != nil || r.PrimaryPart != nil {
		t.Errorf("active primary row wrong: %+v", r)
	}
	if r := byRev[a.oldRevID]; !r.Superseded || r.IsActiveRevision {
		t.Errorf("old revision should be superseded and not active: %+v", r)
	}
	sub := byRev[betaRev]
	if sub.Role != "substitute" || sub.SubstituteRank == nil || *sub.SubstituteRank != 2 {
		t.Errorf("substitute row: role %q rank %v, want substitute #2", sub.Role, sub.SubstituteRank)
	}
	if sub.PrimaryPart == nil || sub.PrimaryPart.ID != primary {
		t.Errorf("substitute row should name primary %s, got %+v", primary, sub.PrimaryPart)
	}

	if len(u.Orders) != 1 || u.Orders[0].OrderID != a.orderID || u.Orders[0].QuantityOrdered != 10 ||
		u.Orders[0].Status != "draft" || u.Orders[0].PlacedAt != nil || u.Orders[0].Sku != "SKU-Alpha" {
		t.Errorf("orders = %+v", u.Orders)
	}

	builds := map[string]apitypes.PartBuildUsage{}
	for _, b := range u.Builds {
		builds[b.BuildID] = b
	}
	if b, ok := builds[a.buildID]; !ok || b.QuantityConsumed != 4 || b.AsSubstitute || b.Status != "assembled" {
		t.Errorf("assembled build = %+v (present=%v), want 4 consumed, not as substitute", b, ok)
	}
	if b, ok := builds[betaBuild]; !ok || b.QuantityReserved != 3 || !b.AsSubstitute || b.QuantityConsumed != 0 {
		t.Errorf("pending build = %+v (present=%v), want 3 reserved as substitute", b, ok)
	}

	if len(u.Checkouts) != 1 || u.Checkouts[0].CheckoutID != a.checkoutID || u.Checkouts[0].Quantity != 2 ||
		u.Checkouts[0].PerformedByDisplayName != "Alice" {
		t.Errorf("checkouts = %+v", u.Checkouts)
	}
	if len(u.Cart) != 1 || u.Cart[0].CartLineItemID != a.cartItemID || u.Cart[0].Quantity != 7 ||
		u.Cart[0].Sku == nil || *u.Cart[0].Sku != "SKU-Alpha" {
		t.Errorf("cart = %+v", u.Cart)
	}
	// Own lists first, then the team's shared ones.
	if len(u.Lists) != 2 || u.Lists[0].CollectionID != a.listID || !u.Lists[0].Checked ||
		!u.Lists[0].IsOwner || u.Lists[0].Quantity == nil || *u.Lists[0].Quantity != 3 {
		t.Errorf("lists = %+v, want Alice's own list first", u.Lists)
	} else if l := u.Lists[1]; l.CollectionID != carolShared || l.IsOwner || !l.Shared || l.OwnerName == "" {
		t.Errorf("lists[1] = %+v, want Carol's shared list", l)
	}
}

func TestPartUsage_EmptyAndForeignPart(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	alice := testutil.CreateUser(t, testDB, "usage-empty@example.com", "pw", "Alice")
	bob := testutil.CreateUser(t, testDB, "usage-empty-b@example.com", "pw", "Bob")
	teamA := testutil.CreateTeam(t, testDB, alice, "member", "Team A")
	teamB := testutil.CreateTeam(t, testDB, bob, "member", "Team B")
	tok := testutil.CreateSession(t, testDB, alice)

	unused := testutil.CreatePart(t, testDB, "global", "USAGE-NONE", nil)
	u, status := getPartUsage(t, teamA, unused, tok)
	if status != http.StatusOK {
		t.Fatalf("GET usage: status %d", status)
	}
	if u.Summary != (apitypes.PartUsageSummary{}) || u.BOMUsages == nil || u.Lists == nil {
		t.Errorf("unused part: summary %+v, bom %v, lists %v — want zeros and empty (non-nil) sections",
			u.Summary, u.BOMUsages, u.Lists)
	}

	// Another team's team-scoped part is not visible from Team A at all.
	foreign := testutil.CreatePart(t, testDB, "team", "USAGE-FOREIGN", &teamB)
	if _, status := getPartUsage(t, teamA, foreign, tok); status != http.StatusForbidden {
		t.Errorf("foreign team part: status %d, want 403", status)
	}
	// Nor can a non-member ask for Team B's usage.
	if _, status := getPartUsage(t, teamB, unused, tok); status != http.StatusForbidden {
		t.Errorf("non-member team: status %d, want 403", status)
	}
}
