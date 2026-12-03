package handler_test

import (
	"net/http"
	"testing"

	"github.com/Yamakaja/partrack/internal/testutil"
)

// The user directory exists for adding team members, so only those who can add
// members may search it: admins of some team, and instance admins. Members and
// viewers must not be able to enumerate other users' names and emails.
func TestSearchUsers_OnlyTeamAdmins(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })

	teamAdmin := testutil.CreateUser(t, testDB, "dir-admin@example.com", "pw", "Dir Admin")
	member := testutil.CreateUser(t, testDB, "dir-member@example.com", "pw", "Dir Member")
	viewer := testutil.CreateUser(t, testDB, "dir-viewer@example.com", "pw", "Dir Viewer")
	loner := testutil.CreateUser(t, testDB, "dir-loner@example.com", "pw", "Dir Loner")
	siteAdmin := testutil.CreateAdminUser(t, testDB, "dir-site@example.com", "pw", "Dir Site")

	team := testutil.CreateTeam(t, testDB, teamAdmin, "admin", "Directory Team")
	testutil.AddMember(t, testDB, team, member, "member")
	testutil.AddMember(t, testDB, team, viewer, "viewer")

	const path = "/api/v1/users/search?q=dir-"
	cases := []struct {
		name   string
		userID string
		want   int
	}{
		{"team admin", teamAdmin, http.StatusOK},
		{"instance admin on no team", siteAdmin, http.StatusOK},
		{"member", member, http.StatusForbidden},
		{"viewer", viewer, http.StatusForbidden},
		{"user on no team", loner, http.StatusForbidden},
	}
	for _, c := range cases {
		body, status := testutil.Do(t, testEnv.Server, http.MethodGet, path, nil, testutil.CreateSession(t, testDB, c.userID))
		if status != c.want {
			t.Errorf("%s: status %d, want %d", c.name, status, c.want)
			continue
		}
		if status == http.StatusOK {
			if users, _ := body["users"].([]any); len(users) == 0 {
				t.Errorf("%s: no users returned for q=dir-", c.name)
			}
		}
	}
}
