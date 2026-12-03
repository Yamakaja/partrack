package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Yamakaja/partrack/internal/bomfile"
	"github.com/spf13/cobra"
)

var bomImportF struct {
	label       string
	notes       string
	mappings    []string
	distributor string
	delimiter   string
	comment     string
	noHeader    bool
	skip        int
	noActivate  bool
	dryRun      bool
	noWait      bool
	force       bool
	timeout     time.Duration
}

var bomImportCmd = &cobra.Command{
	Use:   "import <project> <file>",
	Short: "Import a BOM file as a new revision of a project",
	Long: `Parse a BOM file exactly as ` + "`pt bom check`" + ` does, post it as a new revision, and
wait for the server to resolve its lines.

Column roles are decided in three layers: the header names are auto-mapped,
then the mapping the project remembers from its last import (the web wizard's
or pt's) is applied by exact header name, then --map overrides both. The
mapping used is written back to the project, in the same shape the web wizard
writes, so the next import — from either — starts from it.

Problems print as warnings and do not block, except a file with no designator
or no quantity column, which would import nothing; --force imports anyway.

By default the new revision becomes the active one; --no-activate keeps the
current one active. The command blocks with a progress line until every line
has been resolved or handed to a distributor lookup (--timeout bounds the wait,
--no-wait skips it), then prints the revision like ` + "`pt bom show`" + `.

  pt bom import "Power Supply v3" board.csv
  pt bom import @1 board.csv --label rev-B --map "Comment=value"
  pt bom import @1 board.csv --distributor DigiKey --dry-run`,
	Args: usageArgs(cobra.ExactArgs(2)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runBOMImport(cmd, args[0], args[1])
	},
}

// storedImportConfig is projects.bom_import_config as the web wizard writes it:
// every value a string, columns named by their exact header text.
type storedImportConfig struct {
	Delimiter           string            `json:"delimiter,omitempty"`
	QuoteChar           string            `json:"quoteChar,omitempty"`
	EscapeChar          string            `json:"escapeChar,omitempty"`
	HasHeader           string            `json:"hasHeader,omitempty"`
	Comments            string            `json:"comments,omitempty"`
	SkipFirstLines      string            `json:"skipFirstLines,omitempty"`
	RefCol              string            `json:"ref_col"`
	QtyCol              string            `json:"qty_col"`
	MpnCol              string            `json:"mpn_col"`
	DescriptionCol      string            `json:"description_col"`
	ManufacturerCol     string            `json:"manufacturer_col"`
	NameCol             string            `json:"name_col"`
	SkuCol              string            `json:"sku_col"`
	DistributorCol      string            `json:"distributor_col"`
	ValueCol            string            `json:"value_col"`
	FootprintCol        string            `json:"footprint_col"`
	Mapping             map[string]string `json:"mapping,omitempty"`
	SingleDistributorID string            `json:"single_distributor_id,omitempty"`
}

// columns pairs each stored column with the role it carries.
func (c *storedImportConfig) columns() []struct {
	header *string
	role   bomfile.ColumnRole
} {
	return []struct {
		header *string
		role   bomfile.ColumnRole
	}{
		{&c.RefCol, bomfile.RoleDesignators},
		{&c.QtyCol, bomfile.RoleQuantity},
		{&c.MpnCol, bomfile.RoleMPN},
		{&c.DescriptionCol, bomfile.RoleDescription},
		{&c.ManufacturerCol, bomfile.RoleManufacturer},
		{&c.NameCol, bomfile.RoleName},
		{&c.SkuCol, bomfile.RoleSKU},
		{&c.DistributorCol, bomfile.RoleDistributor},
		{&c.ValueCol, bomfile.RoleValue},
		{&c.FootprintCol, bomfile.RoleFootprint},
	}
}

// applyStoredColumns re-selects the columns the last import used, matching
// header text exactly as the web wizard does.
func applyStoredColumns(sheet *bomfile.Sheet, roles []bomfile.ColumnRole, cfg *storedImportConfig) []bomfile.ColumnRole {
	if cfg == nil {
		return roles
	}
	for _, c := range cfg.columns() {
		if *c.header == "" {
			continue
		}
		for i, h := range sheet.Headers {
			if h == *c.header && i < len(roles) {
				roles[i] = c.role
				break
			}
		}
	}
	return roles
}

func runBOMImport(cmd *cobra.Command, projectRef, path string) error {
	ctx := cmd.Context()
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	p, err := ap.resolveProjectRef(ctx, teamID, projectRef)
	if err != nil {
		return err
	}

	var detail ProjectDetail
	if err := client.Get(ctx, teamAPI(teamID)+"/projects/"+p.ID, nil, &detail); err != nil {
		return err
	}
	var stored *storedImportConfig
	if len(detail.BomImportConfig) > 0 && string(detail.BomImportConfig) != "null" {
		var c storedImportConfig
		if json.Unmarshal(detail.BomImportConfig, &c) == nil {
			stored = &c
		}
	}

	// Parse options: the flag when given, else what the project remembers.
	flags := cmd.Flags()
	opts := bomfile.ParseOptions{NoHeader: bomImportF.noHeader, SkipLines: bomImportF.skip}
	delim, comment := bomImportF.delimiter, bomImportF.comment
	if stored != nil {
		if !flags.Changed("delimiter") {
			delim = stored.Delimiter
		}
		if !flags.Changed("comment") {
			comment = stored.Comments
		}
		if !flags.Changed("no-header") && (stored.HasHeader == "false" || stored.HasHeader == "0") {
			opts.NoHeader = true
		}
		if !flags.Changed("skip") && stored.SkipFirstLines != "" {
			if n, err := strconv.Atoi(stored.SkipFirstLines); err == nil && n > 0 {
				opts.SkipLines = n
			}
		}
	}
	if opts.Delimiter, err = singleRune("--delimiter", delim); err != nil {
		return err
	}
	if opts.Comment, err = singleRune("--comment", comment); err != nil {
		return err
	}

	f, err := os.Open(path)
	if err != nil {
		return exitErrf(ExitNotFound, "%v", err)
	}
	sheet, err := bomfile.Parse(f, opts)
	f.Close() //nolint:errcheck
	if err != nil {
		return exitErrf(ExitUsage, "%v", err)
	}

	roles := bomfile.AutoMapHeaders(sheet.Headers)
	if !opts.NoHeader {
		roles = applyStoredColumns(sheet, roles, stored)
	}
	if roles, err = applyMappings(sheet, roles, bomImportF.mappings); err != nil {
		return err
	}

	buildOpts, distNote, err := importDistributors(ctx, sheet, roles, stored)
	if err != nil {
		return err
	}
	build := bomfile.BuildItems(sheet, roles, buildOpts)

	structural := false
	for _, fd := range build.Findings {
		if fd.Severity == bomfile.SeverityInfo {
			continue
		}
		if fd.Code == bomfile.CodeMissingRole {
			structural = true
		}
		where := ""
		if fd.Line > 0 {
			where = fmt.Sprintf("line %d: ", fd.Line)
		}
		note("%s: %s%s", fd.Severity, where, fd.Message)
	}
	if distNote != "" {
		note("%s", distNote)
	}
	if structural && !bomImportF.force {
		return exitErrf(ExitUsage,
			"no designator or quantity column — the import would be empty; fix it with --map (see `pt bom check %s`), or --force",
			path)
	}
	if len(build.Items) == 0 && !bomImportF.force {
		return exitErrf(ExitUsage, "no importable rows in %s — `pt bom check %s` shows why", path, path)
	}

	revisions, err := ap.fetchRevisions(ctx, teamID, p.ID)
	if err != nil {
		return err
	}
	label := strings.TrimSpace(bomImportF.label)
	if label == "" {
		label = nextRevisionLabel(revisions)
	}
	for _, r := range revisions {
		if strings.EqualFold(r.Label, label) {
			note("warning: %s already has a revision labelled %s", p.Name, label)
			break
		}
	}

	config := webImportConfig(sheet, roles, opts, buildOpts)
	body := map[string]any{
		"label":             label,
		"set_active":        !bomImportF.noActivate,
		"bom_import_config": config,
		"items":             build.Items,
	}
	if bomImportF.notes != "" {
		body["notes"] = bomImportF.notes
	}

	if bomImportF.dryRun {
		if ap.format == FormatJSON {
			return writeJSON(ap.out, map[string]any{
				"dry_run": true, "project": p.Name, "project_id": p.ID, "request": body,
				"findings": build.Findings, "dropped": build.Dropped,
			})
		}
		printBOMCheck(path, sheet, roles, build, buildBOMRows(build))
		fmt.Fprintf(ap.out, "\nDry run: would import %d line%s into %s as revision %s",
			len(build.Items), plural(len(build.Items)), p.Name, label)
		if bomImportF.noActivate {
			fmt.Fprintln(ap.out, " (not activated). Nothing was sent.")
		} else {
			fmt.Fprintln(ap.out, " and make it active. Nothing was sent.")
		}
		return nil
	}

	var started struct {
		JobID         string `json:"job_id"`
		BomRevisionID string `json:"bom_revision_id"`
	}
	if err := client.Post(ctx, teamAPI(teamID)+"/projects/"+p.ID+"/revisions", body, &started); err != nil {
		return err
	}
	bom := bomContext{ProjectID: p.ID, ProjectName: p.Name, RevisionID: started.BomRevisionID, RevisionLabel: label}
	ap.setBOMContext(teamID, bom)

	if bomImportF.noWait {
		if ap.format == FormatJSON {
			return writeJSON(ap.out, map[string]any{
				"project": p.Name, "project_id": p.ID, "revision_id": started.BomRevisionID,
				"label": label, "job_id": started.JobID, "lines": len(build.Items),
			})
		}
		fmt.Fprintf(ap.out, "Importing %d lines into %s as revision %s (job %s).\n"+
			"Follow it with `pt bom show %s --revision %s`.\n",
			len(build.Items), p.Name, label, shortID(started.JobID), shortID(p.ID), label)
		return nil
	}

	if err := waitForImport(ctx, teamID, bom, len(build.Items), bomImportF.timeout); err != nil {
		return err
	}
	saved := bomShowF
	defer func() { bomShowF = saved }()
	bomShowF = bomShowFlags{revision: started.BomRevisionID}
	return runBOMShow(ctx, p.ID)
}

// nextRevisionLabel numbers a revision after the ones already there.
func nextRevisionLabel(revisions []RevisionListItem) string {
	taken := map[string]bool{}
	for _, r := range revisions {
		taken[strings.ToLower(r.Label)] = true
	}
	for n := len(revisions) + 1; ; n++ {
		if l := "rev-" + strconv.Itoa(n); !taken[l] {
			return l
		}
	}
}

// importDistributors decides which distributor each SKU belongs to. A file
// with a distributor column has its names mapped to ids — by the project's
// remembered mapping first, then by name against the server's list; one
// without uses --distributor, or the distributor the project last used.
func importDistributors(ctx context.Context, sheet *bomfile.Sheet, roles []bomfile.ColumnRole,
	stored *storedImportConfig,
) (bomfile.BuildOptions, string, error) {
	var opts bomfile.BuildOptions
	hasDistCol, hasSKU := false, false
	for _, r := range roles {
		hasDistCol = hasDistCol || r == bomfile.RoleDistributor
		hasSKU = hasSKU || r == bomfile.RoleSKU
	}
	if !hasSKU {
		if bomImportF.distributor != "" {
			return opts, "--distributor ignored: the file has no SKU column", nil
		}
		return opts, "", nil
	}

	if !hasDistCol {
		switch {
		case bomImportF.distributor != "":
			id, err := ap.resolveDistributor(ctx, bomImportF.distributor)
			if err != nil {
				return opts, "", err
			}
			opts.SingleDistributorID, opts.SingleDistributorName = id, bomImportF.distributor
		case stored != nil && stored.SingleDistributorID != "":
			opts.SingleDistributorID = stored.SingleDistributorID
			return opts, "SKUs are read as the distributor this project's last import used (--distributor to change)", nil
		}
		return opts, "", nil
	}

	// Distinct names in the distributor column.
	pre := bomfile.BuildItems(sheet, roles, bomfile.BuildOptions{})
	names := map[string]bool{}
	for _, it := range pre.Items {
		if it.DistributorName != nil && strings.TrimSpace(*it.DistributorName) != "" {
			names[strings.TrimSpace(*it.DistributorName)] = true
		}
	}
	if len(names) == 0 {
		return opts, "", nil
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return opts, "", err
	}
	var list List[distributorRef]
	if err := client.Get(ctx, "/distributors", nil, &list); err != nil {
		return opts, "", err
	}
	opts.DistributorIDs = map[string]string{}
	var unmapped []string
	for name := range names {
		if stored != nil && stored.Mapping[name] != "" {
			opts.DistributorIDs[name] = stored.Mapping[name]
			continue
		}
		var exact, partial []distributorRef
		for _, d := range list.Items {
			switch rankText(d.Name, name) {
			case matchExact:
				exact = append(exact, d)
			case matchPartial:
				partial = append(partial, d)
			}
			if rankText(name, d.Name) == matchPartial { // "DigiKey Electronics" vs "DigiKey"
				partial = append(partial, d)
			}
		}
		switch {
		case len(exact) == 1:
			opts.DistributorIDs[name] = exact[0].ID
		case len(exact) == 0 && len(partial) == 1:
			opts.DistributorIDs[name] = partial[0].ID
		default:
			unmapped = append(unmapped, name)
		}
	}
	if len(unmapped) > 0 {
		return opts, fmt.Sprintf("warning: no distributor matches %s — those SKUs will not resolve by SKU",
			strings.Join(unmapped, ", ")), nil
	}
	return opts, "", nil
}

// webImportConfig writes the mapping back in the web wizard's exact shape, so
// either client's next import starts from it.
func webImportConfig(sheet *bomfile.Sheet, roles []bomfile.ColumnRole, opts bomfile.ParseOptions,
	build bomfile.BuildOptions,
) storedImportConfig {
	c := storedImportConfig{
		Delimiter:      string(sheet.Delimiter),
		QuoteChar:      `"`,
		EscapeChar:     `"`,
		HasHeader:      strconv.FormatBool(!opts.NoHeader),
		SkipFirstLines: strconv.Itoa(opts.SkipLines),
	}
	if opts.Comment != 0 {
		c.Comments = string(opts.Comment)
	}
	header := func(role bomfile.ColumnRole) string {
		for i, r := range roles {
			if r == role && i < len(sheet.Headers) {
				return sheet.Headers[i]
			}
		}
		return ""
	}
	for _, col := range c.columns() {
		*col.header = header(col.role)
	}
	if len(build.DistributorIDs) > 0 {
		c.Mapping = build.DistributorIDs
	}
	c.SingleDistributorID = build.SingleDistributorID
	return c
}

// waitForImport blocks until the import job has finished with every line:
// the job's bom.imported activity event marks the end of the resolution pass,
// and lines still `importing` are waiting on a distributor lookup. Progress
// goes to stderr, on one rewritten line when stderr is a terminal. Running
// out of time is reported, not an error: the import itself succeeded.
func waitForImport(ctx context.Context, teamID string, bom bomContext, lines int, timeout time.Duration) error {
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	tty := isTerminal(os.Stderr)
	deadline := time.Now().Add(timeout)
	jobDone := false
	last := ""
	progress := func(msg string) {
		if msg == last {
			return
		}
		last = msg
		if tty {
			fmt.Fprintf(os.Stderr, "\r\033[Kpt: %s", msg)
		}
	}
	defer func() {
		if tty && last != "" {
			fmt.Fprintln(os.Stderr)
		}
	}()

	for {
		if !jobDone {
			jobDone = importEventSeen(ctx, client, teamID, bom.RevisionID)
		}
		rev, err := ap.fetchRevision(ctx, teamID, bom)
		if err != nil {
			return err
		}
		stated, importing := 0, 0
		for _, l := range rev.Items {
			if l.ResolutionState != nil {
				stated++
				if *l.ResolutionState == "importing" {
					importing++
				}
			}
		}
		total := len(rev.Items)
		if total == 0 {
			total = lines
		}
		// Every line carrying a state is the same signal when the activity
		// recorder is unavailable: no-match lines alone keep a null state.
		if !jobDone && total > 0 && stated == total {
			jobDone = true
		}
		switch {
		case jobDone && importing == 0:
			return nil
		case jobDone:
			progress(fmt.Sprintf("%s %s: waiting for %d distributor lookup%s…",
				bom.ProjectName, bom.RevisionLabel, importing, plural(importing)))
		default:
			progress(fmt.Sprintf("%s %s: resolving lines… %d/%d", bom.ProjectName, bom.RevisionLabel, stated, total))
		}

		if time.Now().After(deadline) {
			if tty {
				fmt.Fprintln(os.Stderr)
				last = ""
			}
			if jobDone {
				note("%d line%s still waiting for a distributor lookup after %s; they resolve in the background",
					importing, plural(importing), timeout)
			} else {
				note("the import is still running after %s; it continues in the background", timeout)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return exitErr(ExitFailure, ctx.Err())
		case <-time.After(importPollInterval):
		}
	}
}

// importPollInterval is how often waitForImport re-reads the revision.
var importPollInterval = 500 * time.Millisecond

// importEventSeen reports whether the import job's completion event for the
// revision has been recorded. The default activity scope is the caller's own
// activity, which is the importer's.
func importEventSeen(ctx context.Context, client *Client, teamID, revisionID string) bool {
	var resp struct {
		Items []struct {
			Subject *struct {
				ID string `json:"id"`
			} `json:"subject"`
		} `json:"items"`
	}
	q := url.Values{"action": {"bom.imported"}, "limit": {"20"}}
	if err := client.Get(ctx, teamAPI(teamID)+"/activity-log", q, &resp); err != nil {
		return false
	}
	for _, it := range resp.Items {
		if it.Subject != nil && it.Subject.ID == revisionID {
			return true
		}
	}
	return false
}

// isTerminal reports whether f is a character device.
func isTerminal(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

func init() {
	f := bomImportCmd.Flags()
	f.StringVar(&bomImportF.label, "label", "", "revision label (default: rev-N, the next number)")
	f.StringVar(&bomImportF.notes, "notes", "", "revision notes")
	f.StringArrayVar(&bomImportF.mappings, "map", nil, "override a column's role: <header|number>=<role>, repeatable")
	f.StringVar(&bomImportF.distributor, "distributor", "", "the distributor SKUs belong to, when the file has no distributor column")
	f.StringVar(&bomImportF.delimiter, "delimiter", "", "field delimiter, or \"tab\" (default: the project's last, else sniff)")
	f.StringVar(&bomImportF.comment, "comment", "", "skip lines starting with this character")
	f.BoolVar(&bomImportF.noHeader, "no-header", false, "the first row is data, not column names")
	f.IntVar(&bomImportF.skip, "skip", 0, "drop N lines from the top before parsing")
	f.BoolVar(&bomImportF.noActivate, "no-activate", false, "keep the current revision active")
	f.BoolVar(&bomImportF.dryRun, "dry-run", false, "show what would be imported; send nothing")
	f.BoolVar(&bomImportF.noWait, "no-wait", false, "return once the import has started")
	f.BoolVar(&bomImportF.force, "force", false, "import even with no designator or quantity column")
	f.DurationVar(&bomImportF.timeout, "timeout", 2*time.Minute, "how long to wait for the lines to resolve")

	bomCmd.AddCommand(bomImportCmd)
}
