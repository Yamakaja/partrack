package cli

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

var usedByF struct {
	allRevisions bool
	sections     []string
}

// usageSections are the blocks `pt used-by` can print, in display order.
var usageSections = []string{"projects", "orders", "builds", "checkouts", "cart", "lists"}

var usedByCmd = &cobra.Command{
	Use:   "used-by <part>",
	Short: "Everywhere your team uses a part: projects, orders, builds, checkouts, cart, lists",
	Long: `Where a part is used across the team: the BOMs that name it (as the part or as
an approved substitute), the orders that bought it, the builds that reserve or
consumed it, the checkouts that withdrew it, and the cart and lists it is on.

BOM rows come from each project's current revision; --all-revisions adds the
superseded ones. --section prints only the named blocks.

Rows are numbered across the sections and @N addresses each as its own kind:
a BOM row is its project, then orders, builds, checkouts and lists.

  pt used-by LM358DR
  pt used-by @1 --section projects,builds
  pt orders show @3                       # an order row from the listing`,
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runUsedBy(cmd.Context(), args[0])
	},
}

func runUsedBy(ctx context.Context, ref string) error {
	want := map[string]bool{}
	for _, s := range splitList(usedByF.sections) {
		s = strings.ToLower(s)
		switch s {
		case "project", "bom", "boms":
			s = "projects"
		case "order":
			s = "orders"
		case "build":
			s = "builds"
		case "checkout":
			s = "checkouts"
		case "list":
			s = "lists"
		}
		if !contains(usageSections, s) {
			return exitErrf(ExitUsage, "unknown section %q — available: %s", s, strings.Join(usageSections, ", "))
		}
		want[s] = true
	}
	if len(want) == 0 {
		for _, s := range usageSections {
			want[s] = true
		}
	}

	detail, teamID, err := ap.resolveAndFetch(ctx, ref)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	var u PartUsage
	if err := client.Get(ctx, teamAPI(teamID)+"/parts/"+detail.ID+"/usage", nil, &u); err != nil {
		return err
	}

	type row struct {
		ref   *Ref // nil: not addressable
		cells []string
	}
	type group struct {
		key, title string
		header     []string
		rows       []row
	}
	groups := []*group{
		{key: "projects", title: "PROJECTS", header: []string{"PROJECT", "REVISION", "DESIGNATORS", "PER BOARD", "AS", "STATUS"}},
		{key: "orders", title: "ORDERS", header: []string{"ORDER", "DISTRIBUTOR", "SKU", "STATUS", "ORDERED", "RECEIVED", "PLACED"}},
		{key: "builds", title: "BUILDS", header: []string{"PROJECT", "REVISION", "BOARDS", "STATUS", "NEEDED", "RESERVED", "CONSUMED"}},
		{key: "checkouts", title: "CHECKOUTS", header: []string{"WHEN", "BY", "QTY", "REASON"}},
		{key: "cart", title: "CART", header: []string{"QTY", "SOURCE", "LISTING"}},
		{key: "lists", title: "LISTS", header: []string{"LIST", "OWNER", "QTY", "CHECKED", "SHARED"}},
	}
	byKey := map[string]*group{}
	for _, g := range groups {
		byKey[g.key] = g
	}

	hidden := 0
	for _, b := range u.BOMUsages {
		if b.Superseded && !usedByF.allRevisions {
			hidden++
			continue
		}
		rev := b.RevisionLabel
		switch {
		case b.IsActiveRevision:
			rev += " (active)"
		case b.Superseded:
			rev += " (superseded)"
		}
		as := "part"
		if b.Role == "substitute" {
			as = "substitute"
			if b.SubstituteRank != nil {
				as += " #" + strconv.Itoa(int(*b.SubstituteRank))
			}
			if b.PrimaryPart != nil {
				as += " for " + strOr(b.PrimaryPart.Mpn, strOr(b.PrimaryPart.Description, shortID(b.PrimaryPart.ID)))
			}
		}
		status := b.ProjectStatus
		if b.Ignored {
			status += ", line ignored"
		}
		byKey["projects"].rows = append(byKey["projects"].rows, row{
			&Ref{Kind: kindProject, ID: b.ProjectID, Label: b.ProjectName},
			[]string{b.ProjectName, rev, truncate(b.Designators, 30), strconv.Itoa(int(b.QuantityPerBoard)), as, status},
		})
	}
	for _, o := range u.Orders {
		byKey["orders"].rows = append(byKey["orders"].rows, row{
			&Ref{Kind: kindOrder, ID: o.OrderID, Label: o.Label},
			[]string{o.Label, o.DistributorName, o.Sku, o.Status,
				strconv.Itoa(int(o.QuantityOrdered)), strconv.Itoa(int(o.QuantityReceived)), shortDatePtr(o.PlacedAt)},
		})
	}
	for _, b := range u.Builds {
		status := b.Status
		if b.AsSubstitute {
			status += " (as substitute)"
		}
		byKey["builds"].rows = append(byKey["builds"].rows, row{
			&Ref{Kind: kindBuild, ID: b.BuildID, Label: b.ProjectName + " " + b.RevisionLabel},
			[]string{b.ProjectName, b.RevisionLabel, strconv.Itoa(int(b.Boards)), status,
				strconv.Itoa(int(b.QuantityNeeded)), strconv.Itoa(int(b.QuantityReserved)), strconv.Itoa(int(b.QuantityConsumed))},
		})
	}
	for _, c := range u.Checkouts {
		byKey["checkouts"].rows = append(byKey["checkouts"].rows, row{
			&Ref{Kind: kindCheckout, ID: c.CheckoutID, Label: c.PerformedAt},
			[]string{shortDate(c.PerformedAt), c.PerformedByDisplayName, strconv.Itoa(int(c.Quantity)), str(c.Reason)},
		})
	}
	for _, c := range u.Cart {
		listing := "no listing yet"
		if c.DistributorName != nil {
			listing = *c.DistributorName + ":" + strOr(c.Sku, dash)
		}
		// A cart row is not addressable here: `pt cart show` numbers the cart.
		byKey["cart"].rows = append(byKey["cart"].rows, row{nil,
			[]string{strconv.Itoa(int(c.Quantity)), strings.ReplaceAll(c.Source, "_", " "), listing}})
	}
	for _, l := range u.Lists {
		owner := l.OwnerName
		if l.IsOwner {
			owner = "you"
		}
		shared := "no"
		switch {
		case l.Archived:
			shared = "archived"
		case l.Shared:
			shared = "yes"
		}
		checked := ""
		if l.Checked {
			checked = "✓"
		}
		byKey["lists"].rows = append(byKey["lists"].rows, row{
			&Ref{Kind: kindList, ID: l.CollectionID, Label: l.Name},
			[]string{l.Name, owner, num(l.Quantity), checked, shared},
		})
	}

	var refs []Ref
	for _, g := range groups {
		if !want[g.key] {
			continue
		}
		for _, r := range g.rows {
			if r.ref != nil {
				refs = append(refs, *r.ref)
			}
		}
	}
	ap.saveResults(teamID, kindMixed, refs)

	if ap.format == FormatJSON {
		return writeJSON(ap.out, u)
	}

	printPartHeading(detail)
	n, printed := 0, 0
	for _, g := range groups {
		if !want[g.key] || len(g.rows) == 0 {
			continue
		}
		printed++
		writeSection(ap.out, g.title)
		rows := make([][]string, len(g.rows))
		for i, r := range g.rows {
			if r.ref != nil {
				n++
				rows[i] = numberedRow(n, r.cells)
			} else {
				rows[i] = append([]string{""}, r.cells...)
			}
		}
		writeTable(ap.out, append([]string{"#"}, g.header...), rows)
	}
	if printed == 0 {
		team := ap.teamName
		if team == "" {
			team = "this team"
		}
		fmt.Fprintf(ap.out, "Not used anywhere in %s.\n", team)
	}
	if hidden > 0 && want["projects"] {
		fmt.Fprintf(ap.out, "\n%d BOM row%s on superseded revisions not shown — --all-revisions includes them.\n",
			hidden, plural(hidden))
	}
	return nil
}

func init() {
	f := usedByCmd.Flags()
	f.BoolVar(&usedByF.allRevisions, "all-revisions", false, "include BOM rows on superseded revisions")
	f.StringSliceVar(&usedByF.sections, "section", nil, "sections to print: "+strings.Join(usageSections, ", "))
}
