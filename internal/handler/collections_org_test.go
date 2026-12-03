package handler_test

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/Yamakaja/partrack/internal/testutil"
)

// List organisation: per-user pins and last-use stamps, and the order they
// produce. All of it is the *reader's* state — these tests pin down that it
// never crosses between users and never resurrects a list the user can't see.

func collectionByID(lists []map[string]any, id string) map[string]any {
	for _, c := range lists {
		if c["id"] == id {
			return c
		}
	}
	return nil
}

func collectionIDs(lists []map[string]any) []string {
	out := make([]string, 0, len(lists))
	for _, c := range lists {
		out = append(out, c["id"].(string))
	}
	return out
}

func assertOrder(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("%s order:\n got  %v\n want %v", what, got, want)
	}
}

func markOpened(t *testing.T, teamID, collID, token string, wantStatus int) {
	t.Helper()
	body, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/collections/%s/opened", teamID, collID), nil, token)
	if status != wantStatus {
		t.Fatalf("mark opened: want %d, got %d %v", wantStatus, status, body)
	}
}

func setPinned(t *testing.T, teamID, collID, token string, pinned bool, wantStatus int) {
	t.Helper()
	method := http.MethodPut
	if !pinned {
		method = http.MethodDelete
	}
	body, status := testutil.Do(t, testEnv.Server, method,
		fmt.Sprintf("/api/v1/teams/%s/collections/%s/pin", teamID, collID), nil, token)
	if status != wantStatus {
		t.Fatalf("pin=%v: want %d, got %d %v", pinned, wantStatus, status, body)
	}
}

func TestListOrg_PinAndOpenedArePerUser(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	f := newSharedListFixture(t, "org-iso")
	f.share(t, true)

	// Creating counts as opening — for the creator only.
	own := collectionByID(listCollectionsAs(t, f.teamID, f.ownerTok), f.collID)
	if own["opened_by_me"] != true || own["last_opened_at"] == nil || own["pinned"] != false {
		t.Fatalf("owner state after create: %v", own)
	}
	mate := collectionByID(listCollectionsAs(t, f.teamID, f.mateTok), f.collID)
	if mate["opened_by_me"] != false || mate["last_opened_at"] != nil || mate["pinned"] != false {
		t.Fatalf("teammate sees state they never made: %v", mate)
	}

	// The teammate pins and opens it; the owner's view and the third member's
	// are untouched.
	setPinned(t, f.teamID, f.collID, f.mateTok, true, http.StatusOK)
	markOpened(t, f.teamID, f.collID, f.mateTok, http.StatusOK)
	mate = collectionByID(listCollectionsAs(t, f.teamID, f.mateTok), f.collID)
	if mate["pinned"] != true || mate["opened_by_me"] != true {
		t.Errorf("teammate state after pin+open: %v", mate)
	}
	ownAfter := collectionByID(listCollectionsAs(t, f.teamID, f.ownerTok), f.collID)
	if ownAfter["pinned"] != false || ownAfter["last_opened_at"] != own["last_opened_at"] {
		t.Errorf("owner state moved with the teammate's: before %v after %v", own, ownAfter)
	}
	third := collectionByID(listCollectionsAs(t, f.teamID, f.thirdTok), f.collID)
	if third["pinned"] != false || third["opened_by_me"] != false {
		t.Errorf("third member sees the teammate's state: %v", third)
	}

	// Detail reads carry the reader's own state too.
	body, _ := testutil.Do(t, testEnv.Server, http.MethodGet, f.collPath, nil, f.mateTok)
	if body["pinned"] != true || body["opened_by_me"] != true {
		t.Errorf("teammate detail state: pinned=%v opened=%v", body["pinned"], body["opened_by_me"])
	}
	body, _ = testutil.Do(t, testEnv.Server, http.MethodGet, f.collPath, nil, f.thirdTok)
	if body["pinned"] != false || body["opened_by_me"] != false {
		t.Errorf("third detail state: pinned=%v opened=%v", body["pinned"], body["opened_by_me"])
	}

	// Unpin is idempotent and per user.
	setPinned(t, f.teamID, f.collID, f.mateTok, false, http.StatusOK)
	setPinned(t, f.teamID, f.collID, f.mateTok, false, http.StatusOK)
	if c := collectionByID(listCollectionsAs(t, f.teamID, f.mateTok), f.collID); c["pinned"] != false {
		t.Errorf("unpin left pinned=%v", c["pinned"])
	}
}

func TestListOrg_WorkingAListCountsAsOpening(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	f := newSharedListFixture(t, "org-work")
	f.share(t, true)

	// The third member ticks the shared row without ever "opening" it via the
	// panel: their tick is a use, the teammate's state stays empty.
	if _, status := testutil.Do(t, testEnv.Server, http.MethodPatch, f.itemPath,
		map[string]any{"checked": true}, f.thirdTok); status != http.StatusOK {
		t.Fatalf("tick: %d", status)
	}
	if c := collectionByID(listCollectionsAs(t, f.teamID, f.thirdTok), f.collID); c["opened_by_me"] != true {
		t.Errorf("ticking did not record a use: %v", c)
	}
	if c := collectionByID(listCollectionsAs(t, f.teamID, f.mateTok), f.collID); c["opened_by_me"] != false {
		t.Errorf("another user's tick leaked into the teammate's state: %v", c)
	}
}

func TestListOrg_Ordering(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	f := newSharedListFixture(t, "org-order") // owner's "Bench pile" = f.collID
	a := f.collID
	b := createCollectionViaAPI(t, f.teamID, f.ownerTok, "B")
	c := createCollectionViaAPI(t, f.teamID, f.ownerTok, "C")

	// Creation opened them in order a, b, c → most recent first.
	assertOrder(t, "after create", collectionIDs(listCollectionsAs(t, f.teamID, f.ownerTok)), c, b, a)

	// Opening a moves it to the top.
	markOpened(t, f.teamID, a, f.ownerTok, http.StatusOK)
	assertOrder(t, "after open a", collectionIDs(listCollectionsAs(t, f.teamID, f.ownerTok)), a, c, b)

	// Pinning b puts it above everything, regardless of recency.
	setPinned(t, f.teamID, b, f.ownerTok, true, http.StatusOK)
	assertOrder(t, "after pin b", collectionIDs(listCollectionsAs(t, f.teamID, f.ownerTok)), b, a, c)

	// Teammate-shared lists the owner never opened sort last, by updated_at.
	body, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/collections", f.teamID),
		map[string]any{"name": "Mate 1", "shared": true}, f.mateTok)
	if status != http.StatusCreated {
		t.Fatalf("mate create: %d %v", status, body)
	}
	m1 := body["id"].(string)
	body, _ = testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/collections", f.teamID),
		map[string]any{"name": "Mate 2", "shared": true}, f.mateTok)
	m2 := body["id"].(string)
	// m1 changes after m2 was created, so it is the more recently updated.
	if _, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/collections/%s/items", f.teamID, m1),
		map[string]any{"part_id": f.partID}, f.mateTok); status != http.StatusCreated {
		t.Fatalf("mate add: %d", status)
	}
	lists := listCollectionsAs(t, f.teamID, f.ownerTok)
	assertOrder(t, "with never-opened shared", collectionIDs(lists), b, a, c, m1, m2)
	for _, id := range []string{m1, m2} {
		if got := collectionByID(lists, id); got["opened_by_me"] != false {
			t.Errorf("never-opened shared list %s flagged opened: %v", id, got)
		}
	}

	// Opening a shared list ranks it among the opened ones; pinning one beats
	// the owner's own lists.
	markOpened(t, f.teamID, m2, f.ownerTok, http.StatusOK)
	assertOrder(t, "after open m2", collectionIDs(listCollectionsAs(t, f.teamID, f.ownerTok)), b, m2, a, c, m1)
	setPinned(t, f.teamID, m1, f.ownerTok, true, http.StatusOK)
	// Among pins the same recency rule applies (b was opened, m1 never).
	assertOrder(t, "after pin m1", collectionIDs(listCollectionsAs(t, f.teamID, f.ownerTok)), b, m1, m2, a, c)

	// The teammate's own order is theirs: their lists by their creation, the
	// owner's pins irrelevant.
	mateOrder := collectionIDs(listCollectionsAs(t, f.teamID, f.mateTok))
	assertOrder(t, "teammate", mateOrder, m2, m1)
}

func TestListOrg_StateOnInvisibleListDisappears(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	f := newSharedListFixture(t, "org-gone")
	f.share(t, true)
	setPinned(t, f.teamID, f.collID, f.mateTok, true, http.StatusOK)
	markOpened(t, f.teamID, f.collID, f.mateTok, http.StatusOK)

	// Unshared: the pin does not surface it, and nothing reaches it.
	f.share(t, false)
	if got := listCollectionsAs(t, f.teamID, f.mateTok); len(got) != 0 {
		t.Fatalf("unshared list surfaced through the teammate's pin: %v", got)
	}
	setPinned(t, f.teamID, f.collID, f.mateTok, true, http.StatusNotFound)
	setPinned(t, f.teamID, f.collID, f.mateTok, false, http.StatusNotFound)
	markOpened(t, f.teamID, f.collID, f.mateTok, http.StatusNotFound)

	// Archived (which also unshares): the same.
	f.share(t, true)
	if _, status := testutil.Do(t, testEnv.Server, http.MethodPatch, f.collPath,
		map[string]any{"archived": true}, f.ownerTok); status != http.StatusOK {
		t.Fatalf("archive: %d", status)
	}
	if got := listCollectionsAs(t, f.teamID, f.mateTok); len(got) != 0 {
		t.Fatalf("archived list surfaced for the teammate: %v", got)
	}

	// Deleted: the state rows go with the list.
	if _, status := testutil.Do(t, testEnv.Server, http.MethodDelete, f.collPath, nil, f.ownerTok); status != http.StatusNoContent {
		t.Fatalf("delete: %d", status)
	}
	var n int
	if err := testDB.QueryRow(context.Background(),
		`SELECT count(*) FROM part_collection_user_state WHERE collection_id = $1`, f.collID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("%d state rows outlived the deleted list", n)
	}
}

// A list link (/teams/:teamId/lists/:listId) resolves through GET
// /collections/{id}; every way of not being allowed to see the list must be a
// plain 404 (or 403 for a team the user is not in), never the list.
func TestListOrg_LinkTargetVisibility(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	f := newSharedListFixture(t, "org-link")

	// Private: 404 for a teammate.
	if _, status := testutil.Do(t, testEnv.Server, http.MethodGet, f.collPath, nil, f.mateTok); status != http.StatusNotFound {
		t.Errorf("private list via link: want 404, got %d", status)
	}
	// Shared: resolves.
	f.share(t, true)
	if _, status := testutil.Do(t, testEnv.Server, http.MethodGet, f.collPath, nil, f.mateTok); status != http.StatusOK {
		t.Errorf("shared list via link: want 200, got %d", status)
	}

	// Another team's member: not a member of the link's team → 403; the same
	// list id under their own team → 404.
	outsiderID := testutil.CreateUser(t, testDB, "org-link-out@example.com", "pw", "Otto Outsider")
	otherTeam := testutil.CreateTeam(t, testDB, outsiderID, "member", "Other Team")
	outTok := testutil.CreateSession(t, testDB, outsiderID)
	if _, status := testutil.Do(t, testEnv.Server, http.MethodGet, f.collPath, nil, outTok); status != http.StatusForbidden {
		t.Errorf("link into a team the user is not in: want 403, got %d", status)
	}
	if _, status := testutil.Do(t, testEnv.Server, http.MethodGet,
		fmt.Sprintf("/api/v1/teams/%s/collections/%s", otherTeam, f.collID), nil, outTok); status != http.StatusNotFound {
		t.Errorf("list id under another team: want 404, got %d", status)
	}

	// Deleted: 404.
	if _, status := testutil.Do(t, testEnv.Server, http.MethodDelete, f.collPath, nil, f.ownerTok); status != http.StatusNoContent {
		t.Fatalf("delete: %d", status)
	}
	if _, status := testutil.Do(t, testEnv.Server, http.MethodGet, f.collPath, nil, f.mateTok); status != http.StatusNotFound {
		t.Errorf("deleted list via link: want 404, got %d", status)
	}
}

func TestListOrg_PhoneOpenAndPickerState(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	f := newSharedListFixture(t, "org-phone")
	f.share(t, true)
	mateScan := testutil.CreateScanSession(t, testDB, f.mateID, f.teamID)

	body, status := testutil.Do(t, testEnv.Server, http.MethodGet, "/api/v1/scan/collections", nil, mateScan)
	if status != http.StatusOK {
		t.Fatalf("scan list: %d %v", status, body)
	}
	c := body["collections"].([]any)[0].(map[string]any)
	if c["opened_by_me"] != false || c["pinned"] != false {
		t.Errorf("phone picker state before open: %v", c)
	}

	if _, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		"/api/v1/scan/collections/"+f.collID+"/opened", nil, mateScan); status != http.StatusOK {
		t.Fatalf("phone open: %d", status)
	}
	setPinned(t, f.teamID, f.collID, f.mateTok, true, http.StatusOK)
	body, _ = testutil.Do(t, testEnv.Server, http.MethodGet, "/api/v1/scan/collections", nil, mateScan)
	c = body["collections"].([]any)[0].(map[string]any)
	if c["opened_by_me"] != true || c["pinned"] != true {
		t.Errorf("phone picker state after open+pin: %v", c)
	}

	// A private list of someone else is not reachable from the phone either.
	priv := createCollectionViaAPI(t, f.teamID, f.ownerTok, "Private")
	if _, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		"/api/v1/scan/collections/"+priv+"/opened", nil, mateScan); status != http.StatusNotFound {
		t.Errorf("phone open of a private list: want 404, got %d", status)
	}
}
