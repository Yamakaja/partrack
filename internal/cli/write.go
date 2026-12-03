package cli

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

// Write commands.
//
// The rules every write follows:
//
//   - Flags only, never a prompt: pt is driven by scripts and agents as much as
//     by people, and a prompt is a hang to both.
//   - Additive writes (create, add, receive, set a field) just happen.
//     Destructive or irreversible ones (cancel, clear, remove, convert,
//     assemble, export) refuse with exit 7 unless --yes is given, and say what
//     they would have done. Nothing is changed by the refusal.
//   - --dry-run, where a command has one, prints what would be sent and sends
//     nothing.
//   - A successful write prints the object it produced, the same way the
//     matching `show` command would — and so `--format json` returns it.

// confirmed refuses an unconfirmed destructive write with ExitConfirm. what
// describes the action in the imperative ("cancel order 3f2a…").
func confirmed(yes bool, what string) error {
	if yes {
		return nil
	}
	return exitErrf(ExitConfirm, "this would %s — re-run with --yes to confirm", what)
}

// addYesFlag registers --yes on a destructive command.
func addYesFlag(cmd *cobra.Command, p *bool) {
	cmd.Flags().BoolVarP(p, "yes", "y", false, "confirm this destructive or irreversible action")
}

// note prints a one-line status message on stderr, where it cannot corrupt
// piped output.
func note(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "pt: "+format+"\n", args...)
}

// teamAPI is the API prefix for team-scoped resources.
func teamAPI(teamID string) string {
	return "/teams/" + teamID
}

// parsePositive reads a count argument.
func parsePositive(what, s string) (int32, error) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n <= 0 {
		return 0, exitErrf(ExitUsage, "%s must be a positive whole number, not %q", what, s)
	}
	return int32(n), nil
}

// resolveRow handles @N for a listing whose rows are themselves addressable —
// a BOM line, a cart item — returning the saved row.
func (a *app) resolveRow(ref, rowKind, listCmd string) (Ref, *State, error) {
	n, err := strconv.Atoi(strings.TrimPrefix(ref, "@"))
	if err != nil || n < 1 {
		return Ref{}, nil, exitErrf(ExitUsage, "bad reference %q: expected @1, @2, … from the last listing", ref)
	}
	s := a.loadState()
	if s.RowKind != rowKind {
		return Ref{}, nil, exitErrf(ExitUsage,
			"the last listing was not %s, so %s does not name one — run `%s` first",
			rowKindPlural(rowKind), ref, listCmd)
	}
	if n > len(s.Results) {
		return Ref{}, nil, exitErrf(ExitNotFound, "%s is out of range — the last listing returned %d rows", ref, len(s.Results))
	}
	return s.Results[n-1], s, nil
}

func rowKindPlural(rowKind string) string {
	switch rowKind {
	case rowBOMLine:
		return "BOM lines"
	case rowCartItem:
		return "cart items"
	case rowListItem:
		return "list rows"
	}
	return rowKind + "s"
}

// --- BOM lines -------------------------------------------------------------------

// lineScope is the --project / --revision pair every per-line command takes.
// Both are optional: without them a line is looked up in the revision the last
// BOM command worked on.
type lineScope struct {
	project  string
	revision string
}

func addLineScopeFlags(cmd *cobra.Command, s *lineScope) {
	cmd.Flags().StringVarP(&s.project, "project", "P", "", "the project (default: the one the last BOM command used)")
	cmd.Flags().StringVar(&s.revision, "revision", "", "the revision by label or id (default: the active one)")
}

// lineTarget is a resolved BOM line with its project and revision.
type lineTarget struct {
	BOM  bomContext
	Rev  *RevisionDetail
	Line BOMLineItem
}

// linePath is the API path of the line's revision.
func (t *lineTarget) revisionPath(teamID string) string {
	return teamAPI(teamID) + "/projects/" + t.BOM.ProjectID + "/revisions/" + t.BOM.RevisionID
}

// resolveBOMScope picks the project and revision a BOM write targets: the
// flags when given, else the context the last BOM command left behind.
func (a *app) resolveBOMScope(ctx context.Context, teamID string, scope lineScope) (bomContext, error) {
	projectRef := scope.project
	s := a.loadState()
	if projectRef == "" {
		if s.BOM == nil {
			return bomContext{}, exitErrf(ExitUsage,
				"which project? — pass --project, or run `pt bom show <project>` first")
		}
		if scope.revision == "" {
			return *s.BOM, nil
		}
		projectRef = s.BOM.ProjectID
	}
	p, err := a.resolveProjectRef(ctx, teamID, projectRef)
	if err != nil {
		return bomContext{}, err
	}
	revID, revLabel, err := a.revisionFor(ctx, teamID, p, scope.revision)
	if err != nil {
		return bomContext{}, err
	}
	return bomContext{ProjectID: p.ID, ProjectName: p.Name, RevisionID: revID, RevisionLabel: revLabel}, nil
}

// fetchRevision reads a revision with its lines.
func (a *app) fetchRevision(ctx context.Context, teamID string, bom bomContext) (*RevisionDetail, error) {
	client, err := a.requireAuthedClient()
	if err != nil {
		return nil, err
	}
	var rev RevisionDetail
	path := teamAPI(teamID) + "/projects/" + bom.ProjectID + "/revisions/" + bom.RevisionID
	if err := client.Get(ctx, path, nil, &rev); err != nil {
		return nil, err
	}
	return &rev, nil
}

// resolveBOMLine turns a line reference into the line. A line is named by:
//
//	@N         row N of the last `pt bom show` / `pt bom stock`
//	R12        one of its reference designators
//	3f2a       a line id prefix (4+ hex characters), or a full id
//
// in the revision chosen by scope (see resolveBOMScope). A designator match
// reports the line it picked on stderr, since the line usually carries several.
func (a *app) resolveBOMLine(ctx context.Context, teamID, ref string, scope lineScope) (*lineTarget, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, exitErrf(ExitUsage, "empty line reference")
	}

	var bom bomContext
	var lineID string
	if strings.HasPrefix(ref, "@") {
		row, s, err := a.resolveRow(ref, rowBOMLine, "pt bom show <project>")
		if err != nil {
			return nil, err
		}
		if s.BOM == nil || row.Row == "" {
			return nil, exitErrf(ExitNotFound, "%s has no BOM line saved — run `pt bom show <project>` again", ref)
		}
		bom, lineID = *s.BOM, row.Row
	} else {
		var err error
		if bom, err = a.resolveBOMScope(ctx, teamID, scope); err != nil {
			return nil, err
		}
	}

	rev, err := a.fetchRevision(ctx, teamID, bom)
	if err != nil {
		return nil, err
	}
	bom.RevisionLabel = rev.Label
	a.setBOMContext(teamID, bom)

	if lineID != "" {
		for _, l := range rev.Items {
			if l.ID == lineID {
				return &lineTarget{BOM: bom, Rev: rev, Line: l}, nil
			}
		}
		return nil, exitErrf(ExitNotFound, "%s is no longer in %s revision %s", ref, bom.ProjectName, bom.RevisionLabel)
	}

	line, err := pickOne(ref, "BOM line", rev.Items,
		func(l BOMLineItem) matchRank {
			lower := strings.ToLower(ref)
			if strings.EqualFold(l.ID, ref) || (len(ref) >= minPrefixLen && hexPrefixRe.MatchString(ref) &&
				strings.HasPrefix(strings.ToLower(l.ID), lower)) {
				return matchExact
			}
			for _, d := range splitDesignators(l.ReferenceDesignators) {
				if strings.EqualFold(d, ref) {
					return matchExact
				}
			}
			return matchNone
		},
		func(l BOMLineItem) string {
			return fmt.Sprintf("%-8s %-24s %s", shortID(l.ID), truncate(l.ReferenceDesignators, 24), strOr(l.MPN, dash))
		})
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(line.ReferenceDesignators, ref) {
		note("%s → line %s in %s revision %s", ref, truncate(line.ReferenceDesignators, 40), bom.ProjectName, bom.RevisionLabel)
	}
	return &lineTarget{BOM: bom, Rev: rev, Line: line}, nil
}

// splitDesignators splits a designator list on commas and whitespace.
func splitDesignators(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == ';' })
}
