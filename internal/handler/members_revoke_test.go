package handler_test

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Yamakaja/partrack/internal/config"
	"github.com/Yamakaja/partrack/internal/testutil"
	"github.com/jackc/pgx/v5/pgtype"
)

// scanSessionID returns the id of the user's scan session in the team.
func scanSessionID(t *testing.T, userID, teamID string) string {
	t.Helper()
	var id string
	if err := testDB.QueryRow(context.Background(),
		`SELECT id::text FROM scan_sessions WHERE user_id = $1 AND team_id = $2`, userID, teamID).Scan(&id); err != nil {
		t.Fatalf("scan session id: %v", err)
	}
	return id
}

// expectRevoked waits for the phone stream channel to carry session_revoked
// and then close.
func expectRevoked(t *testing.T, ch <-chan []byte, what string) {
	t.Helper()
	gotMsg := false
	deadline := time.After(2 * time.Second)
	for {
		select {
		case msg, open := <-ch:
			if !open {
				if !gotMsg {
					t.Errorf("%s: stream closed without session_revoked", what)
				}
				return
			}
			if strings.Contains(string(msg), `"session_revoked"`) {
				gotMsg = true
			}
		case <-deadline:
			t.Errorf("%s: phone stream not closed", what)
			return
		}
	}
}

func scanSessionAlive(t *testing.T, token string) bool {
	t.Helper()
	_, status := testutil.Do(t, testEnv.Server, http.MethodGet, "/api/v1/scan/session", nil, token)
	return status == http.StatusOK
}

// Removing a member ends their phone sessions in that team (and disconnects
// the phone); deactivating a user ends them in every team.
func TestMembers_RemovalAndDeactivationRevokeScanSessions(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	admin := testutil.CreateUser(t, testDB, "rev-admin@example.com", "pw", "Admin")
	teamA := testutil.CreateTeam(t, testDB, admin, "admin", "Revoke A")
	teamB := testutil.CreateTeam(t, testDB, admin, "admin", "Revoke B")
	adminToken := testutil.CreateSession(t, testDB, admin)
	member := testutil.CreateUser(t, testDB, "rev-member@example.com", "pw", "Member")
	testutil.AddMember(t, testDB, teamA, member, "member")
	testutil.AddMember(t, testDB, teamB, member, "member")

	tokA := testutil.CreateScanSession(t, testDB, member, teamA)
	tokB := testutil.CreateScanSession(t, testDB, member, teamB)
	idA, idB := scanSessionID(t, member, teamA), scanSessionID(t, member, teamB)
	if !scanSessionAlive(t, tokA) || !scanSessionAlive(t, tokB) { // also warms the token cache
		t.Fatal("scan sessions should start alive")
	}
	chA, cleanupA := testEnv.Handler.ScanHub.Register(idA, "", "")
	defer cleanupA()

	if _, status := testutil.Do(t, testEnv.Server, http.MethodDelete,
		fmt.Sprintf("/api/v1/teams/%s/members/%s", teamA, member), nil, adminToken); status != http.StatusNoContent {
		t.Fatalf("remove member: expected 204, got %d", status)
	}
	expectRevoked(t, chA, "removal")
	if scanSessionAlive(t, tokA) {
		t.Error("scan session in the team left should be revoked")
	}
	if !scanSessionAlive(t, tokB) {
		t.Error("scan session in another team should survive a removal")
	}

	chB, cleanupB := testEnv.Handler.ScanHub.Register(idB, "", "")
	defer cleanupB()
	siteAdmin := testutil.CreateAdminUser(t, testDB, "rev-site@example.com", "pw", "Site")
	siteToken := testutil.CreateSession(t, testDB, siteAdmin)
	if body, status := testutil.Do(t, testEnv.Server, http.MethodPatch, "/api/v1/admin/users/"+member,
		map[string]any{"is_active": false}, siteToken); status != http.StatusOK {
		t.Fatalf("deactivate: expected 200, got %d: %v", status, body)
	}
	expectRevoked(t, chB, "deactivation")
	if scanSessionAlive(t, tokB) {
		t.Error("deactivation should revoke every scan session")
	}
	var n int
	_ = testDB.QueryRow(context.Background(), `SELECT COUNT(*) FROM scan_sessions WHERE user_id = $1`, member).Scan(&n)
	if n != 0 {
		t.Errorf("scan sessions left after deactivation: %d", n)
	}
}

// An LDAP sync that drops a directory-managed membership revokes the user's
// scan sessions in that team; a manual membership it leaves alone keeps them.
func TestMembers_LDAPSyncRemovalRevokesScanSessions(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	admin := testutil.CreateUser(t, testDB, "ldrev-admin@example.com", "pw", "Admin")
	dirTeam := testutil.CreateTeam(t, testDB, admin, "admin", "Directory Team")
	manualTeam := testutil.CreateTeam(t, testDB, admin, "admin", "Manual Team")
	user := testutil.CreateUser(t, testDB, "ldrev-user@example.com", "pw", "User")
	testutil.AddMember(t, testDB, dirTeam, user, "member")
	testutil.AddMember(t, testDB, manualTeam, user, "member")
	if _, err := testDB.Exec(context.Background(),
		`UPDATE team_memberships SET directory_managed = TRUE WHERE team_id = $1 AND user_id = $2`, dirTeam, user); err != nil {
		t.Fatal(err)
	}
	dirTok := testutil.CreateScanSession(t, testDB, user, dirTeam)
	manualTok := testutil.CreateScanSession(t, testDB, user, manualTeam)
	ch, cleanup := testEnv.Handler.ScanHub.Register(scanSessionID(t, user, dirTeam), "", "")
	defer cleanup()

	cfg := config.LDAPProvider{Name: "corp", GroupMappings: []config.LDAPGroupMapping{
		{Group: "cn=dir,dc=example", Team: "Directory Team", Role: "member"},
		{Group: "cn=manual,dc=example", Team: "Manual Team", Role: "member"},
	}}
	var uid pgtype.UUID
	_ = uid.Scan(user)
	// The user is in neither group any more.
	if err := testEnv.Handler.SyncLDAPGroupsForTest(context.Background(), cfg, uid, nil); err != nil {
		t.Fatalf("sync: %v", err)
	}
	expectRevoked(t, ch, "ldap removal")
	if scanSessionAlive(t, dirTok) {
		t.Error("scan session in the directory team should be revoked")
	}
	if !scanSessionAlive(t, manualTok) {
		t.Error("manual membership survives the sync, so its scan session should too")
	}
}

// The team-route deactivation also revokes the user's scan sessions.
func TestMembers_TeamDeactivateRevokesScanSessions(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	admin := testutil.CreateUser(t, testDB, "trev-admin@example.com", "pw", "Admin")
	team := testutil.CreateTeam(t, testDB, admin, "admin", "Team Revoke")
	adminToken := testutil.CreateSession(t, testDB, admin)
	member := testutil.CreateUser(t, testDB, "trev-member@example.com", "pw", "Member")
	testutil.AddMember(t, testDB, team, member, "member")
	tok := testutil.CreateScanSession(t, testDB, member, team)
	if !scanSessionAlive(t, tok) {
		t.Fatal("scan session should start alive")
	}
	if _, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/members/%s/deactivate", team, member), nil, adminToken); status != http.StatusNoContent {
		t.Fatalf("deactivate: expected 204, got %d", status)
	}
	if scanSessionAlive(t, tok) {
		t.Error("deactivation should revoke the scan session")
	}
}

// Deactivating a team's last active admin is refused with the affected teams
// listed; a deactivated admin does not count as one, for deactivation and for
// demotion/removal alike.
func TestMembers_DeactivateLastActiveAdmin(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	siteAdmin := testutil.CreateAdminUser(t, testDB, "dla-site@example.com", "pw", "Site")
	siteToken := testutil.CreateSession(t, testDB, siteAdmin)
	alice := testutil.CreateUser(t, testDB, "dla-alice@example.com", "pw", "Alice")
	solo := testutil.CreateTeam(t, testDB, alice, "admin", "Solo Team")
	shared := testutil.CreateTeam(t, testDB, alice, "admin", "Shared Team")
	bob := testutil.CreateUser(t, testDB, "dla-bob@example.com", "pw", "Bob")
	testutil.AddMember(t, testDB, shared, bob, "admin")
	bobToken := testutil.CreateSession(t, testDB, bob)

	deactivate := func(userID string) (map[string]any, int) {
		return testutil.Do(t, testEnv.Server, http.MethodPatch, "/api/v1/admin/users/"+userID,
			map[string]any{"is_active": false}, siteToken)
	}
	teamsOf := func(body map[string]any) []string {
		raw, _ := body["teams"].([]any)
		var out []string
		for _, x := range raw {
			m, _ := x.(map[string]any)
			out = append(out, fmt.Sprint(m["id"], "/", m["name"]))
		}
		return out
	}

	body, status := deactivate(alice)
	if status != http.StatusConflict || body["code"] != "LAST_ADMIN" {
		t.Fatalf("deactivate last admin: expected 409 LAST_ADMIN, got %d: %v", status, body)
	}
	if got, want := teamsOf(body), []string{solo + "/Solo Team"}; !slices.Equal(got, want) {
		t.Errorf("teams = %v, want %v", got, want)
	}
	// The team-route deactivation applies the same rule.
	body, status = testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/members/%s/deactivate", shared, alice), nil, bobToken)
	if status != http.StatusConflict || body["code"] != "LAST_ADMIN" {
		t.Errorf("team-route deactivate last admin: expected 409, got %d: %v", status, body)
	}

	// A second admin who is deactivated does not count.
	carol := testutil.CreateUser(t, testDB, "dla-carol@example.com", "pw", "Carol")
	testutil.AddMember(t, testDB, solo, carol, "admin")
	if body, status := deactivate(carol); status != http.StatusOK {
		t.Fatalf("deactivate carol (alice still active): expected 200, got %d: %v", status, body)
	}
	if body, status := deactivate(carol); status != http.StatusOK {
		t.Errorf("re-deactivating an inactive user: expected 200, got %d: %v", status, body)
	}
	if _, status := deactivate(alice); status != http.StatusConflict {
		t.Errorf("deactivate alice with only an inactive co-admin: expected 409, got %d", status)
	}
	aliceToken := testutil.CreateSession(t, testDB, alice)
	self := fmt.Sprintf("/api/v1/teams/%s/members/%s", solo, alice)
	if body, status := testutil.Do(t, testEnv.Server, http.MethodPatch, self, map[string]any{"role": "member"}, aliceToken); status != http.StatusConflict || body["code"] != "LAST_ADMIN" {
		t.Errorf("demote alice with only an inactive co-admin: expected 409 LAST_ADMIN, got %d: %v", status, body)
	}
	if body, status := testutil.Do(t, testEnv.Server, http.MethodDelete, self, nil, aliceToken); status != http.StatusConflict || body["code"] != "LAST_ADMIN" {
		t.Errorf("remove alice with only an inactive co-admin: expected 409 LAST_ADMIN, got %d: %v", status, body)
	}

	// With an active co-admin in every team, alice may go.
	dave := testutil.CreateUser(t, testDB, "dla-dave@example.com", "pw", "Dave")
	testutil.AddMember(t, testDB, solo, dave, "admin")
	if body, status := deactivate(alice); status != http.StatusOK || body["is_active"] != false {
		t.Errorf("deactivate with active co-admins: expected 200, got %d: %v", status, body)
	}
}
