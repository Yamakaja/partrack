package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

var buildWriteF struct {
	quantity int
	revision string
	notes    string
	submit   bool
	timeout  time.Duration
	undo     bool
	clear    bool
	yes      bool
}

var buildsNewCmd = &cobra.Command{
	Use:   "new <project> -q N",
	Short: "Plan a build of N boards",
	Long: `Create a draft build of a project's active revision (or --revision).
--submit also submits it, which puts its shortfall into the cart.

  pt builds new "Power Supply v3" -q 10
  pt builds new @1 -q 25 --revision rev-2 --submit`,
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runBuildsNew(cmd.Context(), args[0])
	},
}

var buildsSetCmd = &cobra.Command{
	Use:   "set <build>",
	Short: "Change a draft build's quantity or notes",
	Args:  usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runBuildsSet(cmd, args[0])
	},
}

var buildsExcludeCmd = &cobra.Command{
	Use:   "exclude <build> <refdes>…",
	Short: "Leave designators out of a build (DNP for this run)",
	Long: `Exclude designators from a build: they are not kitted and their parts are
not reserved or ordered. --undo brings the named ones back; --clear brings
every one back.

  pt builds exclude @1 R7 C12
  pt builds exclude @1 R7 --undo
  pt builds exclude @1 --clear`,
	Args: usageArgs(cobra.MinimumNArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runBuildsExclude(cmd.Context(), args[0], args[1:])
	},
}

var buildsOverrideCmd = &cobra.Command{
	Use:   "override <build> <line> use-available|skip|none",
	Short: "Build a line from what is on hand, or skip it",
	Long: `use-available builds the line from stock alone, ordering nothing for it;
skip leaves it out; none removes the override. <line> is a designator or line id
in the build's revision.

  pt builds override @1 U3 use-available`,
	Args: usageArgs(cobra.ExactArgs(3)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runBuildsOverride(cmd.Context(), args[0], args[1], args[2])
	},
}

var buildsSubmitCmd = &cobra.Command{
	Use:   "submit <build>",
	Short: "Submit a draft build: reserve stock and put the shortfall in the cart",
	Long: `Submitting waits while the server is still choosing substitutes, and
refreshes them first when stock has changed since (--timeout bounds the wait).`,
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runBuildsSubmit(cmd.Context(), args[0])
	},
}

var buildsAssembleCmd = &cobra.Command{
	Use:   "assemble <build> --yes",
	Short: "Record a build as assembled, deducting its parts from stock",
	Long: `Deduct the build's parts from stock and mark it assembled. -q records a
smaller run than planned. Irreversible, so it needs --yes.

  pt builds assemble @1 --yes
  pt builds assemble @1 -q 8 --yes`,
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runBuildsAssemble(cmd, args[0])
	},
}

var buildsCancelCmd = &cobra.Command{
	Use:   "cancel <build> --yes",
	Short: "Cancel a build, releasing what it reserved",
	Args:  usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runBuildsCancel(cmd.Context(), args[0])
	},
}

func buildPath(teamID, buildID string) string {
	return teamAPI(teamID) + "/builds/" + buildID
}

// showBuild prints a build after a write, as `pt builds show` does.
func showBuild(ctx context.Context, buildID string) error {
	saved := buildShowFlags
	defer func() { buildShowFlags = saved }()
	buildShowFlags = buildsShowFlags{}
	return runBuildsShow(ctx, buildID)
}

func runBuildsNew(ctx context.Context, projectRef string) error {
	if buildWriteF.quantity <= 0 {
		return exitErrf(ExitUsage, "-q/--quantity is required: how many boards?")
	}
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	p, err := ap.resolveProjectRef(ctx, teamID, projectRef)
	if err != nil {
		return err
	}
	revID, revLabel, err := ap.revisionFor(ctx, teamID, p, buildWriteF.revision)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	body := map[string]any{"project_id": p.ID, "bom_revision_id": revID, "quantity": buildWriteF.quantity}
	if buildWriteF.notes != "" {
		body["notes"] = buildWriteF.notes
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := client.Post(ctx, teamAPI(teamID)+"/builds", body, &created); err != nil {
		return err
	}
	ap.remember(teamID, Ref{Kind: kindBuild, ID: created.ID, Label: p.Name + " " + revLabel})
	note("created build %s: %d × %s %s", shortID(created.ID), buildWriteF.quantity, p.Name, revLabel)
	if buildWriteF.submit {
		if err := submitBuild(ctx, client, teamID, created.ID); err != nil {
			return err
		}
	}
	return showBuild(ctx, created.ID)
}

func runBuildsSet(cmd *cobra.Command, ref string) error {
	ctx := cmd.Context()
	body := map[string]any{}
	if cmd.Flags().Changed("quantity") {
		if buildWriteF.quantity <= 0 {
			return exitErrf(ExitUsage, "--quantity must be positive")
		}
		body["quantity"] = buildWriteF.quantity
	}
	if cmd.Flags().Changed("notes") {
		body["notes"] = buildWriteF.notes
	}
	if len(body) == 0 {
		return exitErrf(ExitUsage, "nothing to change — pass -q or --notes")
	}
	teamID, buildID, client, err := buildTarget(ctx, ref)
	if err != nil {
		return err
	}
	if err := client.Patch(ctx, buildPath(teamID, buildID), body, nil); err != nil {
		return err
	}
	return showBuild(ctx, buildID)
}

func buildTarget(ctx context.Context, ref string) (string, string, *Client, error) {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return "", "", nil, err
	}
	buildID, err := ap.resolveBuildRef(ctx, teamID, ref)
	if err != nil {
		return "", "", nil, err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return "", "", nil, err
	}
	return teamID, buildID, client, nil
}

func fetchBuildDetail(ctx context.Context, client *Client, teamID, buildID string) (*BuildDetail, error) {
	var b BuildDetail
	if err := client.Get(ctx, buildPath(teamID, buildID), nil, &b); err != nil {
		return nil, err
	}
	return &b, nil
}

func runBuildsExclude(ctx context.Context, ref string, designators []string) error {
	if !buildWriteF.clear && len(designators) == 0 {
		return exitErrf(ExitUsage, "name the designators to exclude, or --clear")
	}
	teamID, buildID, client, err := buildTarget(ctx, ref)
	if err != nil {
		return err
	}
	b, err := fetchBuildDetail(ctx, client, teamID, buildID)
	if err != nil {
		return err
	}
	set := map[string]bool{}
	var out []string
	add := func(d string) {
		if k := strings.ToUpper(d); !set[k] {
			set[k] = true
			out = append(out, d)
		}
	}
	var named []string
	for _, d := range designators {
		named = append(named, splitDesignators(d)...)
	}
	switch {
	case buildWriteF.clear:
		out = []string{}
	case buildWriteF.undo:
		drop := map[string]bool{}
		for _, d := range named {
			drop[strings.ToUpper(d)] = true
		}
		out = []string{}
		for _, d := range b.ExcludedDesignators {
			if !drop[strings.ToUpper(d)] {
				add(d)
			}
		}
	default:
		for _, d := range b.ExcludedDesignators {
			add(d)
		}
		for _, d := range named {
			add(d)
		}
	}
	if err := client.Put(ctx, buildPath(teamID, buildID)+"/excluded-designators",
		map[string]any{"designators": out}, nil); err != nil {
		return err
	}
	return showBuild(ctx, buildID)
}

func runBuildsOverride(ctx context.Context, ref, lineRef, kind string) error {
	var override any
	switch strings.ToLower(strings.ReplaceAll(kind, "_", "-")) {
	case "use-available", "available":
		override = "use_available"
	case "skip":
		override = "skip"
	case "none", "clear", "remove":
		override = nil
	default:
		return exitErrf(ExitUsage, "override must be use-available, skip or none, not %q", kind)
	}
	teamID, buildID, client, err := buildTarget(ctx, ref)
	if err != nil {
		return err
	}
	b, err := fetchBuildDetail(ctx, client, teamID, buildID)
	if err != nil {
		return err
	}
	scope := lineScope{project: b.ProjectID, revision: b.BomRevisionID}
	t, err := ap.resolveBOMLine(ctx, teamID, lineRef, scope)
	if err != nil {
		return err
	}
	if t.BOM.RevisionID != b.BomRevisionID {
		return exitErrf(ExitUsage, "%s is a line of revision %s, but the build is of %s",
			lineRef, t.BOM.RevisionLabel, b.BomRevisionLabel)
	}
	if err := client.Patch(ctx, buildPath(teamID, buildID)+"/line-item-overrides/"+t.Line.ID,
		map[string]any{"override_type": override}, nil); err != nil {
		return err
	}
	return showBuild(ctx, buildID)
}

func runBuildsSubmit(ctx context.Context, ref string) error {
	teamID, buildID, client, err := buildTarget(ctx, ref)
	if err != nil {
		return err
	}
	if err := submitBuild(ctx, client, teamID, buildID); err != nil {
		return err
	}
	return showBuild(ctx, buildID)
}

// submitBuild submits, riding out the two conflicts that only mean "not yet":
// substitute selections still being computed (wait and retry) and selections
// gone stale since (refresh, then retry).
func submitBuild(ctx context.Context, client *Client, teamID, buildID string) error {
	deadline := time.Now().Add(buildWriteF.timeout)
	refreshed := false
	for {
		err := client.Post(ctx, buildPath(teamID, buildID)+"/submit", nil, nil)
		var apiErr *APIError
		if err == nil || !errors.As(err, &apiErr) {
			if err == nil {
				note("submitted build %s; its shortfall is in the cart", shortID(buildID))
			}
			return err
		}
		switch apiErr.Code {
		case "SUBSTITUTE_SELECTIONS_STALE":
			if refreshed {
				return err
			}
			refreshed = true
			if err := client.Post(ctx, buildPath(teamID, buildID)+"/substitute-selections/refresh", nil, nil); err != nil {
				return err
			}
		case "SUBSTITUTE_SELECTIONS_PENDING":
		default:
			return err
		}
		if time.Now().After(deadline) {
			return exitErrf(ExitFailure, "build %s: %s (gave up after %s)", shortID(buildID), apiErr.Message, buildWriteF.timeout)
		}
		select {
		case <-ctx.Done():
			return exitErr(ExitFailure, ctx.Err())
		case <-time.After(submitRetryInterval):
		}
	}
}

// submitRetryInterval spaces submit retries while selections are computed.
var submitRetryInterval = 500 * time.Millisecond

func runBuildsAssemble(cmd *cobra.Command, ref string) error {
	ctx := cmd.Context()
	teamID, buildID, client, err := buildTarget(ctx, ref)
	if err != nil {
		return err
	}
	b, err := fetchBuildDetail(ctx, client, teamID, buildID)
	if err != nil {
		return err
	}
	qty := b.Quantity
	body := map[string]any{}
	if cmd.Flags().Changed("quantity") {
		if buildWriteF.quantity <= 0 {
			return exitErrf(ExitUsage, "--quantity must be positive")
		}
		qty = int32(buildWriteF.quantity)
		body["assembled_quantity"] = qty
	}
	if err := confirmed(buildWriteF.yes, fmt.Sprintf("record %d × %s %s as assembled and deduct its parts from stock",
		qty, b.ProjectName, b.BomRevisionLabel)); err != nil {
		return err
	}
	var res struct {
		DeductionCount int `json:"deduction_count"`
	}
	if err := client.Post(ctx, buildPath(teamID, buildID)+"/checkout", body, &res); err != nil {
		return err
	}
	note("assembled build %s: %d stock deduction%s", shortID(buildID), res.DeductionCount, plural(res.DeductionCount))
	return showBuild(ctx, buildID)
}

func runBuildsCancel(ctx context.Context, ref string) error {
	teamID, buildID, client, err := buildTarget(ctx, ref)
	if err != nil {
		return err
	}
	b, err := fetchBuildDetail(ctx, client, teamID, buildID)
	if err != nil {
		return err
	}
	if err := confirmed(buildWriteF.yes, fmt.Sprintf("cancel the %s build of %d × %s %s, releasing its reservations",
		b.Status, b.Quantity, b.ProjectName, b.BomRevisionLabel)); err != nil {
		return err
	}
	if err := client.Delete(ctx, buildPath(teamID, buildID)); err != nil {
		return err
	}
	note("cancelled build %s", shortID(buildID))
	return showBuild(ctx, buildID)
}

func init() {
	nf := buildsNewCmd.Flags()
	nf.IntVarP(&buildWriteF.quantity, "quantity", "q", 0, "how many boards (required)")
	nf.StringVar(&buildWriteF.revision, "revision", "", "revision by label or id (default: the active one)")
	nf.StringVar(&buildWriteF.notes, "notes", "", "notes")
	nf.BoolVar(&buildWriteF.submit, "submit", false, "submit it straight away")

	sf := buildsSetCmd.Flags()
	sf.IntVarP(&buildWriteF.quantity, "quantity", "q", 0, "new quantity")
	sf.StringVar(&buildWriteF.notes, "notes", "", "new notes")

	ef := buildsExcludeCmd.Flags()
	ef.BoolVar(&buildWriteF.undo, "undo", false, "bring the named designators back")
	ef.BoolVar(&buildWriteF.clear, "clear", false, "bring every excluded designator back")

	for _, c := range []*cobra.Command{buildsNewCmd, buildsSubmitCmd} {
		c.Flags().DurationVar(&buildWriteF.timeout, "timeout", 30*time.Second,
			"how long to wait while substitute selections are computed")
	}
	buildsAssembleCmd.Flags().IntVarP(&buildWriteF.quantity, "quantity", "q", 0, "boards actually assembled (default: the planned quantity)")
	addYesFlag(buildsAssembleCmd, &buildWriteF.yes)
	addYesFlag(buildsCancelCmd, &buildWriteF.yes)

	buildsCmd.AddCommand(buildsNewCmd, buildsSetCmd, buildsExcludeCmd, buildsOverrideCmd,
		buildsSubmitCmd, buildsAssembleCmd, buildsCancelCmd)
}
