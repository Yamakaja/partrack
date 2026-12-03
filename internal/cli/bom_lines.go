package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Yamakaja/partrack/internal/genspec"
	"github.com/spf13/cobra"
)

// Per-line BOM writes: choosing the part a line resolves to, ignoring a line,
// importing a part from a distributor for it, and its approved substitutes.
//
// <line> is a designator (R12), an id prefix, or @N from the last `pt bom show`
// / `pt bom stock`. The project and revision default to the ones the last BOM
// command used; --project / --revision name them explicitly.

var (
	bomLineScope lineScope
	bomResolveF  struct{ createGeneric bool }
	bomAcceptF   struct {
		fuzzy  bool
		dryRun bool
	}
	bomImportPartF struct {
		listing string
		also    []string
	}
	bomSubsF struct {
		from string
		yes  bool
	}
)

var bomActivateCmd = &cobra.Command{
	Use:   "activate <project> <revision>",
	Short: "Make a revision the project's active one",
	Long: `Stock checks and new builds run against the active revision.

  pt bom activate "Power Supply v3" rev-2`,
	Args: usageArgs(cobra.ExactArgs(2)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runBOMActivate(cmd.Context(), args[0], args[1])
	},
}

var bomCandidatesCmd = &cobra.Command{
	Use:   "candidates <line>",
	Short: "Catalog parts that satisfy a line's parametric spec",
	Long: `List the catalog parts that satisfy a line the parser read as a value spec
(category, package and value within tolerance) — the set the import chose from.
Rows are numbered, so ` + "`pt bom resolve <line> @2`" + ` picks one.

  pt bom candidates R12`,
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runBOMCandidates(cmd.Context(), args[0])
	},
}

var bomResolveCmd = &cobra.Command{
	Use:   "resolve <line> [<part> | --create-generic]",
	Short: "Choose the part a BOM line resolves to",
	Long: `Resolve a line to a part — any part reference works, including @N from
` + "`pt bom candidates`" + ` or ` + "`pt parts`" + `. --create-generic instead creates (or finds) the
generic part the line's interpretation describes, and resolves to that.

  pt bom resolve R12 RC0402FR-0710KL
  pt bom candidates C3 && pt bom resolve C3 @1
  pt bom resolve R7 --create-generic`,
	Args: usageArgs(cobra.RangeArgs(1, 2)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runBOMResolve(cmd.Context(), args)
	},
}

var bomIgnoreCmd = &cobra.Command{
	Use:   "ignore <line>",
	Short: "Leave a line out of stock checks, builds and the cart",
	Args:  usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runBOMIgnore(cmd.Context(), args[0], true)
	},
}

var bomUnignoreCmd = &cobra.Command{
	Use:   "unignore <line>",
	Short: "Bring an ignored line back",
	Args:  usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runBOMIgnore(cmd.Context(), args[0], false)
	},
}

var bomAcceptCmd = &cobra.Command{
	Use:   "accept --fuzzy",
	Short: "Accept every fuzzy MPN match in a revision",
	Long: `A fuzzy MPN match (the MPN matched as a substring) resolves but stays in the
review queue. --fuzzy confirms every such line as it stands; --dry-run lists them.

  pt bom accept --fuzzy --project "Power Supply v3" --dry-run`,
	Args: usageArgs(cobra.NoArgs),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runBOMAccept(cmd.Context())
	},
}

var bomImportPartCmd = &cobra.Command{
	Use:   "import-part <line> --listing <distributor>:<sku>",
	Short: "Import a part from a distributor and resolve a line to it",
	Long: `Fetch a distributor SKU, create the part and its listing (or find them), and
resolve the line to it. When the line's own distributor lookup has finished,
--also adds further listings for the same part from other distributors.

  pt bom import-part U3 --listing DigiKey:296-1395-5-ND
  pt bom import-part U3 --listing DigiKey:296-1395-5-ND --also Mouser:595-LM358DR`,
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runBOMImportPart(cmd.Context(), args[0])
	},
}

var bomSubsCmd = &cobra.Command{
	Use:   "subs <line>",
	Short: "A line's approved substitutes",
	Long: `List a line's approved substitutes, in preference order. Stock checks and
builds fall back to them when the primary part is short.

  pt bom subs U3
  pt bom subs add U3 LM358DR
  pt bom subs rm U3 LM358DR --yes
  pt bom subs order U3 LM2904DR LM358DR
  pt bom subs copy U3 --from rev-1`,
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runBOMSubs(cmd.Context(), args[0])
	},
}

var bomSubsAddCmd = &cobra.Command{
	Use:   "add <line> <part>…",
	Short: "Approve substitutes for a line",
	Args:  usageArgs(cobra.MinimumNArgs(2)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runBOMSubsEdit(cmd.Context(), "add", args[0], args[1:])
	},
}

var bomSubsRmCmd = &cobra.Command{
	Use:   "rm <line> <part>…",
	Short: "Remove approved substitutes from a line (needs --yes)",
	Args:  usageArgs(cobra.MinimumNArgs(2)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runBOMSubsEdit(cmd.Context(), "rm", args[0], args[1:])
	},
}

var bomSubsOrderCmd = &cobra.Command{
	Use:   "order <line> <part>…",
	Short: "Set a line's substitute preference order",
	Args:  usageArgs(cobra.MinimumNArgs(2)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runBOMSubsEdit(cmd.Context(), "order", args[0], args[1:])
	},
}

var bomSubsCopyCmd = &cobra.Command{
	Use:   "copy <line> --from <revision>",
	Short: "Copy a line's substitutes from the same line in another revision",
	Args:  usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runBOMSubsEdit(cmd.Context(), "copy", args[0], nil)
	},
}

func itemPath(teamID string, t *lineTarget) string {
	return t.revisionPath(teamID) + "/items/" + t.Line.ID
}

// printLine re-reads a line after a write and prints it as `pt bom show`
// would, as a single record.
func printLine(ctx context.Context, teamID string, t *lineTarget) error {
	rev, err := ap.fetchRevision(ctx, teamID, t.BOM)
	if err != nil {
		return err
	}
	for _, l := range rev.Items {
		if l.ID != t.Line.ID {
			continue
		}
		if ap.format == FormatJSON {
			return writeJSON(ap.out, map[string]any{
				"project": t.BOM.ProjectName, "revision": t.BOM.RevisionLabel, "line": l,
			})
		}
		state := stateLabel(strOr(l.ResolutionState, ""))
		if l.Ignored {
			state = "ignored"
		}
		pairs := [][2]string{
			{"Line", l.ReferenceDesignators},
			{"In", t.BOM.ProjectName + " " + t.BOM.RevisionLabel},
			{"Qty", fmt.Sprint(l.Quantity)},
			{"Value", str(l.Value)},
			{"Part", strings.TrimSpace(str(l.ResolvedPartMpn) + "  " + strOr(l.ResolvedPartMfr, ""))},
			{"State", state},
		}
		if len(l.Substitutes) > 0 {
			subs := make([]string, len(l.Substitutes))
			for i, s := range l.Substitutes {
				subs[i] = strOr(s.PartMpn, shortID(s.PartID))
			}
			pairs = append(pairs, [2]string{"Substitutes", strings.Join(subs, ", ")})
		}
		writeKV(ap.out, pairs)
		return nil
	}
	return exitErrf(ExitNotFound, "the line is no longer in the revision")
}

func runBOMActivate(ctx context.Context, projectRef, revRef string) error {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	p, err := ap.resolveProjectRef(ctx, teamID, projectRef)
	if err != nil {
		return err
	}
	revID, label, err := ap.revisionFor(ctx, teamID, p, revRef)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	if err := client.Patch(ctx, teamAPI(teamID)+"/projects/"+p.ID,
		map[string]any{"active_bom_revision_id": revID}, nil); err != nil {
		return err
	}
	ap.setBOMContext(teamID, bomContext{ProjectID: p.ID, ProjectName: p.Name, RevisionID: revID, RevisionLabel: label})
	note("%s: revision %s is now active", p.Name, label)
	return runProjectsShow(ctx, p.ID)
}

func runBOMCandidates(ctx context.Context, ref string) error {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	t, err := ap.resolveBOMLine(ctx, teamID, ref, bomLineScope)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	var resp struct {
		Items []struct {
			PartID         string   `json:"part_id"`
			Mpn            *string  `json:"mpn"`
			Manufacturer   *string  `json:"manufacturer"`
			Package        *string  `json:"package"`
			Description    *string  `json:"description"`
			ValueSI        *float64 `json:"value_si"`
			Scope          string   `json:"scope"`
			QuantityOnHand *int32   `json:"quantity_on_hand"`
		} `json:"items"`
	}
	if err := client.Get(ctx, itemPath(teamID, t)+"/generic-candidates", nil, &resp); err != nil {
		return err
	}
	refs := make([]Ref, len(resp.Items))
	for i, c := range resp.Items {
		refs[i] = identOf(c.PartID, c.Mpn, c.Manufacturer)
	}
	ap.saveResults(teamID, kindPart, refs)

	if ap.format == FormatJSON {
		return writeJSON(ap.out, map[string]any{"line": t.Line.ReferenceDesignators, "items": resp.Items})
	}
	if len(resp.Items) == 0 {
		fmt.Fprintf(ap.out, "No catalog part satisfies %s (%s). `pt bom resolve %s --create-generic` makes one.\n",
			truncate(t.Line.ReferenceDesignators, 30), str(t.Line.Value), ref)
		return nil
	}
	rows := make([][]string, len(resp.Items))
	for i, c := range resp.Items {
		rows[i] = numberedRow(i+1, []string{shortID(c.PartID), str(c.Mpn), str(c.Manufacturer),
			str(c.Package), num(c.QuantityOnHand), truncate(str(c.Description), 40)})
	}
	writeTable(ap.out, []string{"#", "ID", "MPN", "MFR", "PKG", "STOCK", "DESC"}, rows)
	fmt.Fprintf(ap.out, "%d candidate%s for %s — `pt bom resolve %s @N` picks one\n",
		len(rows), plural(len(rows)), truncate(t.Line.ReferenceDesignators, 30), ref)
	return nil
}

func runBOMResolve(ctx context.Context, args []string) error {
	if (len(args) == 2) == bomResolveF.createGeneric {
		return exitErrf(ExitUsage, "give a part to resolve to, or --create-generic — exactly one")
	}
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	// The part is resolved before the line: resolving the line rewrites the
	// saved BOM context, and the part may be @N from the listing before it.
	var partID string
	if len(args) == 2 {
		if partID, err = ap.resolvePart(ctx, args[1]); err != nil {
			return err
		}
	}
	t, err := ap.resolveBOMLine(ctx, teamID, args[0], bomLineScope)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	if bomResolveF.createGeneric {
		if partID, err = createGenericForLine(ctx, client, teamID, t); err != nil {
			return err
		}
	}
	if err := client.Patch(ctx, itemPath(teamID, t), map[string]any{"resolved_part_id": partID}, nil); err != nil {
		return err
	}
	return printLine(ctx, teamID, t)
}

// createGenericForLine creates (or finds) the generic part a line's
// interpretation describes, as the web review gate does.
func createGenericForLine(ctx context.Context, client *Client, teamID string, t *lineTarget) (string, error) {
	var interp genspec.Interpretation
	if len(t.Line.Interpretation) == 0 || json.Unmarshal(t.Line.Interpretation, &interp) != nil ||
		interp.Route != genspec.RouteParametric {
		return "", exitErrf(ExitUsage,
			"%s was not read as a value spec, so there is no generic part to create — resolve it to a part instead",
			truncate(t.Line.ReferenceDesignators, 30))
	}
	rd, err := ap.loadRefData(ctx)
	if err != nil {
		return "", err
	}
	cat, err := rd.resolveCategory(interp.Category)
	if err != nil {
		return "", err
	}
	body := map[string]any{"team_id": teamID, "category_id": cat.ID}
	params := []map[string]string{}
	for _, p := range interp.Params {
		if p.Slug == genspec.PackageSlug {
			body["package"] = p.Raw
			continue
		}
		params = append(params, map[string]string{"slug": p.Slug, "value": p.Raw})
	}
	body["params"] = params
	var res struct {
		PartID   string `json:"part_id"`
		Existing bool   `json:"existing"`
	}
	if err := client.Post(ctx, "/parts/generic", body, &res); err != nil {
		return "", err
	}
	if res.Existing {
		note("using the existing generic part %s", shortID(res.PartID))
	} else {
		note("created generic part %s", shortID(res.PartID))
	}
	return res.PartID, nil
}

func runBOMIgnore(ctx context.Context, ref string, ignored bool) error {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	t, err := ap.resolveBOMLine(ctx, teamID, ref, bomLineScope)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	if err := client.Patch(ctx, itemPath(teamID, t), map[string]any{"ignored": ignored}, nil); err != nil {
		return err
	}
	return printLine(ctx, teamID, t)
}

func runBOMAccept(ctx context.Context) error {
	if !bomAcceptF.fuzzy {
		return exitErrf(ExitUsage, "say what to accept: --fuzzy (every fuzzy MPN match)")
	}
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	bom, err := ap.resolveBOMScope(ctx, teamID, bomLineScope)
	if err != nil {
		return err
	}
	rev, err := ap.fetchRevision(ctx, teamID, bom)
	if err != nil {
		return err
	}
	bom.RevisionLabel = rev.Label
	ap.setBOMContext(teamID, bom)

	var fuzzy []BOMLineItem
	for _, l := range rev.Items {
		if !l.Ignored && strOr(l.ResolutionState, "") == "auto_mpn_fuzzy" && l.ResolvedPartID != nil {
			fuzzy = append(fuzzy, l)
		}
	}
	accepted := make([]map[string]any, 0, len(fuzzy))
	if !bomAcceptF.dryRun {
		client, err := ap.requireAuthedClient()
		if err != nil {
			return err
		}
		t := &lineTarget{BOM: bom}
		for _, l := range fuzzy {
			t.Line = l
			if err := client.Patch(ctx, itemPath(teamID, t),
				map[string]any{"resolved_part_id": *l.ResolvedPartID}, nil); err != nil {
				return err
			}
		}
	}
	for _, l := range fuzzy {
		accepted = append(accepted, map[string]any{
			"line_item_id": l.ID, "refdes": l.ReferenceDesignators,
			"bom_mpn": l.MPN, "mpn": l.ResolvedPartMpn,
		})
	}
	if ap.format == FormatJSON {
		return writeJSON(ap.out, map[string]any{"dry_run": bomAcceptF.dryRun, "accepted": accepted})
	}
	if len(fuzzy) == 0 {
		fmt.Fprintf(ap.out, "%s %s has no fuzzy MPN matches.\n", bom.ProjectName, bom.RevisionLabel)
		return nil
	}
	rows := make([][]string, len(fuzzy))
	for i, l := range fuzzy {
		rows[i] = []string{truncate(l.ReferenceDesignators, 24), str(l.MPN), str(l.ResolvedPartMpn)}
	}
	writeTable(ap.out, []string{"REFDES", "BOM MPN", "MATCHED"}, rows)
	if bomAcceptF.dryRun {
		fmt.Fprintf(ap.out, "Dry run: would accept %d fuzzy match%s. Nothing was changed.\n", len(fuzzy), pluralES(len(fuzzy)))
	} else {
		fmt.Fprintf(ap.out, "Accepted %d fuzzy match%s.\n", len(fuzzy), pluralES(len(fuzzy)))
	}
	return nil
}

func pluralES(n int) string {
	if n == 1 {
		return ""
	}
	return "es"
}

// listingSpec is a distributor:SKU pair.
type listingSpec struct {
	DistributorID string `json:"distributor_id"`
	SKU           string `json:"sku"`
}

func parseListingSpec(ctx context.Context, spec string) (listingSpec, error) {
	dist, sku, ok := strings.Cut(spec, ":")
	if !ok || strings.TrimSpace(dist) == "" || strings.TrimSpace(sku) == "" {
		return listingSpec{}, exitErrf(ExitUsage, "bad listing %q: expected <distributor>:<sku>, e.g. DigiKey:296-1395-5-ND", spec)
	}
	id, err := ap.resolveDistributor(ctx, dist)
	if err != nil {
		return listingSpec{}, err
	}
	return listingSpec{DistributorID: id, SKU: strings.TrimSpace(sku)}, nil
}

func runBOMImportPart(ctx context.Context, ref string) error {
	if bomImportPartF.listing == "" {
		return exitErrf(ExitUsage, "--listing <distributor>:<sku> is required")
	}
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	primary, err := parseListingSpec(ctx, bomImportPartF.listing)
	if err != nil {
		return err
	}
	var also []listingSpec
	for _, s := range splitList(bomImportPartF.also) {
		l, err := parseListingSpec(ctx, s)
		if err != nil {
			return err
		}
		also = append(also, l)
	}
	t, err := ap.resolveBOMLine(ctx, teamID, ref, bomLineScope)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}

	// A line whose distributor lookup has finished carries an enriched
	// resolve item: committing it takes the primary listing plus any others.
	// Without one, the line is enriched directly from the one SKU.
	ri := t.Line.ResolveItem
	if ri != nil && strOr(ri.Status, "") == "enriched" {
		body := map[string]any{"primary_distributor_id": primary.DistributorID, "primary_sku": primary.SKU}
		if len(also) > 0 {
			body["additional_listings"] = also
		}
		if err := client.Post(ctx, teamAPI(teamID)+"/parts/resolve/"+ri.ID+"/commit", body, nil); err != nil {
			return err
		}
	} else {
		if len(also) > 0 {
			return exitErrf(ExitUsage,
				"--also needs the line's distributor lookup to have finished; import with --listing alone, then add listings to the part")
		}
		if err := client.Post(ctx, itemPath(teamID, t)+"/enrich", primary, nil); err != nil {
			return err
		}
	}
	return printLine(ctx, teamID, t)
}

func runBOMSubs(ctx context.Context, ref string) error {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	t, err := ap.resolveBOMLine(ctx, teamID, ref, bomLineScope)
	if err != nil {
		return err
	}
	refs := make([]Ref, len(t.Line.Substitutes))
	for i, s := range t.Line.Substitutes {
		refs[i] = identOf(s.PartID, s.PartMpn, nil)
	}
	ap.saveResults(teamID, kindPart, refs)
	if ap.format == FormatJSON {
		return writeJSON(ap.out, map[string]any{
			"line": t.Line.ReferenceDesignators, "primary": t.Line.ResolvedPartMpn, "substitutes": t.Line.Substitutes,
		})
	}
	fmt.Fprintf(ap.out, "%s → %s\n", truncate(t.Line.ReferenceDesignators, 40), str(t.Line.ResolvedPartMpn))
	if len(refs) == 0 {
		fmt.Fprintln(ap.out, "No approved substitutes.")
		return nil
	}
	rows := make([][]string, len(refs))
	for i, s := range t.Line.Substitutes {
		rows[i] = numberedRow(i+1, []string{shortID(s.PartID), str(s.PartMpn)})
	}
	writeTable(ap.out, []string{"#", "ID", "MPN"}, rows)
	return nil
}

func runBOMSubsEdit(ctx context.Context, op, lineRef string, partRefs []string) error {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	// Parts first: they may be @N into the listing the line lookup replaces.
	partIDs := make([]string, len(partRefs))
	for i, ref := range partRefs {
		if partIDs[i], err = ap.resolvePart(ctx, ref); err != nil {
			return err
		}
	}
	t, err := ap.resolveBOMLine(ctx, teamID, lineRef, bomLineScope)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	base := itemPath(teamID, t) + "/substitutes"
	switch op {
	case "add":
		for _, id := range partIDs {
			if err := client.Post(ctx, base, map[string]any{"part_id": id}, nil); err != nil {
				return err
			}
		}
	case "rm":
		if err := confirmed(bomSubsF.yes, fmt.Sprintf("remove %d substitute%s from %s",
			len(partIDs), plural(len(partIDs)), truncate(t.Line.ReferenceDesignators, 30))); err != nil {
			return err
		}
		for _, id := range partIDs {
			if err := client.Delete(ctx, base+"/"+id); err != nil {
				return err
			}
		}
	case "order":
		if err := client.Put(ctx, base+"/order", map[string]any{"part_ids": partIDs}, nil); err != nil {
			return err
		}
	case "copy":
		if bomSubsF.from == "" {
			return exitErrf(ExitUsage, "--from <revision> is required")
		}
		p, err := ap.resolveProjectRef(ctx, teamID, t.BOM.ProjectID)
		if err != nil {
			return err
		}
		srcID, _, err := ap.revisionFor(ctx, teamID, p, bomSubsF.from)
		if err != nil {
			return err
		}
		if err := client.Post(ctx, base+"/import", map[string]any{"source_revision_id": srcID}, nil); err != nil {
			return err
		}
	}
	return printLine(ctx, teamID, t)
}

func init() {
	for _, c := range []*cobra.Command{bomCandidatesCmd, bomResolveCmd, bomIgnoreCmd, bomUnignoreCmd,
		bomAcceptCmd, bomImportPartCmd, bomSubsCmd, bomSubsAddCmd, bomSubsRmCmd, bomSubsOrderCmd, bomSubsCopyCmd} {
		addLineScopeFlags(c, &bomLineScope)
	}
	bomResolveCmd.Flags().BoolVar(&bomResolveF.createGeneric, "create-generic", false,
		"create (or find) the generic part the line's value describes, and resolve to it")
	bomAcceptCmd.Flags().BoolVar(&bomAcceptF.fuzzy, "fuzzy", false, "accept every fuzzy MPN match")
	bomAcceptCmd.Flags().BoolVar(&bomAcceptF.dryRun, "dry-run", false, "list what would be accepted; change nothing")
	bomImportPartCmd.Flags().StringVar(&bomImportPartF.listing, "listing", "", "the primary listing, <distributor>:<sku>")
	bomImportPartCmd.Flags().StringSliceVar(&bomImportPartF.also, "also", nil, "further listings for the same part, <distributor>:<sku>")
	bomSubsCopyCmd.Flags().StringVar(&bomSubsF.from, "from", "", "the revision to copy from, by label or id")
	addYesFlag(bomSubsRmCmd, &bomSubsF.yes)

	bomSubsCmd.AddCommand(bomSubsAddCmd, bomSubsRmCmd, bomSubsOrderCmd, bomSubsCopyCmd)
	bomCmd.AddCommand(bomActivateCmd, bomCandidatesCmd, bomResolveCmd, bomIgnoreCmd, bomUnignoreCmd,
		bomAcceptCmd, bomImportPartCmd, bomSubsCmd)
}
