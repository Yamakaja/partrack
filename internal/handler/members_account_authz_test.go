package handler_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/Yamakaja/partrack/internal/testutil"
)

// A team admin manages their team's roster and nothing account-level: every
// account action is refused (the old team-route deactivate is gone), the
// target account is left untouched, and adding a member never creates an
// account. An instance admin can still do all of it.
func TestMembers_TeamAdminHasNoAccountManagement(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	teamAdmin := testutil.CreateUser(t, testDB, "acct-tadmin@example.com", "pw", "Team Admin")
	team := testutil.CreateTeam(t, testDB, teamAdmin, "admin", "Account Authz")
	tadminToken := testutil.CreateSession(t, testDB, teamAdmin)
	member := testutil.CreateUser(t, testDB, "acct-member@example.com", "pw", "Member")
	testutil.AddMember(t, testDB, team, member, "member")
	memberSession := testutil.CreateSession(t, testDB, member)
	memberScan := testutil.CreateScanSession(t, testDB, member, team)

	userCount := func() int {
		var n int
		if err := testDB.QueryRow(context.Background(), `SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	usersBefore := userCount()

	// The team-route deactivate no longer exists.
	if _, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/members/%s/deactivate", team, member), nil, tadminToken); status != http.StatusNotFound && status != http.StatusMethodNotAllowed {
		t.Errorf("team-route deactivate: expected 404/405, got %d", status)
	}

	// Every instance-level account action is 403 for a team admin, including
	// on a member of their own team.
	forbidden := []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/v1/admin/users", nil},
		{http.MethodPost, "/api/v1/admin/users", map[string]any{"display_name": "New", "email": "acct-new@example.com", "password": "pw"}},
		{http.MethodGet, "/api/v1/admin/users/" + member, nil},
		{http.MethodPatch, "/api/v1/admin/users/" + member, map[string]any{"is_active": false}},
		{http.MethodPatch, "/api/v1/admin/users/" + member, map[string]any{"display_name": "Renamed", "email": "acct-renamed@example.com"}},
		{http.MethodPatch, "/api/v1/admin/users/" + member, map[string]any{"is_admin": true}},
		{http.MethodPost, "/api/v1/admin/users/" + member + "/set-password", map[string]any{"password": "hijacked"}},
		{http.MethodPost, "/api/v1/admin/users/" + member + "/password-reset-link", nil},
	}
	for _, f := range forbidden {
		if body, status := testutil.Do(t, testEnv.Server, f.method, f.path, f.body, tadminToken); status != http.StatusForbidden {
			t.Errorf("team admin %s %s %v: expected 403, got %d: %v", f.method, f.path, f.body, status, body)
		}
	}

	// Nothing about the account changed.
	var active bool
	var name, email string
	var resetTokens int
	if err := testDB.QueryRow(context.Background(),
		`SELECT is_active, display_name, email FROM users WHERE id = $1`, member).Scan(&active, &name, &email); err != nil {
		t.Fatal(err)
	}
	if !active || name != "Member" || email != "acct-member@example.com" {
		t.Errorf("member account changed: active=%v name=%q email=%q", active, name, email)
	}
	_ = testDB.QueryRow(context.Background(),
		`SELECT COUNT(*) FROM password_reset_tokens WHERE user_id = $1`, member).Scan(&resetTokens)
	if resetTokens != 0 {
		t.Errorf("reset tokens minted for member: %d", resetTokens)
	}
	if _, status := testutil.Do(t, testEnv.Server, http.MethodPost, "/api/v1/auth/login",
		map[string]any{"email": "acct-member@example.com", "password": "pw"}, ""); status != http.StatusOK {
		t.Errorf("member's password should be unchanged: login got %d", status)
	}
	if _, status := testutil.Do(t, testEnv.Server, http.MethodGet, "/api/v1/auth/me", nil, memberSession); status != http.StatusOK {
		t.Errorf("member's session should survive: got %d", status)
	}
	if !scanSessionAlive(t, memberScan) {
		t.Error("member's scan session should survive")
	}

	// Adding a member attaches an existing account; an unknown id is 404 and
	// creates nothing.
	if body, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/members", team),
		map[string]any{"user_id": "01900000-0000-7000-8000-000000000000", "role": "member"}, tadminToken); status != http.StatusNotFound {
		t.Errorf("add unknown user: expected 404, got %d: %v", status, body)
	}
	if got := userCount(); got != usersBefore {
		t.Errorf("user count changed %d → %d", usersBefore, got)
	}

	// Roster management still works for the team admin.
	outsider := testutil.CreateUser(t, testDB, "acct-outsider@example.com", "pw", "Outsider")
	if body, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/members", team),
		map[string]any{"user_id": outsider, "role": "viewer"}, tadminToken); status != http.StatusCreated {
		t.Errorf("add existing user: expected 201, got %d: %v", status, body)
	}
	if body, status := testutil.Do(t, testEnv.Server, http.MethodPatch,
		fmt.Sprintf("/api/v1/teams/%s/members/%s", team, outsider),
		map[string]any{"role": "purchaser"}, tadminToken); status != http.StatusOK || body["role"] != "purchaser" {
		t.Errorf("change role: expected 200 purchaser, got %d: %v", status, body)
	}
	if _, status := testutil.Do(t, testEnv.Server, http.MethodDelete,
		fmt.Sprintf("/api/v1/teams/%s/members/%s", team, outsider), nil, tadminToken); status != http.StatusNoContent {
		t.Errorf("remove member: expected 204, got %d", status)
	}

	// The instance admin can still deactivate, which revokes everything.
	siteAdmin := testutil.CreateAdminUser(t, testDB, "acct-site@example.com", "pw", "Site")
	siteToken := testutil.CreateSession(t, testDB, siteAdmin)
	if body, status := testutil.Do(t, testEnv.Server, http.MethodPatch, "/api/v1/admin/users/"+member,
		map[string]any{"is_active": false}, siteToken); status != http.StatusOK || body["is_active"] != false {
		t.Fatalf("instance admin deactivate: expected 200, got %d: %v", status, body)
	}
	if scanSessionAlive(t, memberScan) {
		t.Error("deactivation should revoke the scan session")
	}
	if _, status := testutil.Do(t, testEnv.Server, http.MethodGet, "/api/v1/auth/me", nil, memberSession); status != http.StatusUnauthorized {
		t.Errorf("deactivation should revoke the browser session: got %d", status)
	}
}
