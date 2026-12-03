package handler_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/Yamakaja/partrack/internal/activity"
	"github.com/Yamakaja/partrack/internal/testutil"
	"github.com/jackc/pgx/v5/pgtype"
)

// The activity feed links each entity a row mentions. These pin the data those
// links are built from: a subject's parent (a revision's page nests under its
// project) and the refs recorded beside the subject.

// payloadRef returns payload.refs[key] of an activity row.
func payloadRef(t *testing.T, row map[string]any, key string) map[string]any {
	t.Helper()
	payload, _ := row["payload"].(map[string]any)
	refs, _ := payload["refs"].(map[string]any)
	ref, ok := refs[key].(map[string]any)
	if !ok {
		t.Fatalf("activity row %v carries no refs.%s: %v", row["action"], key, payload)
	}
	return ref
}

func subjectParent(t *testing.T, row map[string]any) map[string]any {
	t.Helper()
	subject, ok := row["subject"].(map[string]any)
	if !ok {
		t.Fatalf("activity row carries no subject: %v", row)
	}
	parent, ok := subject["parent"].(map[string]any)
	if !ok {
		t.Fatalf("subject carries no parent: %v", subject)
	}
	return parent
}

// A bom.imported row recorded before the recorder kept the subject's parent has
// only the revision id. The read path recovers the project from the revision, so
// existing rows link without a backfill — in the feed and on the dashboard.
func TestActivitySubjectParent_LegacyRevisionRow(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	ctx := context.Background()

	userID := testutil.CreateUser(t, testDB, "act-parent@example.com", "pw", "Act")
	teamID := testutil.CreateTeam(t, testDB, userID, "purchaser", "Act Team")
	token := testutil.CreateSession(t, testDB, userID)
	projectID := testutil.CreateProject(t, testDB, teamID, userID, "Blinky")
	revID := testutil.CreateRevision(t, testDB, projectID, userID, "B")

	if _, err := testDB.Exec(ctx,
		`INSERT INTO activity_log (team_id, actor_user_id, source, action, feed,
		                           subject_type, subject_id, subject_label, payload)
		 VALUES ($1, $2, 'job', 'bom.imported', 'team', 'revision', $3, 'Blinky rev B',
		         '{"values":{"total":3,"resolved":2}}')`,
		teamID, userID, revID,
	); err != nil {
		t.Fatalf("seed legacy activity row: %v", err)
	}

	body, status := testutil.Do(t, testEnv.Server, http.MethodGet,
		fmt.Sprintf("/api/v1/teams/%s/activity-log?scope=team&action=bom.imported", teamID), nil, token)
	if status != http.StatusOK {
		t.Fatalf("activity-log: expected 200, got %d: %v", status, body)
	}
	items, _ := body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("expected 1 bom.imported row, got %d", len(items))
	}
	parent := subjectParent(t, items[0].(map[string]any))
	if parent["type"] != "project" || parent["id"] != projectID {
		t.Errorf("feed subject.parent = %v, want project %s", parent, projectID)
	}

	dash, status := testutil.Do(t, testEnv.Server, http.MethodGet,
		fmt.Sprintf("/api/v1/teams/%s/dashboard", teamID), nil, token)
	if status != http.StatusOK {
		t.Fatalf("dashboard: expected 200, got %d: %v", status, dash)
	}
	recent, _ := dash["recent_activity"].([]any)
	if len(recent) != 1 {
		t.Fatalf("expected 1 dashboard activity row, got %d", len(recent))
	}
	parent = subjectParent(t, recent[0].(map[string]any))
	if parent["type"] != "project" || parent["id"] != projectID {
		t.Errorf("dashboard subject.parent = %v, want project %s", parent, projectID)
	}
}

// A subject's parent recorded with the event is persisted, and the read path
// prefers it over the joined lookup (the label only exists on the stored copy).
func TestActivitySubjectParent_RecordedParentIsPersisted(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	userID := testutil.CreateUser(t, testDB, "act-parent2@example.com", "pw", "Act")
	teamID := testutil.CreateTeam(t, testDB, userID, "purchaser", "Act Team")
	token := testutil.CreateSession(t, testDB, userID)
	projectID := testutil.CreateProject(t, testDB, teamID, userID, "Blinky")
	revID := testutil.CreateRevision(t, testDB, projectID, userID, "C")

	var team, actor pgtype.UUID
	if err := team.Scan(teamID); err != nil {
		t.Fatalf("scan team id: %v", err)
	}
	if err := actor.Scan(userID); err != nil {
		t.Fatalf("scan user id: %v", err)
	}
	testEnv.Handler.Activity.Record(activity.Event{
		TeamID: team, ActorID: actor, Source: activity.SourceJob,
		Action: "bom.imported", Feed: activity.FeedTeam,
		Subject: &activity.Ref{
			Type: "revision", ID: revID, Label: "Blinky rev C",
			Parent: &activity.Ref{Type: "project", ID: projectID, Label: "Blinky"},
		},
	})

	row := awaitActivity(t, teamID, token, "bom.imported")
	parent := subjectParent(t, row)
	if parent["id"] != projectID || parent["label"] != "Blinky" {
		t.Errorf("subject.parent = %v, want the recorded project %s labelled Blinky", parent, projectID)
	}
}

// A checkout is the subject of its own row, so the feed can point at it.
func TestActivityRefs_CheckoutCreated(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	userID := testutil.CreateUser(t, testDB, "act-co@example.com", "pw", "Act")
	teamID := testutil.CreateTeam(t, testDB, userID, "member", "Act Team")
	token := testutil.CreateSession(t, testDB, userID)
	partID := testutil.CreatePart(t, testDB, "global", "ACT-CO-01", nil)
	entryID := testutil.CreateInventoryEntry(t, testDB, teamID, partID)
	testutil.SetStockQty(t, testDB, entryID, 10)

	body, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/checkouts", teamID),
		map[string]any{
			"reason": "Lab use",
			"items":  []any{map[string]any{"part_id": partID, "quantity": 3}},
		}, token)
	if status != http.StatusCreated {
		t.Fatalf("create checkout: expected 201, got %d: %v", status, body)
	}
	checkoutID, _ := body["id"].(string)

	row := awaitActivity(t, teamID, token, "checkout.created")
	subject, _ := row["subject"].(map[string]any)
	if subject["type"] != "checkout" || subject["id"] != checkoutID {
		t.Errorf("subject = %v, want checkout %s", subject, checkoutID)
	}
	if got, want := subject["label"], "checkout "+checkoutID[:8]; got != want {
		t.Errorf("subject label = %v, want %q", got, want)
	}
	values, _ := row["payload"].(map[string]any)["values"].(map[string]any)
	if values["reason"] != "Lab use" {
		t.Errorf("values.reason = %v, want %q", values["reason"], "Lab use")
	}
}

// Converting the cart records every order it created as a ref.
func TestActivityRefs_CartConverted(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	userID := testutil.CreateUser(t, testDB, "act-cart@example.com", "pw", "Act")
	teamID := testutil.CreateTeam(t, testDB, userID, "purchaser", "Act Team")
	token := testutil.CreateSession(t, testDB, userID)
	partID := testutil.CreatePart(t, testDB, "global", "ACT-CART-01", nil)
	distID := testutil.GetTestDistributorID(t, testDB)
	listingID := testutil.CreateListing(t, testDB, partID, distID, "ACT-CART-SKU-01")

	if _, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/cart/items", teamID),
		map[string]any{"part_id": partID, "quantity": 10, "listing_id": listingID}, token); status >= 300 {
		t.Fatalf("add cart item: got %d", status)
	}
	body, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/cart/convert", teamID), nil, token)
	if status != http.StatusOK {
		t.Fatalf("convert: expected 200, got %d: %v", status, body)
	}
	orderIDs, _ := body["order_ids"].([]any)
	if len(orderIDs) != 1 {
		t.Fatalf("expected 1 order, got %d", len(orderIDs))
	}

	ref := payloadRef(t, awaitActivity(t, teamID, token, "cart.converted"), "order_1")
	if ref["type"] != "order" || ref["id"] != orderIDs[0] {
		t.Errorf("refs.order_1 = %v, want order %v", ref, orderIDs[0])
	}
	if label, _ := ref["label"].(string); label == "" {
		t.Errorf("refs.order_1 has no label: %v", ref)
	}
}

// Kitting rows name the build being kitted, not just the part.
func TestActivityRefs_KittingBuild(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	ctx := context.Background()

	user := testutil.CreateUser(t, testDB, "act-kit@example.com", "pw", "User")
	team := testutil.CreateTeam(t, testDB, user, "member", "Team A")
	apiTok := testutil.CreateAPIToken(t, testDB, user, "desktop")

	project := testutil.CreateProject(t, testDB, team, user, "KitProj")
	rev := testutil.CreateRevision(t, testDB, project, user, "B")
	partA := testutil.CreatePart(t, testDB, "team", "MPN-ACTKIT-A", &team)
	partB := testutil.CreatePart(t, testDB, "team", "MPN-ACTKIT-B", &team)
	testutil.ResolveBOMLineItem(t, testDB, testutil.CreateBOMLineItem(t, testDB, rev, "R1", 2), partA)
	testutil.ResolveBOMLineItem(t, testDB, testutil.CreateBOMLineItem(t, testDB, rev, "C1", 3), partB)
	build := testutil.CreateBuild(t, testDB, project, rev, team, user, 5, "pending")

	scanTok := testutil.CreateScanSession(t, testDB, user, team)
	var scanID string
	if err := testDB.QueryRow(ctx,
		`SELECT id FROM scan_sessions WHERE user_id=$1 AND team_id=$2`, user, team).Scan(&scanID); err != nil {
		t.Fatalf("look up scan session id: %v", err)
	}
	start, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		"/api/v1/teams/"+team+"/scan-sessions/"+scanID+"/kitting",
		map[string]any{"build_id": build}, apiTok)
	if status != http.StatusCreated {
		t.Fatalf("StartKitting: expected 201, got %d (%v)", status, start)
	}
	ks, _ := start["kitting_session_id"].(string)

	if _, status := testutil.Do(t, testEnv.Server, http.MethodPost, "/api/v1/scan/kitting/"+ks+"/shortfall",
		map[string]any{"part_id": partA, "quantity_available": 8}, scanTok); status != http.StatusOK {
		t.Fatalf("shortfall: expected 200, got %d", status)
	}
	if _, status := testutil.Do(t, testEnv.Server, http.MethodPost, "/api/v1/scan/kitting/"+ks+"/confirm",
		map[string]any{"part_id": partB, "quantity_confirmed": 15}, scanTok); status != http.StatusOK {
		t.Fatalf("confirm: expected 200, got %d", status)
	}

	for _, action := range []string{"scan.kitting_shortfall", "scan.kitting_confirmed"} {
		ref := payloadRef(t, awaitActivity(t, team, apiTok, action), "build")
		if ref["type"] != "build" || ref["id"] != build || ref["label"] != "KitProj rev B" {
			t.Errorf("%s refs.build = %v, want build %s labelled %q", action, ref, build, "KitProj rev B")
		}
	}
}

// Assigning storage from the phone names the location it was assigned to.
func TestActivityRefs_StorageAssigned(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	ctx := context.Background()

	user := testutil.CreateUser(t, testDB, "act-stor@example.com", "pw", "User")
	team := testutil.CreateTeam(t, testDB, user, "member", "Team A")
	token := testutil.CreateSession(t, testDB, user)
	scanTok := testutil.CreateScanSession(t, testDB, user, team)
	part := testutil.CreatePart(t, testDB, "team", "MPN-ACTSTOR", &team)
	entry := testutil.CreateInventoryEntry(t, testDB, team, part)
	var loc string
	if err := testDB.QueryRow(ctx,
		`INSERT INTO storage_locations (team_id, label) VALUES ($1, 'Shelf A') RETURNING id`, team,
	).Scan(&loc); err != nil {
		t.Fatalf("seed location: %v", err)
	}

	body, status := testutil.Do(t, testEnv.Server, http.MethodPatch,
		fmt.Sprintf("/api/v1/scan/inventory-entries/%s", entry),
		map[string]any{"storage_location": map[string]any{"id": loc}}, scanTok)
	if status != http.StatusOK {
		t.Fatalf("assign storage: expected 200, got %d: %v", status, body)
	}

	ref := payloadRef(t, awaitActivity(t, team, token, "scan.storage_assigned"), "location")
	if ref["type"] != "storage" || ref["id"] != loc || ref["label"] != "Shelf A" {
		t.Errorf("refs.location = %v, want storage %s labelled Shelf A", ref, loc)
	}
}

// Receiving from the phone names the order the stock arrived on.
func TestActivityRefs_ScanOrderReceived(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	user := testutil.CreateUser(t, testDB, "act-recv@example.com", "pw", "User")
	team := testutil.CreateTeam(t, testDB, user, "member", "Team A")
	token := testutil.CreateSession(t, testDB, user)
	scan := testutil.CreateScanSession(t, testDB, user, team)
	distID := testutil.GetTestDistributorID(t, testDB)

	part := testutil.CreatePart(t, testDB, "team", "CH340N", &team)
	listing := testutil.CreateListing(t, testDB, part, distID, "C2977777")
	order := testutil.CreateOrder(t, testDB, team, distID, user)
	line := testutil.CreateOrderLineItem(t, testDB, order, listing, 10)
	testutil.PlaceOrder(t, testDB, order)
	testutil.CreateInventoryEntry(t, testDB, team, part)

	body, status := testutil.Do(t, testEnv.Server, http.MethodPost, "/api/v1/scan/scans",
		map[string]any{"order_id": order, "barcode": lcscBarcode}, scan)
	if status != http.StatusOK || body["status"] != "matched" {
		t.Fatalf("submit: expected matched, got %d: %v", status, body)
	}
	if body, status := testutil.Do(t, testEnv.Server, http.MethodPost, "/api/v1/scan/confirm",
		map[string]any{"qty": 10, "line_item_id": line}, scan); status != http.StatusOK {
		t.Fatalf("confirm: expected 200, got %d: %v", status, body)
	}

	ref := payloadRef(t, awaitActivity(t, team, token, "scan.order_received"), "order")
	if ref["type"] != "order" || ref["id"] != order {
		t.Errorf("refs.order = %v, want order %s", ref, order)
	}
	if label, _ := ref["label"].(string); label == "" {
		t.Errorf("refs.order has no label: %v", ref)
	}
}
