package handler_test

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	dbgen "github.com/Yamakaja/partrack/internal/db/gen"
	"github.com/Yamakaja/partrack/internal/distributor"
	"github.com/Yamakaja/partrack/internal/testutil"
	"github.com/Yamakaja/partrack/internal/worker"
	"github.com/jackc/pgx/v5/pgtype"
)

// crystalsCategoryID is a seeded category with a value_param (frequency) but no
// generic_code — generics there get a fallback description and no MPN.
const crystalsCategoryID = 8

// editFixture is a team with a member, a viewer and a team-scoped part.
type editFixture struct {
	teamID, memberToken, viewerToken, partID string
}

func newEditFixture(t *testing.T, prefix string) editFixture {
	t.Helper()
	member := testutil.CreateUser(t, testDB, prefix+"-member@example.com", "pw", "Mia Member")
	teamID := testutil.CreateTeam(t, testDB, member, "member", prefix+" Team")
	viewer := testutil.CreateUser(t, testDB, prefix+"-viewer@example.com", "pw", "Vic Viewer")
	testutil.AddMember(t, testDB, teamID, viewer, "viewer")
	partID := testutil.CreatePart(t, testDB, "team", "OLD-MPN-1", &teamID)
	setPart(t, "UPDATE parts SET manufacturer = 'Acme', description = 'Original', datasheet_url = 'http://ds' WHERE id = $1", partID)
	return editFixture{
		teamID:      teamID,
		memberToken: testutil.CreateSession(t, testDB, member),
		viewerToken: testutil.CreateSession(t, testDB, viewer),
		partID:      partID,
	}
}

func setPart(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := testDB.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}

func patchPart(t *testing.T, partID, teamID, token string, body map[string]any) (map[string]any, int) {
	t.Helper()
	path := "/api/v1/parts/" + partID
	if teamID != "" {
		path += "?team_id=" + teamID
	}
	return testutil.Do(t, testEnv.Server, http.MethodPatch, path, body, token)
}

func strList(v any) []string {
	raw, _ := v.([]any)
	out := make([]string, 0, len(raw))
	for _, x := range raw {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}

// awaitPartHistory polls the part's edit history until an entry with action
// appears (activity rows are batch-inserted).
func awaitPartHistory(t *testing.T, partID, token, action string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		body, status := testutil.Do(t, testEnv.Server, http.MethodGet, "/api/v1/parts/"+partID+"/history", nil, token)
		if status != http.StatusOK {
			t.Fatalf("history: expected 200, got %d: %v", status, body)
		}
		items, _ := body["items"].([]any)
		for _, it := range items {
			row, _ := it.(map[string]any)
			if row["action"] == action {
				return row
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("history entry %q never appeared: %v", action, body)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestUpdatePart_EditsIdentityAndClearsFields(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	f := newEditFixture(t, "edit-id")

	body, status := patchPart(t, f.partID, f.teamID, f.memberToken, map[string]any{
		"mpn":               "NEW-MPN-1",
		"manufacturer":      "  Texas Instruments ",
		"short_description": "Op-amp",
		"datasheet_url":     nil, // clear
		"package":           "",  // clear (blank = null)
	})
	if status != http.StatusOK {
		t.Fatalf("expected 200, got %d: %v", status, body)
	}
	if body["mpn"] != "NEW-MPN-1" || body["manufacturer"] != "Texas Instruments" || body["short_description"] != "Op-amp" {
		t.Errorf("identity not updated: %v", body)
	}
	if body["datasheet_url"] != nil || body["package"] != nil {
		t.Errorf("datasheet/package should be cleared: %v / %v", body["datasheet_url"], body["package"])
	}
	if body["description"] != "Original" {
		t.Errorf("untouched description changed: %v", body["description"])
	}
	edited := strList(body["user_edited_fields"])
	for _, f := range []string{"mpn", "manufacturer", "short_description", "datasheet_url"} {
		if !slices.Contains(edited, f) {
			t.Errorf("user_edited_fields = %v, missing %q", edited, f)
		}
	}
	if slices.Contains(edited, "description") {
		t.Errorf("unchanged description must not be pinned: %v", edited)
	}
}

func TestUpdatePart_KeepsAnIdentity(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	f := newEditFixture(t, "edit-ident")

	body, status := patchPart(t, f.partID, "", f.memberToken, map[string]any{"mpn": nil, "description": ""})
	if status != http.StatusBadRequest || body["code"] != "PART_IDENTITY_REQUIRED" {
		t.Fatalf("clearing MPN and description: expected 400 PART_IDENTITY_REQUIRED, got %d: %v", status, body)
	}
	// Clearing one of them is fine.
	if body, status := patchPart(t, f.partID, "", f.memberToken, map[string]any{"mpn": nil}); status != http.StatusOK {
		t.Fatalf("clearing MPN only: expected 200, got %d: %v", status, body)
	}

	// Manual create applies the same rule.
	body, status = testutil.Do(t, testEnv.Server, http.MethodPost, "/api/v1/parts",
		map[string]any{"scope": "team", "team_id": f.teamID, "mpn": "  ", "manufacturer": "Acme"}, f.memberToken)
	if status != http.StatusBadRequest || body["code"] != "PART_IDENTITY_REQUIRED" {
		t.Fatalf("anonymous create: expected 400 PART_IDENTITY_REQUIRED, got %d: %v", status, body)
	}
	if _, status := testutil.Do(t, testEnv.Server, http.MethodPost, "/api/v1/parts",
		map[string]any{"scope": "team", "team_id": f.teamID, "description": "Salvaged relay"}, f.memberToken); status != http.StatusCreated {
		t.Fatalf("description-only create: expected 201, got %d", status)
	}
}

func TestUpdatePart_RenameCollisionIs409(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	f := newEditFixture(t, "edit-clash")
	other := testutil.CreatePart(t, testDB, "team", "TAKEN-1", &f.teamID)
	setPart(t, "UPDATE parts SET manufacturer = 'ACME' WHERE id = $1", other)

	// Manufacturer comparison is case-insensitive, as the unique index's is.
	body, status := patchPart(t, f.partID, "", f.memberToken, map[string]any{"mpn": "TAKEN-1"})
	if status != http.StatusConflict || body["code"] != "PART_EXISTS" {
		t.Fatalf("expected 409 PART_EXISTS, got %d: %v", status, body)
	}
	existing, _ := body["existing_part"].(map[string]any)
	if existing["id"] != other || existing["label"] != "TAKEN-1" {
		t.Errorf("existing_part = %v, want id %s label TAKEN-1", existing, other)
	}
}

func TestUpdatePart_Authorization(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	f := newEditFixture(t, "edit-authz")

	if _, status := patchPart(t, f.partID, f.teamID, f.viewerToken, map[string]any{"description": "x"}); status != http.StatusForbidden {
		t.Errorf("viewer editing team part: expected 403, got %d", status)
	}

	global := testutil.CreatePart(t, testDB, "global", "GLOBAL-EDIT-1", nil)
	if _, status := patchPart(t, global, "", f.memberToken, map[string]any{"description": "x"}); status != http.StatusBadRequest {
		t.Errorf("member editing global part without team_id: expected 400, got %d", status)
	}
	if _, status := patchPart(t, global, f.teamID, f.viewerToken, map[string]any{"description": "x"}); status != http.StatusForbidden {
		t.Errorf("viewer editing global part: expected 403, got %d", status)
	}
	body, status := patchPart(t, global, f.teamID, f.memberToken, map[string]any{"description": "Edited by a member"})
	if status != http.StatusOK || body["description"] != "Edited by a member" {
		t.Errorf("member editing global part with team_id: expected 200, got %d: %v", status, body)
	}
}

// An edit is logged with a field diff, attributed to the acting team, and the
// part's edit history shows it to users of other teams (global parts are shared).
func TestUpdatePart_RecordsActivityAndHistory(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	f := newEditFixture(t, "edit-log")
	global := testutil.CreatePart(t, testDB, "global", "LOG-OLD", nil)

	if body, status := patchPart(t, global, f.teamID, f.memberToken, map[string]any{"mpn": "LOG-NEW"}); status != http.StatusOK {
		t.Fatalf("edit: expected 200, got %d: %v", status, body)
	}
	row := awaitActivity(t, f.teamID, f.memberToken, "part.updated")
	payload, _ := row["payload"].(map[string]any)
	diff, _ := payload["diff"].(map[string]any)
	if mpn, _ := diff["mpn"].([]any); len(mpn) != 2 || mpn[0] != "LOG-OLD" || mpn[1] != "LOG-NEW" {
		t.Errorf("diff.mpn = %v, want [LOG-OLD LOG-NEW]", diff["mpn"])
	}

	// Parameter edits are logged too.
	if body, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/parts/%s/parameters?team_id=%s", global, f.teamID),
		map[string]any{"name": "voltage", "value": "5V"}, f.memberToken); status != http.StatusCreated {
		t.Fatalf("add parameter: expected 201, got %d: %v", status, body)
	}

	// Someone in an unrelated team sees both on the part page.
	outsider := testutil.CreateUser(t, testDB, "edit-log-out@example.com", "pw", "Out")
	testutil.CreateTeam(t, testDB, outsider, "viewer", "Elsewhere")
	outToken := testutil.CreateSession(t, testDB, outsider)
	h := awaitPartHistory(t, global, outToken, "part.updated")
	if h["team_name"] != "edit-log Team" || h["actor_label"] != "Mia Member" {
		t.Errorf("history attribution = team %v actor %v", h["team_name"], h["actor_label"])
	}
	p := awaitPartHistory(t, global, outToken, "part.parameter_set")
	if v, _ := p["values"].(map[string]any); v["name"] != "voltage" || v["value"] != "5V" {
		t.Errorf("parameter history values = %v", p["values"])
	}

	// A team-scoped part's history is not visible outside the team.
	if _, status := testutil.Do(t, testEnv.Server, http.MethodGet, "/api/v1/parts/"+f.partID+"/history", nil, outToken); status != http.StatusNotFound {
		t.Errorf("foreign team part history: expected 404, got %d", status)
	}
}

func TestUpdatePart_Aliases(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	f := newEditFixture(t, "edit-alias")
	setPart(t, "INSERT INTO part_aliases (part_id, alias, source) VALUES ($1, 'DIST-ALIAS', 'distributor')", f.partID)

	if body, status := patchPart(t, f.partID, "", f.memberToken, map[string]any{
		"mpn": "RENAMED-1", "keep_old_mpn_as_alias": true, "user_aliases": []string{"MY-ALIAS", " ", "RENAMED-1"},
	}); status != http.StatusOK {
		t.Fatalf("rename: expected 200, got %d: %v", status, body)
	}
	part, _ := testutil.Do(t, testEnv.Server, http.MethodGet, "/api/v1/parts/"+f.partID+"?team_id="+f.teamID, nil, f.memberToken)
	if got := strList(part["user_aliases"]); !slices.Equal(got, []string{"MY-ALIAS", "OLD-MPN-1"}) {
		t.Errorf("user_aliases = %v, want [MY-ALIAS OLD-MPN-1]", got)
	}
	if got := strList(part["aliases"]); !slices.Equal(got, []string{"DIST-ALIAS", "MY-ALIAS", "OLD-MPN-1"}) {
		t.Errorf("aliases = %v", got)
	}

	// Removing user aliases never touches distributor ones.
	if _, status := patchPart(t, f.partID, "", f.memberToken, map[string]any{"user_aliases": []string{}}); status != http.StatusOK {
		t.Fatalf("clear aliases: expected 200, got %d", status)
	}
	part, _ = testutil.Do(t, testEnv.Server, http.MethodGet, "/api/v1/parts/"+f.partID+"?team_id="+f.teamID, nil, f.memberToken)
	if got := strList(part["aliases"]); !slices.Equal(got, []string{"DIST-ALIAS"}) {
		t.Errorf("after clearing user aliases: aliases = %v, want [DIST-ALIAS]", got)
	}
}

// Enrichment (the persist path every distributor refresh takes) must not revert
// fields a user edited, nor drop user aliases; unedited fields still refresh.
func TestEnrichment_RespectsUserEdits(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	admin := testutil.CreateAdminUser(t, testDB, "enr-admin@example.com", "pw", "Admin")
	adminToken := testutil.CreateSession(t, testDB, admin)
	partID := testutil.CreatePart(t, testDB, "global", "ENR-1", nil)
	setPart(t, "UPDATE parts SET manufacturer = 'Acme', description = 'Distributor text' WHERE id = $1", partID)

	if body, status := patchPart(t, partID, "", adminToken, map[string]any{
		"description": "My corrected description", "user_aliases": []string{"ENR-1-USER"},
	}); status != http.StatusOK {
		t.Fatalf("edit: expected 200, got %d: %v", status, body)
	}

	var teamID, distID pgtype.UUID
	_ = distID.Scan(testutil.GetTestDistributorID(t, testDB))
	q := dbgen.New(testDB)
	pid, err := worker.ApplyEnrichmentResult(context.Background(), testDB, q, teamID, distID, &distributor.EnrichmentResult{
		MPN:          "ENR-1",
		Manufacturer: "Acme",
		Description:  "Fresh distributor text",
		DatasheetURL: "http://fresh-datasheet",
		Aliases:      []string{"ENR-1-TR"},
	}, nil, nil, nil)
	if err != nil || pid.String() != partID {
		t.Fatalf("enrich: pid %v err %v", pid, err)
	}

	part, err := q.GetPart(context.Background(), pid)
	if err != nil {
		t.Fatal(err)
	}
	if got := *part.Description; got != "My corrected description" {
		t.Errorf("edited description overwritten: %q", got)
	}
	if part.DatasheetUrl == nil || *part.DatasheetUrl != "http://fresh-datasheet" {
		t.Errorf("unedited datasheet should refresh: %v", part.DatasheetUrl)
	}
	aliases, _ := q.GetPartAliases(context.Background(), pid)
	got := map[string]string{}
	for _, a := range aliases {
		got[a.Alias] = a.Source
	}
	if got["ENR-1-USER"] != "user" || got["ENR-1-TR"] != "distributor" {
		t.Errorf("aliases after enrichment = %v", got)
	}
}

// Lifecycle follows the distributor: a manual lifecycle edit is not pinned, and
// enrichment overwrites it — even when a stale pin is still recorded on the part.
func TestEnrichment_LifecycleFollowsDistributor(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	admin := testutil.CreateAdminUser(t, testDB, "enr-lc-admin@example.com", "pw", "Admin")
	adminToken := testutil.CreateSession(t, testDB, admin)
	partID := testutil.CreatePart(t, testDB, "global", "ENR-LC-1", nil)
	setPart(t, "UPDATE parts SET manufacturer = 'Acme' WHERE id = $1", partID)

	body, status := patchPart(t, partID, "", adminToken, map[string]any{"lifecycle_status": "obsolete", "description": "Mine"})
	if status != http.StatusOK || body["lifecycle_status"] != "obsolete" {
		t.Fatalf("edit: expected 200 obsolete, got %d: %v", status, body)
	}
	if edited := strList(body["user_edited_fields"]); slices.Contains(edited, "lifecycle_status") {
		t.Errorf("lifecycle must not be pinned: %v", edited)
	}

	// A pin recorded before lifecycle stopped being protectable is ignored.
	setPart(t, "UPDATE parts SET user_edited_fields = array_append(user_edited_fields, 'lifecycle_status') WHERE id = $1", partID)

	var teamID, distID pgtype.UUID
	_ = distID.Scan(testutil.GetTestDistributorID(t, testDB))
	q := dbgen.New(testDB)
	pid, err := worker.ApplyEnrichmentResult(context.Background(), testDB, q, teamID, distID, &distributor.EnrichmentResult{
		MPN:             "ENR-LC-1",
		Manufacturer:    "Acme",
		Description:     "Distributor text",
		LifecycleStatus: distributor.LifecycleStatusNRND,
	}, nil, nil, nil)
	if err != nil || pid.String() != partID {
		t.Fatalf("enrich: pid %v err %v", pid, err)
	}
	part, err := q.GetPart(context.Background(), pid)
	if err != nil {
		t.Fatal(err)
	}
	if part.LifecycleStatus != dbgen.PartLifecycleStatusNrnd {
		t.Errorf("lifecycle = %q, want nrnd from the distributor", part.LifecycleStatus)
	}
	if part.Description == nil || *part.Description != "Mine" {
		t.Errorf("pinned description overwritten: %v", part.Description)
	}

	// The next edit drops the stale pin.
	body, status = patchPart(t, partID, "", adminToken, map[string]any{"short_description": "x"})
	if status != http.StatusOK {
		t.Fatalf("second edit: %d %v", status, body)
	}
	if edited := strList(body["user_edited_fields"]); slices.Contains(edited, "lifecycle_status") {
		t.Errorf("stale lifecycle pin survived an edit: %v", edited)
	}
}

// A blank MPN from an order line is stored as NULL, not "" — "" used to make every
// such part match every other.
func TestEnrichment_BlankMPNIsNull(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	var teamID, distID pgtype.UUID
	_ = distID.Scan(testutil.GetTestDistributorID(t, testDB))
	q := dbgen.New(testDB)
	blank := ""
	pid, err := worker.ApplyEnrichmentResult(context.Background(), testDB, q, teamID, distID, &distributor.EnrichmentResult{
		Description: "Mystery part",
	}, &blank, &blank, nil)
	if err != nil {
		t.Fatalf("enrich: %v", err)
	}
	part, _ := q.GetPart(context.Background(), pid)
	if part.Mpn != nil || part.Manufacturer != nil {
		t.Errorf("blank identity stored as %v / %v, want NULL", part.Mpn, part.Manufacturer)
	}
}

// After an exact-MPN miss, BOM resolution and the scanner match a part by an
// exact alias (here, the MPN it had before a rename).
func TestAliasMatching_BOMAndScanner(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	f := newEditFixture(t, "alias-match")
	if body, status := patchPart(t, f.partID, "", f.memberToken, map[string]any{
		"mpn": "NEW-NAME-9", "keep_old_mpn_as_alias": true,
	}); status != http.StatusOK {
		t.Fatalf("rename: %d %v", status, body)
	}

	body := resolvePreview(t, f.teamID, f.memberToken, map[string]any{
		"items": []map[string]any{{"reference_designators": "U1", "quantity": 1, "mpn": "OLD-MPN-1"}},
	})
	items := previewItems(t, body)
	if len(items) != 1 || items[0]["state"] != "auto_mpn" {
		t.Fatalf("alias line: %v", items)
	}
	if p, _ := items[0]["part"].(map[string]any); p == nil || p["part_id"] != f.partID {
		t.Errorf("alias line resolved to %v, want %s", items[0]["part"], f.partID)
	}

	member := testutil.CreateUser(t, testDB, "alias-scan@example.com", "pw", "Scanner")
	testutil.AddMember(t, testDB, f.teamID, member, "member")
	scanToken := testutil.CreateScanSession(t, testDB, member, f.teamID)
	res, status := testutil.Do(t, testEnv.Server, http.MethodPost, "/api/v1/scan/lookup",
		map[string]any{"barcode": checkBarcode("C9990001", "OLD-MPN-1")}, scanToken)
	if status != http.StatusOK || res["status"] != "found" || res["id"] != f.partID {
		t.Errorf("scan by old MPN: expected found %s, got %d: %v", f.partID, status, res)
	}
}

func TestGenericPart_FallbackDescriptionAndNullPackageDedup(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	userID := testutil.CreateUser(t, testDB, "gen-fb@example.com", "pw", "Gen")
	teamID := testutil.CreateTeam(t, testDB, userID, "member", "Gen FB Team")
	token := testutil.CreateSession(t, testDB, userID)

	mk := func() (map[string]any, int) {
		return testutil.Do(t, testEnv.Server, http.MethodPost, "/api/v1/parts/generic", map[string]any{
			"team_id":     teamID,
			"category_id": crystalsCategoryID,
			"params":      []map[string]any{{"slug": "frequency", "value": "16MHz"}},
		}, token)
	}
	body, status := mk()
	if status != http.StatusCreated {
		t.Fatalf("create: %d %v", status, body)
	}
	id, _ := body["part_id"].(string)
	part, _ := testutil.Do(t, testEnv.Server, http.MethodGet, "/api/v1/parts/"+id+"?team_id="+teamID, nil, token)
	desc, _ := part["description"].(string)
	if part["mpn"] != nil || !strings.Contains(desc, "16 MHz") || !strings.Contains(desc, "Crystal") {
		t.Errorf("fallback identity: mpn %v description %q", part["mpn"], desc)
	}

	// No package: the second identical request must find the first.
	body, status = mk()
	if status != http.StatusOK || body["part_id"] != id || body["existing"] != true {
		t.Errorf("package-less create-or-get duplicated: %d %v", status, body)
	}

	awaitActivity(t, teamID, token, "part.created")
}

func TestRegeneratePartName(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	userID := testutil.CreateUser(t, testDB, "regen@example.com", "pw", "Gen")
	teamID := testutil.CreateTeam(t, testDB, userID, "member", "Regen Team")
	token := testutil.CreateSession(t, testDB, userID)

	body, status := testutil.Do(t, testEnv.Server, http.MethodPost, "/api/v1/parts/generic", map[string]any{
		"team_id": teamID, "category_id": resistorsCategoryID, "package": "0402",
		"params": []map[string]any{{"slug": "resistance", "value": "10k"}},
	}, token)
	if status != http.StatusCreated {
		t.Fatalf("create: %d %v", status, body)
	}
	id, _ := body["part_id"].(string)

	// Correct the value parameter, then regenerate the name from it.
	if b, s := testutil.Do(t, testEnv.Server, http.MethodPost, "/api/v1/parts/"+id+"/parameters?team_id="+teamID,
		map[string]any{"name": "resistance", "value": "4.7k"}, token); s != http.StatusCreated {
		t.Fatalf("param: %d %v", s, b)
	}
	body, status = testutil.Do(t, testEnv.Server, http.MethodPost, "/api/v1/parts/"+id+"/regenerate-name?team_id="+teamID, nil, token)
	if status != http.StatusOK {
		t.Fatalf("regenerate: %d %v", status, body)
	}
	if mpn, _ := body["mpn"].(string); !strings.HasPrefix(mpn, "GEN-RES-4K7") {
		t.Errorf("regenerated mpn = %q, want GEN-RES-4K7…", mpn)
	}

	// A specific (non-generic) part can't be regenerated.
	specific := testutil.CreatePart(t, testDB, "team", "SPECIFIC-1", &teamID)
	setPart(t, "UPDATE parts SET manufacturer = 'Acme', category_id = $2 WHERE id = $1", specific, resistorsCategoryID)
	if b, s := testutil.Do(t, testEnv.Server, http.MethodPost, "/api/v1/parts/"+specific+"/regenerate-name", nil, token); s != http.StatusBadRequest {
		t.Errorf("regenerate specific: expected 400, got %d %v", s, b)
	}
}
