package handler_test

import (
	"context"
	"net/http"
	"net/url"
	"sort"
	"testing"

	"github.com/Yamakaja/partrack/internal/testutil"
)

// seedSearchParts inserts a small catalog whose words are spread across fields,
// so a multi-word query only matches when the words are ANDed across fields
// rather than required to sit together in one of them.
func seedSearchParts(t *testing.T) (token, teamID string) {
	t.Helper()
	userID := testutil.CreateUser(t, testDB, "search-words@example.com", "pw", "Search")
	teamID = testutil.CreateTeam(t, testDB, userID, "member", "Search Team")
	token = testutil.CreateSession(t, testDB, userID)

	ctx := context.Background()
	for _, p := range []struct{ mpn, mfr, desc, pkg, canonical string }{
		{"RC0402FR-0710KL", "Yageo", "RES SMD 10K OHM 1% 1/16W", "0402 (1005 Metric)", "0402"},
		{"ERJ-2RKF1002X", "Panasonic", "RES SMD 10K OHM 1% 1/10W", "0402 (1005 Metric)", "0402"},
		{"RC0603FR-0710KL", "Yageo", "RES SMD 10K OHM 1% 1/10W", "0603 (1608 Metric)", "0603"},
		{"GRM155R71C104KA88D", "Murata", "CAP CER 0.1UF 16V X7R", "0402 (1005 Metric)", "0402"},
	} {
		if _, err := testDB.Exec(ctx,
			`INSERT INTO parts (scope, mpn, manufacturer, description, package, canonical_package)
			 VALUES ('global', $1, $2, $3, $4, $5)`,
			p.mpn, p.mfr, p.desc, p.pkg, p.canonical); err != nil {
			t.Fatalf("seed part: %v", err)
		}
	}
	return token, teamID
}

func listMPNs(t *testing.T, token string, q url.Values) []string {
	t.Helper()
	body, status := testutil.Do(t, testEnv.Server, http.MethodGet, "/api/v1/parts?"+q.Encode(), nil, token)
	if status != http.StatusOK {
		t.Fatalf("GET /parts?%s: %d %v", q.Encode(), status, body)
	}
	items, _ := body["items"].([]any)
	out := make([]string, 0, len(items))
	for _, it := range items {
		if m, ok := it.(map[string]any)["mpn"].(string); ok {
			out = append(out, m)
		}
	}
	sort.Strings(out)
	if total := int(body["total"].(float64)); total != len(out) {
		t.Errorf("total %d disagrees with %d rows for %s", total, len(out), q.Encode())
	}
	return out
}

func TestListParts_MultiWordQueryANDsWordsAcrossFields(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	token, teamID := seedSearchParts(t)

	cases := []struct {
		q    string
		want []string
	}{
		// manufacturer + description word: no single field holds both.
		{"yageo 10k", []string{"RC0402FR-0710KL", "RC0603FR-0710KL"}},
		// A package word matches the package column, not only descriptions.
		{"10k 0603", []string{"RC0603FR-0710KL"}},
		{"  murata   x7r  ", []string{"GRM155R71C104KA88D"}},
		// Every word must match: one unknown word empties the result.
		{"yageo nonsense", []string{}},
		// A single word behaves exactly as the old substring match did.
		{"ERJ", []string{"ERJ-2RKF1002X"}},
	}
	for _, c := range cases {
		q := url.Values{"team_id": {teamID}, "q": {c.q}}
		got := listMPNs(t, token, q)
		if len(got) != len(c.want) {
			t.Errorf("q=%q: got %v, want %v", c.q, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("q=%q: got %v, want %v", c.q, got, c.want)
				break
			}
		}
	}
}

func TestListParts_PackageFilterMatchesCanonicalPackage(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	token, teamID := seedSearchParts(t)

	got := listMPNs(t, token, url.Values{"team_id": {teamID}, "package": {"0402"}, "q": {"10k"}})
	want := []string{"ERJ-2RKF1002X", "RC0402FR-0710KL"}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("package=0402 q=10k: got %v, want %v", got, want)
	}
	// The raw value still matches exactly.
	got = listMPNs(t, token, url.Values{"team_id": {teamID}, "package": {"0603 (1608 Metric)"}})
	if len(got) != 1 || got[0] != "RC0603FR-0710KL" {
		t.Errorf("raw package filter: got %v", got)
	}
}

func TestGlobalSearch_MultiWordAndLimit(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	token, teamID := seedSearchParts(t)

	body, status := testutil.Do(t, testEnv.Server, http.MethodGet,
		"/api/v1/teams/"+teamID+"/search?q="+url.QueryEscape("yageo 10k"), nil, token)
	if status != http.StatusOK {
		t.Fatalf("search: %d %v", status, body)
	}
	if parts := body["parts"].([]any); len(parts) != 2 {
		t.Errorf("multi-word global search: got %d parts, want 2: %v", len(parts), parts)
	}

	// Default caps parts at 5; ?limit raises it, and also lowers it.
	body, _ = testutil.Do(t, testEnv.Server, http.MethodGet,
		"/api/v1/teams/"+teamID+"/search?q=res&limit=1", nil, token)
	if parts := body["parts"].([]any); len(parts) != 1 {
		t.Errorf("limit=1: got %d parts", len(parts))
	}
	body, _ = testutil.Do(t, testEnv.Server, http.MethodGet,
		"/api/v1/teams/"+teamID+"/search?q=res&limit=20", nil, token)
	if parts := body["parts"].([]any); len(parts) != 3 {
		t.Errorf("limit=20: got %d parts, want all 3 resistors", len(parts))
	}

	_, status = testutil.Do(t, testEnv.Server, http.MethodGet,
		"/api/v1/teams/"+teamID+"/search?q=res&limit=zero", nil, token)
	if status != http.StatusBadRequest {
		t.Errorf("bad limit: got %d, want 400", status)
	}
}
