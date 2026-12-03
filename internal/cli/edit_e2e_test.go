package cli

import (
	"strings"
	"testing"

	"github.com/Yamakaja/partrack/internal/testutil"
)

// TestE2EPartEditing drives `pt part` against a real server: identity edits, a
// rename onto another part's identity, keeping the old MPN as an alias, alias
// and parameter edits, and the history all of that leaves behind.
func TestE2EPartEditing(t *testing.T) {
	e := newE2E(t)

	userID := testutil.CreateUser(t, e.pool, "editor@example.com", "pw", "Edna")
	testutil.CreateTeam(t, e.pool, userID, "member", "Edit Lab")
	t.Setenv("PARTRACK_TOKEN", testutil.CreateAPIToken(t, e.pool, userID, "pt-edit"))
	t.Setenv("PARTRACK_TEAM", "")

	a := testutil.CreatePart(t, e.pool, "global", "PE-RES-A", nil)
	b := testutil.CreatePart(t, e.pool, "global", "PE-RES-B", nil)

	// Identity fields; the write prints the part as `pt show` would.
	out := e.must("part", "set", "PE-RES-A", "--mfr", "Yageo", "--desc", "10k 0402 resistor", "--package", "0402")
	for _, want := range []string{"Yageo", "10k 0402 resistor", "0402", "Edited by hand"} {
		if !strings.Contains(out, want) {
			t.Errorf("part set output is missing %q:\n%s", want, out)
		}
	}
	e.must("part", "set", "PE-RES-B", "--mfr", "Yageo")
	if _, err := e.run("part", "set", "PE-RES-B"); exitCodeOf(err) != ExitUsage {
		t.Errorf("part set with no flags: exit %d, want %d", exitCodeOf(err), ExitUsage)
	}

	// A rename onto another part's (MPN, manufacturer) is refused, changes
	// nothing, and leaves the other part addressable as @1.
	_, err := e.run("part", "set", "PE-RES-B", "--mpn", "PE-RES-A")
	if exitCodeOf(err) != ExitFailure || !strings.Contains(err.Error(), "PE-RES-A") {
		t.Fatalf("rename onto PE-RES-A: exit %d (%v), want %d naming the part", exitCodeOf(err), err, ExitFailure)
	}
	if p := e.json("show", "@1")["part"].(map[string]any); p["id"] != a {
		t.Errorf("@1 after the clash = %v, want PE-RES-A (%s)", p["id"], a)
	}
	if p := e.json("show", b)["part"].(map[string]any); p["mpn"] != "PE-RES-B" {
		t.Errorf("PE-RES-B after a refused rename = %v", p["mpn"])
	}

	// Renaming with --keep-old-mpn keeps the old number as a user alias.
	p := e.json("part", "set", "PE-RES-A", "--mpn", "PE-RES-A2", "--keep-old-mpn")["part"].(map[string]any)
	if p["mpn"] != "PE-RES-A2" || !containsAny(p["user_aliases"], "PE-RES-A") {
		t.Errorf("after rename: mpn %v, user_aliases %v", p["mpn"], p["user_aliases"])
	}

	// Clearing: an empty value clears the field, but a part keeps an MPN or a
	// description.
	p = e.json("part", "set", "PE-RES-A2", "--desc", "")["part"].(map[string]any)
	if p["description"] != nil {
		t.Errorf("description after --desc '' = %v, want null", p["description"])
	}
	if _, err := e.run("part", "set", "PE-RES-A2", "--mpn", ""); exitCodeOf(err) != ExitFailure ||
		!strings.Contains(err.Error(), "MPN or a description") {
		t.Errorf("clearing the last identity field: exit %d (%v)", exitCodeOf(err), err)
	}

	// Aliases: add, list by source, remove (which needs --yes).
	e.must("part", "alias", "PE-RES-A2", "add", "ALT-1", "ALT-2")
	aliases := e.json("part", "alias", "PE-RES-A2")["aliases"].([]any)
	if len(aliases) != 3 {
		t.Errorf("aliases = %v, want PE-RES-A, ALT-1, ALT-2", aliases)
	}
	for _, al := range aliases {
		if al.(map[string]any)["source"] != "user" {
			t.Errorf("alias %v: want source user", al)
		}
	}
	if _, err := e.run("part", "alias", "PE-RES-A2", "rm", "ALT-1"); exitCodeOf(err) != ExitConfirm {
		t.Errorf("alias rm without --yes: exit %d, want %d", exitCodeOf(err), ExitConfirm)
	}
	p = e.json("part", "alias", "PE-RES-A2", "rm", "ALT-1", "--yes")["part"].(map[string]any)
	if containsAny(p["user_aliases"], "ALT-1") || !containsAny(p["user_aliases"], "ALT-2") {
		t.Errorf("user_aliases after rm = %v", p["user_aliases"])
	}
	if _, err := e.run("part", "alias", "PE-RES-A2", "rm", "NOPE", "--yes"); exitCodeOf(err) != ExitNotFound {
		t.Errorf("rm of an unknown alias: exit %d, want %d", exitCodeOf(err), ExitNotFound)
	}

	// Parameters: a registry slug maps and parses; a free-text name is kept as
	// text; removal needs --yes.
	p = e.json("part", "param", "PE-RES-A2", "resistance=4k7", "Colour=blue")["part"].(map[string]any)
	user := p["parameters"].(map[string]any)["user_specified"].([]any)
	if len(user) != 2 {
		t.Fatalf("user parameters = %v, want 2", user)
	}
	for _, raw := range user {
		prm := raw.(map[string]any)
		switch prm["name"] {
		case "Resistance":
			if prm["parameter_slug"] != "resistance" || prm["numeric_value"] != float64(4700) {
				t.Errorf("resistance parameter = %v", prm)
			}
		case "Colour":
			if prm["parameter_id"] != nil {
				t.Errorf("free-text parameter mapped: %v", prm)
			}
		default:
			t.Errorf("unexpected parameter %v", prm)
		}
	}
	// Setting it again by its display name replaces the value.
	e.must("part", "param", "PE-RES-A2", "Resistance=10k")
	if _, err := e.run("part", "param", "PE-RES-A2", "--rm", "resistance"); exitCodeOf(err) != ExitConfirm {
		t.Errorf("param --rm without --yes: exit %d, want %d", exitCodeOf(err), ExitConfirm)
	}
	out = e.must("part", "param", "PE-RES-A2", "--rm", "resistance", "--yes")
	if strings.Contains(out, "Resistance") || !strings.Contains(out, "Colour") {
		t.Errorf("after --rm resistance:\n%s", out)
	}

	// History: every edit, newest first, with who and which team.
	e.flush()
	hist := e.json("part", "history", "PE-RES-A2")["items"].([]any)
	actions := map[string]int{}
	var sawRename bool
	for _, raw := range hist {
		ev := raw.(map[string]any)
		actions[ev["action"].(string)]++
		if ev["team_name"] != "Edit Lab" {
			t.Errorf("history event team = %v, want Edit Lab", ev["team_name"])
		}
		diff, _ := ev["diff"].(map[string]any)
		if d, ok := diff["mpn"].([]any); ok && d[0] == "PE-RES-A" && d[1] == "PE-RES-A2" {
			sawRename = true
		}
	}
	if !sawRename || actions["part.parameter_set"] != 3 || actions["part.parameter_removed"] != 1 {
		t.Errorf("history actions = %v (rename seen: %v)\n%v", actions, sawRename, hist)
	}
	out = e.must("part", "history", "PE-RES-A2")
	for _, want := range []string{"Edna", "Edit Lab", "PE-RES-A → PE-RES-A2"} {
		if !strings.Contains(strings.Join(strings.Fields(out), " "), want) {
			t.Errorf("history output is missing %q:\n%s", want, out)
		}
	}

	// A part that is not generic cannot be renamed from its parameters.
	if _, err := e.run("part", "regenerate-name", "PE-RES-A2"); exitCodeOf(err) != ExitFailure ||
		!strings.Contains(err.Error(), "not a generic part") {
		t.Errorf("regenerate-name on a specific part: exit %d (%v)", exitCodeOf(err), err)
	}
}

// TestE2ELists drives `pt lists` with two teammates: a shared list both can
// edit and tick, owner-only verbs, and a private list the teammate never sees.
func TestE2ELists(t *testing.T) {
	e := newE2E(t)

	alice := testutil.CreateUser(t, e.pool, "alice@example.com", "pw", "Alice")
	bob := testutil.CreateUser(t, e.pool, "bob@example.com", "pw", "Bob")
	teamID := testutil.CreateTeam(t, e.pool, alice, "member", "List Lab")
	testutil.AddMember(t, e.pool, teamID, bob, "member")
	aliceTok := testutil.CreateAPIToken(t, e.pool, alice, "pt-alice")
	bobTok := testutil.CreateAPIToken(t, e.pool, bob, "pt-bob")
	t.Setenv("PARTRACK_TEAM", "")
	as := func(tok string) { t.Setenv("PARTRACK_TOKEN", tok) }

	for _, mpn := range []string{"LST-1", "LST-2", "LST-3"} {
		testutil.CreatePart(t, e.pool, "global", mpn, nil)
	}

	as(aliceTok)
	l := e.json("lists", "new", "Bench", "--shared")
	if l["shared"] != true || l["is_owner"] != true {
		t.Fatalf("new --shared = %v", l)
	}
	e.must("lists", "new", "Private stash")

	e.must("lists", "add", "Bench", "LST-1", "5", "--note", "drawer B")
	l = e.json("lists", "add", "Bench", "LST-1", "3")
	items := l["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["quantity"] != float64(8) ||
		items[0].(map[string]any)["note"] != "drawer B" {
		t.Errorf("after adding LST-1 twice: %v", items)
	}
	if _, err := e.run("lists", "add", "Bench", "--from-search"); exitCodeOf(err) != ExitUsage {
		t.Errorf("--from-search with nothing to search: exit %d, want %d", exitCodeOf(err), ExitUsage)
	}
	l = e.json("lists", "add", "Bench", "--from-search", "LST", "--literal")
	if items := l["items"].([]any); len(items) != 3 {
		t.Errorf("after --from-search LST: %d rows, want 3", len(items))
	}

	// Tick a row by part; whole-list sweeps need --yes.
	l = e.json("lists", "check", "Bench", "LST-1")
	if row := findRow(t, l, "LST-1"); row["checked_by"] != alice {
		t.Errorf("LST-1 checked_by = %v, want Alice", row["checked_by"])
	}
	if _, err := e.run("lists", "check", "Bench", "--all"); exitCodeOf(err) != ExitConfirm {
		t.Errorf("check --all without --yes: exit %d, want %d", exitCodeOf(err), ExitConfirm)
	}
	// On your own private list a sweep touches nobody else's ticks: no --yes.
	e.must("lists", "add", "Private stash", "LST-3")
	if _, err := e.run("lists", "check", "Private stash", "--all"); err != nil {
		t.Errorf("check --all on a private list: %v", err)
	}

	// Pins are per user and lead the index.
	if p := e.json("lists", "pin", "Private stash"); p["pinned"] != true {
		t.Errorf("pin = %v", p)
	}
	if first := e.json("lists")["items"].([]any)[0].(map[string]any); first["name"] != "Private stash" || first["pinned"] != true {
		t.Errorf("first list after pin = %v, want the pinned Private stash", first)
	}
	if p := e.json("lists", "unpin", "Private stash"); p["pinned"] != false {
		t.Errorf("unpin = %v", p)
	}

	// Bob sees the shared list, not the private one; he can tick rows but not
	// rename it.
	as(bobTok)
	idx := e.json("lists")["items"].([]any)
	if len(idx) != 1 || idx[0].(map[string]any)["name"] != "Bench" || idx[0].(map[string]any)["is_owner"] != false {
		t.Fatalf("Bob's lists = %v, want only the shared Bench", idx)
	}
	if _, err := e.run("lists", "show", "Private stash"); exitCodeOf(err) != ExitNotFound {
		t.Errorf("Bob reading Alice's private list: exit %d, want %d", exitCodeOf(err), ExitNotFound)
	}
	e.must("lists", "show", "Bench")
	l = e.json("lists", "check", "Bench", "@2") // a row of the listing just shown
	if row := findRow(t, l, "LST-2"); row["checked_by_name"] != "Bob" {
		t.Errorf("LST-2 after Bob ticked it = %v", row)
	}
	_, err := e.run("lists", "rename", "Bench", "Bob's bench")
	if exitCodeOf(err) != ExitAuth || !strings.Contains(err.Error(), "only Alice") {
		t.Errorf("Bob renaming Alice's list: exit %d (%v), want %d naming the owner", exitCodeOf(err), err, ExitAuth)
	}
	out := e.must("lists")
	if !strings.Contains(out, "SHARED WITH THE TEAM") || !strings.Contains(out, "Alice") {
		t.Errorf("Bob's index should show Bench under the team's lists, owned by Alice:\n%s", out)
	}

	// Back as Alice: remove a row, archive (which unshares), delete.
	as(aliceTok)
	out = e.must("lists", "show", "Bench")
	if !strings.Contains(out, "Bob") {
		t.Errorf("Alice's view should show Bob's tick:\n%s", out)
	}
	if _, err := e.run("lists", "remove", "Bench", "LST-3"); exitCodeOf(err) != ExitConfirm {
		t.Errorf("remove without --yes: exit %d, want %d", exitCodeOf(err), ExitConfirm)
	}
	l = e.json("lists", "remove", "Bench", "LST-3", "--yes")
	if items := l["items"].([]any); len(items) != 2 {
		t.Errorf("after removing LST-3: %d rows", len(items))
	}
	l = e.json("lists", "check", "Bench", "--none", "--yes")
	for _, raw := range l["items"].([]any) {
		if raw.(map[string]any)["checked_at"] != nil {
			t.Errorf("row still ticked after --none: %v", raw)
		}
	}

	// used-by finds the part on the list, addressable as a list.
	usage := e.json("used-by", "LST-1")
	if lists := usage["lists"].([]any); len(lists) != 1 {
		t.Errorf("used-by LST-1 lists = %v", usage["lists"])
	}

	l = e.json("lists", "archive", "Bench")
	if l["archived"] != true || l["shared"] != false {
		t.Errorf("after archive: %v", l)
	}
	if idx := e.json("lists")["items"].([]any); len(idx) != 1 {
		t.Errorf("index without --archived = %v, want only the private list", idx)
	}
	if idx := e.json("lists", "--archived")["items"].([]any); len(idx) != 2 {
		t.Errorf("index with --archived = %v, want both", idx)
	}
	if _, err := e.run("lists", "rm", "Private stash"); exitCodeOf(err) != ExitConfirm {
		t.Errorf("rm without --yes: exit %d, want %d", exitCodeOf(err), ExitConfirm)
	}
	e.must("lists", "rm", "Private stash", "--yes")
	if _, err := e.run("lists", "show", "Private stash"); exitCodeOf(err) != ExitNotFound {
		t.Errorf("show after rm: exit %d, want %d", exitCodeOf(err), ExitNotFound)
	}
}

// findRow returns the row of a `pt lists show` JSON payload for a part MPN.
func findRow(t *testing.T, list map[string]any, mpn string) map[string]any {
	t.Helper()
	for _, raw := range list["items"].([]any) {
		if row := raw.(map[string]any); row["mpn"] == mpn {
			return row
		}
	}
	t.Fatalf("%s is not on the list: %v", mpn, list["items"])
	return nil
}

// containsAny reports whether a decoded JSON array holds s.
func containsAny(v any, s string) bool {
	arr, _ := v.([]any)
	for _, x := range arr {
		if x == s {
			return true
		}
	}
	return false
}
