package handler_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/Yamakaja/partrack/internal/testutil"
	"github.com/Yamakaja/partrack/internal/worker"
)

// sharedListFixture is one team with an owner, a teammate and a third member,
// and one list owned by the owner holding a single part.
type sharedListFixture struct {
	teamID                        string
	ownerID, mateID, thirdID      string
	ownerTok, mateTok, thirdTok   string
	collID, itemID, partID        string
	collPath, itemsPath, itemPath string
}

func newSharedListFixture(t *testing.T, prefix string) sharedListFixture {
	t.Helper()
	var f sharedListFixture
	f.ownerID = testutil.CreateUser(t, testDB, prefix+"-owner@example.com", "pw", "Olivia Owner")
	f.teamID = testutil.CreateTeam(t, testDB, f.ownerID, "member", prefix+" Team")
	f.ownerTok = testutil.CreateSession(t, testDB, f.ownerID)
	f.mateID = testutil.CreateUser(t, testDB, prefix+"-mate@example.com", "pw", "Max Mate")
	testutil.AddMember(t, testDB, f.teamID, f.mateID, "member")
	f.mateTok = testutil.CreateSession(t, testDB, f.mateID)
	f.thirdID = testutil.CreateUser(t, testDB, prefix+"-third@example.com", "pw", "Tess Third")
	testutil.AddMember(t, testDB, f.teamID, f.thirdID, "member")
	f.thirdTok = testutil.CreateSession(t, testDB, f.thirdID)

	f.collID = createCollectionViaAPI(t, f.teamID, f.ownerTok, "Bench pile")
	f.collPath = fmt.Sprintf("/api/v1/teams/%s/collections/%s", f.teamID, f.collID)
	f.itemsPath = f.collPath + "/items"
	f.partID = testutil.CreatePart(t, testDB, "global", prefix+"-PART", nil)
	body, status := testutil.Do(t, testEnv.Server, http.MethodPost, f.itemsPath,
		map[string]any{"part_id": f.partID, "quantity": 3}, f.ownerTok)
	if status != http.StatusCreated {
		t.Fatalf("add item: %d %v", status, body)
	}
	f.itemID = body["id"].(string)
	f.itemPath = f.itemsPath + "/" + f.itemID
	return f
}

func (f sharedListFixture) share(t *testing.T, shared bool) {
	t.Helper()
	body, status := testutil.Do(t, testEnv.Server, http.MethodPatch, f.collPath,
		map[string]any{"shared": shared}, f.ownerTok)
	if status != http.StatusOK {
		t.Fatalf("share=%v: %d %v", shared, status, body)
	}
	if body["shared"] != shared {
		t.Fatalf("share=%v: response says shared=%v", shared, body["shared"])
	}
}

func listCollectionsAs(t *testing.T, teamID, token string) []map[string]any {
	t.Helper()
	body, status := testutil.Do(t, testEnv.Server, http.MethodGet,
		fmt.Sprintf("/api/v1/teams/%s/collections", teamID), nil, token)
	if status != http.StatusOK {
		t.Fatalf("list collections: %d %v", status, body)
	}
	raw := body["collections"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, c := range raw {
		out = append(out, c.(map[string]any))
	}
	return out
}

func TestSharedCollections_TeammateSeesAndTicksOnlyShared(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	f := newSharedListFixture(t, "shr-vis")

	// Private: the teammate neither lists nor reaches it, and cannot tick it.
	if got := listCollectionsAs(t, f.teamID, f.mateTok); len(got) != 0 {
		t.Fatalf("teammate lists %d lists before sharing, want 0", len(got))
	}
	if _, status := testutil.Do(t, testEnv.Server, http.MethodGet, f.collPath, nil, f.mateTok); status != http.StatusNotFound {
		t.Errorf("GET private list as teammate: want 404, got %d", status)
	}
	if _, status := testutil.Do(t, testEnv.Server, http.MethodPatch, f.itemPath,
		map[string]any{"checked": true}, f.mateTok); status != http.StatusNotFound {
		t.Errorf("tick private list as teammate: want 404, got %d", status)
	}

	f.share(t, true)

	// Shared: listed for the teammate, labelled as someone else's.
	got := listCollectionsAs(t, f.teamID, f.mateTok)
	if len(got) != 1 {
		t.Fatalf("teammate lists %d lists after sharing, want 1", len(got))
	}
	if got[0]["is_owner"] != false || got[0]["can_manage"] != false || got[0]["shared"] != true {
		t.Errorf("teammate view flags wrong: %v", got[0])
	}
	if got[0]["owner_name"] != "Olivia Owner" || got[0]["owner_id"] != f.ownerID {
		t.Errorf("teammate view owner wrong: %v / %v", got[0]["owner_name"], got[0]["owner_id"])
	}
	own := listCollectionsAs(t, f.teamID, f.ownerTok)
	if len(own) != 1 || own[0]["is_owner"] != true || own[0]["can_manage"] != true {
		t.Errorf("owner view flags wrong: %v", own)
	}

	// The teammate ticks the row; the owner sees who did it.
	body, status := testutil.Do(t, testEnv.Server, http.MethodPatch, f.itemPath,
		map[string]any{"checked": true}, f.mateTok)
	if status != http.StatusOK {
		t.Fatalf("teammate tick: %d %v", status, body)
	}
	if body["checked_by"] != f.mateID {
		t.Errorf("tick echo checked_by = %v, want %v", body["checked_by"], f.mateID)
	}
	body, _ = testutil.Do(t, testEnv.Server, http.MethodGet, f.collPath, nil, f.ownerTok)
	item := body["items"].([]any)[0].(map[string]any)
	if item["checked_by"] != f.mateID || item["checked_by_name"] != "Max Mate" {
		t.Errorf("owner sees checked_by=%v (%v), want the teammate", item["checked_by"], item["checked_by_name"])
	}

	// A redundant tick by the owner keeps the teammate as author.
	testutil.Do(t, testEnv.Server, http.MethodPatch, f.itemPath, map[string]any{"checked": true}, f.ownerTok)
	body, _ = testutil.Do(t, testEnv.Server, http.MethodGet, f.collPath, nil, f.ownerTok)
	item = body["items"].([]any)[0].(map[string]any)
	if item["checked_by"] != f.mateID {
		t.Errorf("re-tick stole the author: checked_by=%v", item["checked_by"])
	}

	// Unticking clears the author with the timestamp.
	testutil.Do(t, testEnv.Server, http.MethodPatch, f.itemPath, map[string]any{"checked": false}, f.ownerTok)
	body, _ = testutil.Do(t, testEnv.Server, http.MethodGet, f.collPath, nil, f.mateTok)
	item = body["items"].([]any)[0].(map[string]any)
	if item["checked_at"] != nil || item["checked_by"] != nil || item["checked_by_name"] != nil {
		t.Errorf("untick left %v / %v / %v", item["checked_at"], item["checked_by"], item["checked_by_name"])
	}

	// Item edits are open to the teammate.
	part2 := testutil.CreatePart(t, testDB, "global", "shr-vis-PART2", nil)
	if _, status := testutil.Do(t, testEnv.Server, http.MethodPost, f.itemsPath,
		map[string]any{"part_id": part2}, f.mateTok); status != http.StatusCreated {
		t.Errorf("teammate add item: want 201, got %d", status)
	}
	if _, status := testutil.Do(t, testEnv.Server, http.MethodPatch, f.itemPath,
		map[string]any{"quantity": 7, "note": "mine now"}, f.mateTok); status != http.StatusOK {
		t.Errorf("teammate edit item: want 200, got %d", status)
	}

	// Whole-list ops by the teammate stamp only the rows they newly tick.
	testutil.Do(t, testEnv.Server, http.MethodPatch, f.itemPath, map[string]any{"checked": true}, f.ownerTok)
	if _, status := testutil.Do(t, testEnv.Server, http.MethodPost, f.itemsPath+"/checked",
		map[string]any{"op": "all"}, f.mateTok); status != http.StatusOK {
		t.Fatalf("teammate check-all: want 200, got %d", status)
	}
	body, _ = testutil.Do(t, testEnv.Server, http.MethodGet, f.collPath, nil, f.ownerTok)
	for _, raw := range body["items"].([]any) {
		it := raw.(map[string]any)
		want := f.mateID
		if it["id"] == f.itemID {
			want = f.ownerID // ticked by the owner before the sweep
		}
		if it["checked_by"] != want {
			t.Errorf("after check-all, item %v checked_by=%v, want %v", it["id"], it["checked_by"], want)
		}
	}

	// Unsharing hides it from the teammate again.
	f.share(t, false)
	if _, status := testutil.Do(t, testEnv.Server, http.MethodGet, f.collPath, nil, f.mateTok); status != http.StatusNotFound {
		t.Errorf("GET unshared list as teammate: want 404, got %d", status)
	}
}

func TestSharedCollections_OwnerVerbsStayWithOwner(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	f := newSharedListFixture(t, "shr-own")
	f.share(t, true)

	for _, tc := range []struct {
		name   string
		method string
		body   any
	}{
		{"rename", http.MethodPatch, map[string]any{"name": "hijack"}},
		{"archive", http.MethodPatch, map[string]any{"archived": true}},
		{"unshare", http.MethodPatch, map[string]any{"shared": false}},
		{"rename+capture", http.MethodPatch, map[string]any{"name": "x", "collect_capture_qty": true}},
		{"delete", http.MethodDelete, nil},
	} {
		_, status := testutil.Do(t, testEnv.Server, tc.method, f.collPath, tc.body, f.mateTok)
		if status != http.StatusForbidden {
			t.Errorf("%s as teammate: want 403, got %d", tc.name, status)
		}
	}
	body, _ := testutil.Do(t, testEnv.Server, http.MethodGet, f.collPath, nil, f.ownerTok)
	if body["name"] != "Bench pile" || body["archived"] != false || body["shared"] != true {
		t.Errorf("owner verbs leaked through: %v", body)
	}

	// The collect-capture toggle on its own is a working preference, not an
	// owner verb.
	body, status := testutil.Do(t, testEnv.Server, http.MethodPatch, f.collPath,
		map[string]any{"collect_capture_qty": true}, f.mateTok)
	if status != http.StatusOK || body["collect_capture_qty"] != true {
		t.Errorf("teammate capture toggle: %d %v", status, body)
	}

	// A global admin is owner-equivalent on a shared list...
	adminID := testutil.CreateAdminUser(t, testDB, "shr-own-admin@example.com", "pw", "Ada Admin")
	adminTok := testutil.CreateSession(t, testDB, adminID)
	body, status = testutil.Do(t, testEnv.Server, http.MethodPatch, f.collPath,
		map[string]any{"name": "Renamed by admin"}, adminTok)
	if status != http.StatusOK || body["name"] != "Renamed by admin" || body["can_manage"] != true || body["is_owner"] != false {
		t.Errorf("admin rename of shared list: %d %v", status, body)
	}

	// ...but never reaches a private one.
	privID := createCollectionViaAPI(t, f.teamID, f.mateTok, "Mate's private")
	privPath := fmt.Sprintf("/api/v1/teams/%s/collections/%s", f.teamID, privID)
	if _, status := testutil.Do(t, testEnv.Server, http.MethodGet, privPath, nil, adminTok); status != http.StatusNotFound {
		t.Errorf("admin GET private list: want 404, got %d", status)
	}
	if _, status := testutil.Do(t, testEnv.Server, http.MethodDelete, privPath, nil, adminTok); status != http.StatusNotFound {
		t.Errorf("admin DELETE private list: want 404, got %d", status)
	}

	// The owner can still do all of it.
	if _, status := testutil.Do(t, testEnv.Server, http.MethodDelete, f.collPath, nil, f.ownerTok); status != http.StatusNoContent {
		t.Errorf("owner delete: want 204, got %d", status)
	}
}

// expectCollectionEvent drains ch until a collection_changed for collID shows
// up (true) or the timeout passes (false).
func expectCollectionEvent(ch <-chan worker.Event, collID string, timeout time.Duration) bool {
	deadline := time.After(timeout)
	for {
		select {
		case ev := <-ch:
			if ev.Type != "collection_changed" {
				continue
			}
			var d map[string]string
			_ = json.Unmarshal(ev.Data, &d)
			if d["collection_id"] == collID {
				return true
			}
		case <-deadline:
			return false
		}
	}
}

func TestSharedCollections_EventTargeting(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	f := newSharedListFixture(t, "shr-evt")

	subscribe := func(userID string) <-chan worker.Event {
		ch, cancel := testEnv.Queue.Subscribe(f.teamID, userID)
		t.Cleanup(cancel)
		return ch
	}
	ownerCh, mateCh, thirdCh := subscribe(f.ownerID), subscribe(f.mateID), subscribe(f.thirdID)
	const wait = 300 * time.Millisecond

	// Private list: the owner's own subscriptions hear it, teammates don't.
	testutil.Do(t, testEnv.Server, http.MethodPatch, f.itemPath, map[string]any{"checked": true}, f.ownerTok)
	if !expectCollectionEvent(ownerCh, f.collID, wait) {
		t.Error("private list: owner did not receive collection_changed")
	}
	if expectCollectionEvent(mateCh, f.collID, wait) || expectCollectionEvent(thirdCh, f.collID, wait) {
		t.Error("private list: a teammate received collection_changed")
	}

	// Sharing it reaches the whole team (so it appears in their lists).
	f.share(t, true)
	for name, ch := range map[string]<-chan worker.Event{"owner": ownerCh, "mate": mateCh, "third": thirdCh} {
		if !expectCollectionEvent(ch, f.collID, wait) {
			t.Errorf("share: %s did not receive collection_changed", name)
		}
	}

	// A teammate's tick on the shared list reaches everyone, actor included
	// (their phone listens on the same user subscription).
	testutil.Do(t, testEnv.Server, http.MethodPatch, f.itemPath, map[string]any{"checked": false}, f.mateTok)
	for name, ch := range map[string]<-chan worker.Event{"owner": ownerCh, "mate": mateCh, "third": thirdCh} {
		if !expectCollectionEvent(ch, f.collID, wait) {
			t.Errorf("shared tick: %s did not receive collection_changed", name)
		}
	}

	// Unsharing must still reach the teammates, whose views have to drop it...
	f.share(t, false)
	for name, ch := range map[string]<-chan worker.Event{"owner": ownerCh, "mate": mateCh, "third": thirdCh} {
		if !expectCollectionEvent(ch, f.collID, wait) {
			t.Errorf("unshare: %s did not receive collection_changed", name)
		}
	}
	// ...and after that it is private again.
	testutil.Do(t, testEnv.Server, http.MethodPatch, f.itemPath, map[string]any{"checked": true}, f.ownerTok)
	if !expectCollectionEvent(ownerCh, f.collID, wait) {
		t.Error("re-private: owner did not receive collection_changed")
	}
	if expectCollectionEvent(mateCh, f.collID, wait) {
		t.Error("re-private: teammate received collection_changed")
	}
}

// rawPick fires one pick scan without testutil (whose t.Fatal must not run off
// the test goroutine).
func rawPick(url, token, barcode string) (string, error) {
	b, _ := json.Marshal(map[string]any{"barcode": barcode})
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", err
	}
	s, _ := body["status"].(string)
	return s, nil
}

// Two phones scanning duplicate bags of one part at the same instant: the
// conditional tick lets exactly one of them report `checked`.
func TestSharedCollections_PickTickIsConditional(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	f := newSharedListFixture(t, "shr-pick")
	f.share(t, true)

	ownerScan := testutil.CreateScanSession(t, testDB, f.ownerID, f.teamID)
	mateScan := testutil.CreateScanSession(t, testDB, f.mateID, f.teamID)
	pickURL := testEnv.Server.URL + fmt.Sprintf("/api/v1/scan/collections/%s/pick", f.collID)
	barcode := checkBarcode("P900001", "shr-pick-PART")

	// The teammate's phone sees the shared list in its picker, marked as not theirs.
	body, _ := testutil.Do(t, testEnv.Server, http.MethodGet, "/api/v1/scan/collections", nil, mateScan)
	lists := body["collections"].([]any)
	if len(lists) != 1 {
		t.Fatalf("teammate phone picker: %d lists, want 1", len(lists))
	}
	if l := lists[0].(map[string]any); l["is_owner"] != false || l["owner_name"] != "Olivia Owner" || l["shared"] != true {
		t.Errorf("teammate phone picker entry: %v", l)
	}

	const n = 8
	var wg sync.WaitGroup
	results := make([]string, n)
	errs := make([]error, n)
	start := make(chan struct{})
	for i := range n {
		tok := ownerScan
		if i%2 == 1 {
			tok = mateScan
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results[i], errs[i] = rawPick(pickURL, tok, barcode)
		}()
	}
	close(start)
	wg.Wait()

	checked, already := 0, 0
	for i := range n {
		if errs[i] != nil {
			t.Fatalf("pick %d: %v", i, errs[i])
		}
		switch results[i] {
		case "checked":
			checked++
		case "already_checked":
			already++
		default:
			t.Errorf("pick %d: unexpected status %q", i, results[i])
		}
	}
	if checked != 1 || already != n-1 {
		t.Errorf("concurrent picks: %d checked / %d already_checked, want 1 / %d", checked, already, n-1)
	}

	// The duplicate verdict names whoever won.
	body, _ = testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/scan/collections/%s/pick", f.collID),
		map[string]any{"barcode": barcode}, mateScan)
	if body["status"] != "already_checked" {
		t.Fatalf("follow-up pick: %v", body)
	}
	if name := body["checked_by_name"]; name != "Olivia Owner" && name != "Max Mate" {
		t.Errorf("already_checked checked_by_name = %v, want one of the pickers", name)
	}

	// The teammate's phone list view carries the author and the list's
	// sharing facts.
	body, _ = testutil.Do(t, testEnv.Server, http.MethodGet,
		fmt.Sprintf("/api/v1/scan/collections/%s/items", f.collID), nil, mateScan)
	if body["shared"] != true || body["is_owner"] != false || body["owner_name"] != "Olivia Owner" {
		t.Errorf("phone list header: %v", body)
	}
	if it := body["items"].([]any)[0].(map[string]any); it["checked_by"] == nil || it["checked_by_name"] == nil {
		t.Errorf("phone list row lacks checked_by: %v", it)
	}

	// A private list stays unreachable from a teammate's phone.
	f.share(t, false)
	if _, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/scan/collections/%s/pick", f.collID),
		map[string]any{"barcode": barcode}, mateScan); status != http.StatusNotFound {
		t.Errorf("teammate pick on private list: want 404, got %d", status)
	}
}

// Archiving a shared list unshares it in the same write; teammates hear it
// (so their views drop it) and lose access; un-archiving leaves it private;
// an archived list cannot be shared.
func TestSharedCollections_ArchiveUnshares(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	f := newSharedListFixture(t, "shr-arch")
	f.share(t, true)

	mateCh, cancel := testEnv.Queue.Subscribe(f.teamID, f.mateID)
	t.Cleanup(cancel)

	body, status := testutil.Do(t, testEnv.Server, http.MethodPatch, f.collPath,
		map[string]any{"archived": true}, f.ownerTok)
	if status != http.StatusOK || body["archived"] != true || body["shared"] != false {
		t.Fatalf("archive: want archived+private, got %d %v", status, body)
	}
	if !expectCollectionEvent(mateCh, f.collID, 300*time.Millisecond) {
		t.Error("archive: teammate did not receive collection_changed")
	}
	if _, status := testutil.Do(t, testEnv.Server, http.MethodGet, f.collPath, nil, f.mateTok); status != http.StatusNotFound {
		t.Errorf("teammate GET archived list: want 404, got %d", status)
	}

	// Sharing while archived is refused, alone or alongside archived=true.
	for _, req := range []map[string]any{{"shared": true}, {"shared": true, "archived": true}} {
		body, status = testutil.Do(t, testEnv.Server, http.MethodPatch, f.collPath, req, f.ownerTok)
		if status != http.StatusConflict || body["code"] != "COLLECTION_ARCHIVED" {
			t.Errorf("share archived %v: want 409 COLLECTION_ARCHIVED, got %d %v", req, status, body)
		}
	}

	body, status = testutil.Do(t, testEnv.Server, http.MethodPatch, f.collPath,
		map[string]any{"archived": false}, f.ownerTok)
	if status != http.StatusOK || body["archived"] != false || body["shared"] != false {
		t.Fatalf("unarchive: want active+private, got %d %v", status, body)
	}

	// Restoring and sharing in one request is fine.
	if _, status := testutil.Do(t, testEnv.Server, http.MethodPatch, f.collPath,
		map[string]any{"archived": true}, f.ownerTok); status != http.StatusOK {
		t.Fatalf("re-archive: %d", status)
	}
	body, status = testutil.Do(t, testEnv.Server, http.MethodPatch, f.collPath,
		map[string]any{"archived": false, "shared": true}, f.ownerTok)
	if status != http.StatusOK || body["archived"] != false || body["shared"] != true {
		t.Errorf("restore+share: %d %v", status, body)
	}
}

// POST /collections with shared=true creates the list already shared, and the
// team hears about it.
func TestSharedCollections_CreateShared(t *testing.T) {
	t.Cleanup(func() { testutil.Truncate(t, testDB) })
	f := newSharedListFixture(t, "shr-new")
	mateCh, cancel := testEnv.Queue.Subscribe(f.teamID, f.mateID)
	t.Cleanup(cancel)

	body, status := testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/collections", f.teamID),
		map[string]any{"name": "Team pile", "shared": true}, f.ownerTok)
	if status != http.StatusCreated || body["shared"] != true {
		t.Fatalf("create shared: %d %v", status, body)
	}
	id := body["id"].(string)
	if !expectCollectionEvent(mateCh, id, 300*time.Millisecond) {
		t.Error("create shared: teammate did not receive collection_changed")
	}
	found := false
	for _, c := range listCollectionsAs(t, f.teamID, f.mateTok) {
		if c["id"] == id {
			found = true
		}
	}
	if !found {
		t.Error("teammate does not see the new shared list")
	}

	// The default stays private.
	body, status = testutil.Do(t, testEnv.Server, http.MethodPost,
		fmt.Sprintf("/api/v1/teams/%s/collections", f.teamID),
		map[string]any{"name": "Mine"}, f.ownerTok)
	if status != http.StatusCreated || body["shared"] != false {
		t.Errorf("create default: %d %v", status, body)
	}
}
