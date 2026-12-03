package handler_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/Yamakaja/partrack/internal/testutil"
)

// An instance admin acts as team admin on the phone too, even when not on the
// team's roster: the /scan/* routes never pass RequireTeamRole, so the phone
// guard has to apply the same rule.
func TestScan_InstanceAdminNonMemberCanLookupAndAdjust(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	owner := testutil.CreateUser(t, testDB, "scanadm-owner@example.com", "pw", "Owner")
	team := testutil.CreateTeam(t, testDB, owner, "admin", "Scan Admin Team")
	testutil.CreatePart(t, testDB, "global", "CH340N", nil)

	admin := testutil.CreateAdminUser(t, testDB, "scanadm-admin@example.com", "pw", "Site Admin")
	adminScan := testutil.CreateScanSession(t, testDB, admin, team)

	body, status := testutil.Do(t, testEnv.Server, http.MethodPost, "/api/v1/scan/lookup",
		map[string]any{"barcode": lcscBarcode}, adminScan)
	if status != http.StatusOK || body["status"] != "found" {
		t.Fatalf("admin lookup: expected 200 found, got %d: %v", status, body)
	}
	entryID, _ := body["inventory_entry_id"].(string)
	if entryID == "" {
		t.Fatalf("lookup should return the (auto-created) inventory entry: %v", body)
	}

	body, status = testutil.Do(t, testEnv.Server, http.MethodPost, "/api/v1/scan/stock-adjustment",
		map[string]any{"inventory_entry_id": entryID, "delta": 5}, adminScan)
	if status != http.StatusOK {
		t.Fatalf("admin stock adjustment: expected 200, got %d: %v", status, body)
	}

	// The same phone flow for a non-admin non-member is refused.
	outsider := testutil.CreateUser(t, testDB, "scanadm-out@example.com", "pw", "Out")
	outsiderScan := testutil.CreateScanSession(t, testDB, outsider, team)
	if _, status := testutil.Do(t, testEnv.Server, http.MethodPost, "/api/v1/scan/stock-adjustment",
		map[string]any{"inventory_entry_id": entryID, "delta": 5}, outsiderScan); status != http.StatusForbidden {
		t.Errorf("non-member stock adjustment: expected 403, got %d", status)
	}
}

// An instance admin can disconnect any phone in any team, roster or not.
func TestDeleteScanSession_InstanceAdmin(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	owner := testutil.CreateUser(t, testDB, "delscan-owner@example.com", "pw", "Owner")
	team := testutil.CreateTeam(t, testDB, owner, "member", "Del Scan Team")
	testutil.CreateScanSession(t, testDB, owner, team)
	var sessID string
	if err := testDB.QueryRow(t.Context(), `SELECT id::text FROM scan_sessions WHERE user_id = $1`, owner).Scan(&sessID); err != nil {
		t.Fatalf("read scan session: %v", err)
	}

	admin := testutil.CreateAdminUser(t, testDB, "delscan-admin@example.com", "pw", "Site Admin")
	adminToken := testutil.CreateSession(t, testDB, admin)
	if body, status := testutil.Do(t, testEnv.Server, http.MethodDelete,
		fmt.Sprintf("/api/v1/teams/%s/scan-sessions/%s", team, sessID), nil, adminToken); status != http.StatusNoContent {
		t.Fatalf("admin delete scan session: expected 204, got %d: %v", status, body)
	}
}

// Bulk scanning stages stock changes and catalog imports, so a viewer's phone
// may not open or feed a bulk session.
func TestBulkScan_ViewerRejected(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	owner := testutil.CreateUser(t, testDB, "bulkv-owner@example.com", "pw", "Owner")
	team := testutil.CreateTeam(t, testDB, owner, "admin", "Bulk Viewer Team")
	viewer := testutil.CreateUser(t, testDB, "bulkv-viewer@example.com", "pw", "Viewer")
	testutil.AddMember(t, testDB, team, viewer, "viewer")
	viewerScan := testutil.CreateScanSession(t, testDB, viewer, team)
	viewerBulk := testutil.CreateBulkScanSession(t, testDB, viewer, team)

	cases := []struct {
		name, method, path string
		body               any
	}{
		{"start", http.MethodPost, "/api/v1/scan/bulk/start", nil},
		{"add item", http.MethodPost, fmt.Sprintf("/api/v1/scan/bulk/sessions/%s/items", viewerBulk), map[string]any{"barcode": lcscBarcode}},
		{"patch item", http.MethodPatch, fmt.Sprintf("/api/v1/scan/bulk/sessions/%s/items/00000000-0000-0000-0000-0000000000aa", viewerBulk), map[string]any{"initial_qty": 3}},
		{"close", http.MethodPost, fmt.Sprintf("/api/v1/scan/bulk/sessions/%s/close", viewerBulk), nil},
	}
	for _, c := range cases {
		if _, status := testutil.Do(t, testEnv.Server, c.method, c.path, c.body, viewerScan); status != http.StatusForbidden {
			t.Errorf("viewer bulk %s: expected 403, got %d", c.name, status)
		}
	}

	// A member's phone may.
	member := testutil.CreateUser(t, testDB, "bulkv-member@example.com", "pw", "Member")
	testutil.AddMember(t, testDB, team, member, "member")
	memberScan := testutil.CreateScanSession(t, testDB, member, team)
	if body, status := testutil.Do(t, testEnv.Server, http.MethodPost, "/api/v1/scan/bulk/start", nil, memberScan); status != http.StatusOK {
		t.Errorf("member bulk start: expected 200, got %d: %v", status, body)
	}
}

// Filter mode is read-only, so viewers may use it — but only while they are on
// the team.
func TestFilterMode_ViewerAllowedRemovedMemberRejected(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	owner := testutil.CreateUser(t, testDB, "filt-owner@example.com", "pw", "Owner")
	team := testutil.CreateTeam(t, testDB, owner, "admin", "Filter Team")
	viewer := testutil.CreateUser(t, testDB, "filt-viewer@example.com", "pw", "Viewer")
	testutil.AddMember(t, testDB, team, viewer, "viewer")
	viewerScan := testutil.CreateScanSession(t, testDB, viewer, team)

	if body, status := testutil.Do(t, testEnv.Server, http.MethodGet, "/api/v1/scan/builds", nil, viewerScan); status != http.StatusOK {
		t.Fatalf("viewer filter build picker: expected 200, got %d: %v", status, body)
	}

	ownerToken := testutil.CreateSession(t, testDB, owner)
	if _, status := testutil.Do(t, testEnv.Server, http.MethodDelete,
		fmt.Sprintf("/api/v1/teams/%s/members/%s", team, viewer), nil, ownerToken); status != http.StatusNoContent {
		t.Fatalf("remove viewer: expected 204, got %d", status)
	}
	// Removal revokes the phone's scan session outright.
	if _, status := testutil.Do(t, testEnv.Server, http.MethodGet, "/api/v1/scan/builds", nil, viewerScan); status != http.StatusUnauthorized {
		t.Errorf("removed member's phone: expected 401 (session revoked), got %d", status)
	}
}

// A team-scoped part is invisible outside its team on every bare-id read; a
// global part is visible to everyone.
func TestGetPart_CrossTeamIsNotFound(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	owner := testutil.CreateUser(t, testDB, "gp-owner@example.com", "pw", "Owner")
	teamB := testutil.CreateTeam(t, testDB, owner, "viewer", "Owner Team")
	ownerToken := testutil.CreateSession(t, testDB, owner)
	partB := testutil.CreatePart(t, testDB, "team", "SECRET-PART", &teamB)
	global := testutil.CreatePart(t, testDB, "global", "SHARED-PART", nil)

	outsider := testutil.CreateUser(t, testDB, "gp-out@example.com", "pw", "Out")
	testutil.CreateTeam(t, testDB, outsider, "admin", "Outsider Team")
	outsiderToken := testutil.CreateSession(t, testDB, outsider)

	for _, path := range []string{
		"/api/v1/parts/%s",
		"/api/v1/parts/%s/parameters",
		"/api/v1/parts/%s/listings",
	} {
		p := fmt.Sprintf(path, partB)
		if _, status := testutil.Do(t, testEnv.Server, http.MethodGet, p, nil, outsiderToken); status != http.StatusNotFound {
			t.Errorf("outsider GET %s: expected 404, got %d", p, status)
		}
		if _, status := testutil.Do(t, testEnv.Server, http.MethodGet, p, nil, ownerToken); status != http.StatusOK {
			t.Errorf("owning-team viewer GET %s: expected 200, got %d", p, status)
		}
		g := fmt.Sprintf(path, global)
		if _, status := testutil.Do(t, testEnv.Server, http.MethodGet, g, nil, outsiderToken); status != http.StatusOK {
			t.Errorf("outsider GET global %s: expected 200, got %d", g, status)
		}
	}

	admin := testutil.CreateAdminUser(t, testDB, "gp-admin@example.com", "pw", "Site Admin")
	adminToken := testutil.CreateSession(t, testDB, admin)
	if _, status := testutil.Do(t, testEnv.Server, http.MethodGet,
		fmt.Sprintf("/api/v1/parts/%s", partB), nil, adminToken); status != http.StatusOK {
		t.Errorf("instance admin GET team part: expected 200, got %d", status)
	}
}

// Enrichment rewrites catalog data, so it follows the listing rule: shared
// global parts yes, another team's part no.
func TestEnrichPart_OtherTeamPartRejected(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	owner := testutil.CreateUser(t, testDB, "enr-owner@example.com", "pw", "Owner")
	teamB := testutil.CreateTeam(t, testDB, owner, "member", "Owner Team")
	partB := testutil.CreatePart(t, testDB, "team", "ENR-B", &teamB)

	attacker := testutil.CreateUser(t, testDB, "enr-att@example.com", "pw", "Attacker")
	teamA := testutil.CreateTeam(t, testDB, attacker, "member", "Attacker Team")
	attackerToken := testutil.CreateSession(t, testDB, attacker)
	distID := testutil.GetTestDistributorID(t, testDB)

	if _, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/parts/%s/enrich", teamA, partB),
		map[string]any{"sku": "X1", "distributor_id": distID}, attackerToken); status != http.StatusForbidden {
		t.Errorf("enrich other team's part: expected 403, got %d", status)
	}
}

// Viewers are read-only: they may not edit user parameters on their team's part.
func TestParamEdit_TeamPartViewerRejected(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	owner := testutil.CreateUser(t, testDB, "pv-owner@example.com", "pw", "Owner")
	team := testutil.CreateTeam(t, testDB, owner, "admin", "PV Team")
	part := testutil.CreatePart(t, testDB, "team", "PV-PART", &team)
	viewer := testutil.CreateUser(t, testDB, "pv-viewer@example.com", "pw", "Viewer")
	testutil.AddMember(t, testDB, team, viewer, "viewer")
	viewerToken := testutil.CreateSession(t, testDB, viewer)

	if _, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/parts/%s/parameters", part),
		map[string]any{"name": "tol", "value": "1%"}, viewerToken); status != http.StatusForbidden {
		t.Errorf("viewer create param on team part: expected 403, got %d", status)
	}
}

// A global part may be edited by a member+ of the team named in ?team_id= (the
// edit is attributed there); the team context is required for non-admins.
func TestParamEdit_GlobalPartNeedsMemberTeamContext(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	member := testutil.CreateUser(t, testDB, "gpe-member@example.com", "pw", "Member")
	team := testutil.CreateTeam(t, testDB, member, "member", "GPE Team")
	memberToken := testutil.CreateSession(t, testDB, member)
	viewer := testutil.CreateUser(t, testDB, "gpe-viewer@example.com", "pw", "Viewer")
	testutil.AddMember(t, testDB, team, viewer, "viewer")
	viewerToken := testutil.CreateSession(t, testDB, viewer)
	global := testutil.CreatePart(t, testDB, "global", "GPE-RES", nil)

	param := map[string]any{"name": "resistance", "value": "10k"}
	base := fmt.Sprintf("/api/v1/parts/%s/parameters", global)
	withTeam := base + "?team_id=" + team

	if _, status := testutil.Do(t, testEnv.Server, http.MethodPost, base, param, memberToken); status != http.StatusBadRequest {
		t.Errorf("member without team_id: expected 400, got %d", status)
	}
	if _, status := testutil.Do(t, testEnv.Server, http.MethodPost, withTeam, param, viewerToken); status != http.StatusForbidden {
		t.Errorf("viewer with team_id: expected 403, got %d", status)
	}
	body, status := testutil.Do(t, testEnv.Server, http.MethodPost, withTeam, param, memberToken)
	if status != http.StatusCreated {
		t.Fatalf("member with team_id: expected 201, got %d: %v", status, body)
	}
	paramID, _ := body["id"].(string)

	// Another team's member can't borrow a team they are not on.
	outsider := testutil.CreateUser(t, testDB, "gpe-out@example.com", "pw", "Out")
	testutil.CreateTeam(t, testDB, outsider, "admin", "Outsider Team")
	outsiderToken := testutil.CreateSession(t, testDB, outsider)
	if _, status := testutil.Do(t, testEnv.Server, http.MethodDelete,
		fmt.Sprintf("%s/%s?team_id=%s", base, paramID, team), nil, outsiderToken); status != http.StatusForbidden {
		t.Errorf("outsider delete via foreign team_id: expected 403, got %d", status)
	}
	if _, status := testutil.Do(t, testEnv.Server, http.MethodDelete,
		fmt.Sprintf("%s/%s?team_id=%s", base, paramID, team), nil, memberToken); status != http.StatusNoContent {
		t.Errorf("member delete with team_id: expected 204, got %d", status)
	}
}
