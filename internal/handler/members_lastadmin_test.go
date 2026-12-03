package handler_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/Yamakaja/partrack/internal/testutil"
)

// A team can never be left without an admin through the roster endpoints.
func TestMembers_LastAdminProtected(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	admin := testutil.CreateUser(t, testDB, "last-admin@example.com", "pw", "Admin")
	team := testutil.CreateTeam(t, testDB, admin, "admin", "Last Admin Team")
	adminToken := testutil.CreateSession(t, testDB, admin)
	member := testutil.CreateUser(t, testDB, "last-member@example.com", "pw", "Member")
	testutil.AddMember(t, testDB, team, member, "member")

	self := fmt.Sprintf("/api/v1/teams/%s/members/%s", team, admin)
	body, status := testutil.Do(t, testEnv.Server, http.MethodPatch, self, map[string]any{"role": "member"}, adminToken)
	if status != http.StatusConflict || body["code"] != "LAST_ADMIN" {
		t.Errorf("demote last admin: expected 409 LAST_ADMIN, got %d: %v", status, body)
	}
	body, status = testutil.Do(t, testEnv.Server, http.MethodDelete, self, nil, adminToken)
	if status != http.StatusConflict || body["code"] != "LAST_ADMIN" {
		t.Errorf("remove last admin: expected 409 LAST_ADMIN, got %d: %v", status, body)
	}

	// Promote a second admin; now the first may step down.
	if _, status := testutil.Do(t, testEnv.Server, http.MethodPatch,
		fmt.Sprintf("/api/v1/teams/%s/members/%s", team, member), map[string]any{"role": "admin"}, adminToken); status != http.StatusOK {
		t.Fatalf("promote member: expected 200, got %d", status)
	}
	if body, status := testutil.Do(t, testEnv.Server, http.MethodPatch, self, map[string]any{"role": "member"}, adminToken); status != http.StatusOK {
		t.Errorf("demote with another admin present: expected 200, got %d: %v", status, body)
	}
}

// An instance admin may change their own stored role (their flag keeps them
// team admin), within the last-admin rule.
func TestMembers_InstanceAdminChangesOwnRole(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	siteAdmin := testutil.CreateAdminUser(t, testDB, "own-role-admin@example.com", "pw", "Site Admin")
	team := testutil.CreateTeam(t, testDB, siteAdmin, "admin", "Own Role Team")
	token := testutil.CreateSession(t, testDB, siteAdmin)
	other := testutil.CreateUser(t, testDB, "own-role-other@example.com", "pw", "Other")
	testutil.AddMember(t, testDB, team, other, "admin")

	body, status := testutil.Do(t, testEnv.Server, http.MethodPatch,
		fmt.Sprintf("/api/v1/teams/%s/members/%s", team, siteAdmin), map[string]any{"role": "viewer"}, token)
	if status != http.StatusOK || body["role"] != "viewer" {
		t.Fatalf("instance admin demotes self: expected 200 viewer, got %d: %v", status, body)
	}
	// Still able to manage the roster through the instance-admin flag.
	if _, status := testutil.Do(t, testEnv.Server, http.MethodPatch,
		fmt.Sprintf("/api/v1/teams/%s/members/%s", team, siteAdmin), map[string]any{"role": "admin"}, token); status != http.StatusOK {
		t.Errorf("instance admin re-promotes self: expected 200, got %d", status)
	}
}
