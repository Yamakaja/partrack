package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Yamakaja/partrack/internal/blob"
	"github.com/Yamakaja/partrack/internal/config"
	"github.com/Yamakaja/partrack/internal/distributor"
	"github.com/Yamakaja/partrack/internal/distributor/testclient"
	"github.com/Yamakaja/partrack/internal/server"
	"github.com/Yamakaja/partrack/internal/testutil"
	"github.com/Yamakaja/partrack/internal/worker"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// e2eEnv is a real server over the test database, driven through the real
// command tree.
type e2eEnv struct {
	t      *testing.T
	pool   *pgxpool.Pool
	url    string
	config string
	cache  string
	// flush waits for the activity recorder, which writes asynchronously, so a
	// test can read the history an edit just recorded.
	flush func()
}

func newE2E(t *testing.T) *e2eEnv {
	pool := testutil.MustDB(t)

	reg := distributor.NewRegistry()
	reg.Register("test", testclient.New())
	q := worker.New(1, pool, reg)
	store, err := blob.NewFSStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Auth: config.AuthConfig{SessionSecret: "test-secret-for-testing-only-32b!"}}
	h, router := server.Build(cfg, pool, q, reg, store)
	srv := httptest.NewServer(router)

	prevTruncate := testutil.BeforeTruncate
	testutil.BeforeTruncate = func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = q.WaitIdle(ctx)
		_ = h.Activity.Flush(ctx)
	}
	t.Cleanup(func() {
		srv.Close()
		testutil.Truncate(t, pool)
		testutil.BeforeTruncate = prevTruncate
		resetCommandFlags(rootCmd)
		ap = nil
		refCache = nil
	})

	// Shorter polls keep the test quick; the waits are bounded either way.
	importPollInterval, submitRetryInterval = 100*time.Millisecond, 100*time.Millisecond

	dir := t.TempDir()
	flush := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := h.Activity.Flush(ctx); err != nil {
			t.Fatalf("flushing activity: %v", err)
		}
	}
	return &e2eEnv{t: t, pool: pool, url: srv.URL, config: dir + "/config", cache: dir + "/cache", flush: flush}
}

// resetCommandFlags returns every flag in the tree to its default, since cobra
// keeps values in package globals across Execute calls.
func resetCommandFlags(cmd *cobra.Command) {
	reset := func(f *pflag.Flag) {
		if !f.Changed {
			return
		}
		if sv, ok := f.Value.(pflag.SliceValue); ok {
			_ = sv.Replace(nil)
		} else {
			_ = f.Value.Set(f.DefValue)
		}
		f.Changed = false
	}
	cmd.Flags().VisitAll(reset)
	cmd.PersistentFlags().VisitAll(reset)
	for _, c := range cmd.Commands() {
		resetCommandFlags(c)
	}
}

// run executes one pt command line and returns stdout and the error.
func (e *e2eEnv) run(args ...string) (string, error) {
	e.t.Helper()
	resetCommandFlags(rootCmd)
	out := &bytes.Buffer{}
	rootCmd.SetOut(out)
	rootCmd.SetArgs(append([]string{"--url", e.url, "--config-dir", e.config, "--cache-dir", e.cache}, args...))
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	// Cobra hands a subcommand the context of the first Execute that reached
	// it, and keeps it; every command gets this run's.
	setCommandContext(rootCmd, ctx)
	err := rootCmd.ExecuteContext(ctx)
	return out.String(), err
}

// must runs a command that has to succeed.
func (e *e2eEnv) must(args ...string) string {
	e.t.Helper()
	out, err := e.run(args...)
	if err != nil {
		e.t.Fatalf("pt %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

// json runs a command with --format json and decodes the output.
func (e *e2eEnv) json(args ...string) map[string]any {
	e.t.Helper()
	out := e.must(append([]string{"--format", "json"}, args...)...)
	var v map[string]any
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		e.t.Fatalf("pt %s: decoding %v\n%s", strings.Join(args, " "), err, out)
	}
	return v
}

func setCommandContext(cmd *cobra.Command, ctx context.Context) {
	cmd.SetContext(ctx)
	for _, c := range cmd.Commands() {
		setCommandContext(c, ctx)
	}
}

func exitCodeOf(err error) int {
	var ee *ExitError
	if errors.As(err, &ee) {
		return ee.Code
	}
	if err != nil {
		return ExitFailure
	}
	return ExitOK
}

// TestE2EWorkflow drives the whole lifecycle through pt against a real server:
// project → BOM import → resolve a line → stock check → build → per-distributor
// cart convert → orders placed → receive → assemble → checkout.
func TestE2EWorkflow(t *testing.T) {
	e := newE2E(t)
	ctx := context.Background()

	userID := testutil.CreateUser(t, e.pool, "e2e@example.com", "pw", "E2E")
	teamID := testutil.CreateTeam(t, e.pool, userID, "admin", "E2E Lab")
	t.Setenv("PARTRACK_TOKEN", testutil.CreateAPIToken(t, e.pool, userID, "pt-e2e"))
	t.Setenv("PARTRACK_TEAM", "")

	testDist := testutil.GetTestDistributorID(t, e.pool)
	testutil.EnableDistributor(t, e.pool, teamID, testDist)
	var mouser string
	if err := e.pool.QueryRow(ctx, `SELECT id FROM distributors WHERE api_type = 'mouser'`).Scan(&mouser); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO distributor_configs (team_id, distributor_id, enabled, preferred)
		VALUES ($1, $2, TRUE, FALSE)`, teamID, mouser); err != nil {
		t.Fatal(err)
	}
	opamp := testutil.CreatePart(t, e.pool, "global", "E2E-OPAMP", nil)
	res := testutil.CreatePart(t, e.pool, "global", "E2E-RES", nil)
	capPart := testutil.CreatePart(t, e.pool, "global", "E2E-CAP", nil)
	testutil.CreateListing(t, e.pool, opamp, testDist, "E2E-OPAMP-T")
	testutil.CreateListing(t, e.pool, res, mouser, "E2E-RES-M")
	testutil.CreateListing(t, e.pool, capPart, testDist, "E2E-CAP-T")

	// Project and BOM.
	e.must("projects", "new", "E2E-Board", "--desc", "end to end")
	out := e.must("bom", "import", "E2E-Board", "testdata/e2e_bom.csv", "--label", "rev-A", "--timeout", "30s")
	for _, want := range []string{"rev-A", "E2E-OPAMP", "E2E-RES"} {
		if !strings.Contains(out, want) {
			t.Errorf("bom import output is missing %q:\n%s", want, out)
		}
	}
	// The mapping is written back in the web wizard's shape.
	var cfgJSON []byte
	if err := e.pool.QueryRow(ctx, `SELECT bom_import_config FROM projects WHERE name = 'E2E-Board'`).Scan(&cfgJSON); err != nil {
		t.Fatal(err)
	}
	var stored storedImportConfig
	if err := json.Unmarshal(cfgJSON, &stored); err != nil || stored.RefCol != "Designator" || stored.QtyCol != "Quantity" ||
		stored.MpnCol != "MPN" || stored.HasHeader != "true" {
		t.Errorf("stored bom_import_config = %s (%v)", cfgJSON, err)
	}

	// Resolve the unresolved capacitor line by designator (context from the import).
	line := e.json("bom", "resolve", "C1", "E2E-CAP")["line"].(map[string]any)
	if line["resolved_part_id"] != capPart || line["resolution_state"] != "manual" {
		t.Errorf("C1 after resolve = %v", line)
	}

	check := e.json("bom", "stock", "E2E-Board", "-q", "2")
	if check["fully_buildable"].(float64) != 0 {
		t.Errorf("fully_buildable = %v with nothing in stock", check["fully_buildable"])
	}

	// A build, submitted: its shortfall goes into the cart.
	e.must("builds", "new", "E2E-Board", "-q", "2", "--submit")
	cart := e.json("cart", "show")
	if items := cart["items"].([]any); len(items) != 3 {
		t.Fatalf("cart after submit has %d items, want 3: %v", len(items), cart)
	}

	// Convert needs --yes, and refusing changes nothing.
	if _, err := e.run("cart", "convert", "--distributor", "TestDistributor"); exitCodeOf(err) != ExitConfirm {
		t.Fatalf("convert without --yes: exit %d (%v), want %d", exitCodeOf(err), err, ExitConfirm)
	}
	conv := e.json("cart", "convert", "--distributor", "TestDistributor", "--yes")
	if ids := conv["order_ids"].([]any); len(ids) != 1 {
		t.Fatalf("first convert made %d orders: %v", len(ids), conv)
	}
	e.must("orders", "placed", "@1", "--ref", "E2E-T-1")
	if b := e.json("builds", "show", "E2E-Board")["build"].(map[string]any); b["status"] != "pending" {
		t.Errorf("build after a partial convert = %v, want pending", b["status"])
	}
	conv = e.json("cart", "convert", "--distributor", "Mouser", "--yes")
	if ids := conv["order_ids"].([]any); len(ids) != 1 {
		t.Fatalf("second convert made %d orders: %v", len(ids), conv)
	}
	e.must("orders", "placed", "@1", "--ref", "E2E-M-1")
	if items := e.json("cart", "show")["items"].([]any); len(items) != 0 {
		t.Errorf("cart after both converts: %d items", len(items))
	}
	if b := e.json("builds", "show", "E2E-Board")["build"].(map[string]any); b["status"] != "ordered" {
		t.Errorf("build after the last convert = %v, want ordered", b["status"])
	}

	// Receive both deliveries; the build becomes ready.
	e.must("orders", "receive", "E2E-T-1")
	e.must("orders", "receive", "E2E-M-1")
	if b := e.json("builds", "show", "E2E-Board")["build"].(map[string]any); b["status"] != "ready" {
		t.Errorf("build after receiving = %v, want ready", b["status"])
	}

	// Assemble consumes the stock.
	if _, err := e.run("builds", "assemble", "E2E-Board"); exitCodeOf(err) != ExitConfirm {
		t.Errorf("assemble without --yes: exit %d, want %d", exitCodeOf(err), ExitConfirm)
	}
	e.must("builds", "assemble", "E2E-Board", "--yes")
	if b := e.json("builds", "show", "E2E-Board")["build"].(map[string]any); b["status"] != "assembled" {
		t.Errorf("build after assemble = %v", b["status"])
	}

	// Deposit, then an ad-hoc checkout.
	e.must("stock", "add", "E2E-CAP", "5", "--reason", "found a strip")
	e.must("checkout", "E2E-CAP", "1", "--reason", "repair")
	st := e.json("stock", "E2E-CAP")
	if qty := st["quantity_on_hand"]; qty != float64(4) {
		t.Errorf("E2E-CAP on hand = %v, want 4 (2 received, 2 assembled, +5, -1): %v", qty, st)
	}

	// Value-aware search reaches the real query path.
	e.must("parts", "E2E")

	// Where-used, after the whole lifecycle: the BOM line, the order that bought
	// it, the build that consumed it and the checkout that withdrew it.
	usage := e.json("used-by", "E2E-CAP")
	for _, section := range []string{"bom_usages", "orders", "builds", "checkouts"} {
		if rows, _ := usage[section].([]any); len(rows) != 1 {
			t.Errorf("used-by %s = %v, want one row", section, usage[section])
		}
	}
	out = e.must("used-by", "E2E-CAP")
	for _, want := range []string{"PROJECTS", "E2E-Board", "ORDERS", "E2E-T-1", "BUILDS", "CHECKOUTS", "repair"} {
		if !strings.Contains(out, want) {
			t.Errorf("used-by output is missing %q:\n%s", want, out)
		}
	}
	// Rows are numbered across sections, each @N its own kind: project, order,
	// build, checkout.
	if p := e.json("projects", "show", "@1")["project"].(map[string]any); p["name"] != "E2E-Board" {
		t.Errorf("@1 after used-by = %v, want the project", p["name"])
	}
	e.must("used-by", "E2E-CAP")
	if o := e.json("orders", "show", "@2")["order"].(map[string]any); o["external_reference"] != "E2E-T-1" {
		t.Errorf("@2 after used-by = %v, want order E2E-T-1", o["external_reference"])
	}
	e.must("builds", "show", "@3")
	e.must("checkouts", "show", "@4")
	if _, err := e.run("show", "@1"); exitCodeOf(err) != ExitUsage {
		t.Errorf("pt show @1 on a project row: exit %d, want %d", exitCodeOf(err), ExitUsage)
	}
	out = e.must("used-by", "E2E-CAP", "--section", "checkouts")
	if strings.Contains(out, "ORDERS") || !strings.Contains(out, "CHECKOUTS") {
		t.Errorf("--section checkouts printed:\n%s", out)
	}
}
