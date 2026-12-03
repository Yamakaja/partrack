package cli

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

var findF struct{ limit int }

var findCmd = &cobra.Command{
	Use:   "find <text>",
	Short: "Search everything at once: parts, projects, revisions, orders, builds, locations",
	Long: `One search across the team: parts, projects, BOM revisions, orders, builds
and storage locations, grouped by kind. Rows are numbered across the groups, and
@N addresses each as its own kind — ` + "`pt show @1`" + ` on a part, ` + "`pt orders show @4`" + ` on
an order. A revision row addresses its project.

  pt find lm358
  pt find "power supply" --limit 10`,
	Args: usageArgs(cobra.MinimumNArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runFind(cmd.Context(), strings.Join(args, " "))
	},
}

type findResults struct {
	Parts []struct {
		ID           string  `json:"id"`
		Mpn          *string `json:"mpn"`
		Manufacturer *string `json:"manufacturer"`
		Description  *string `json:"description"`
	} `json:"parts"`
	Projects []struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Status string `json:"status"`
	} `json:"projects"`
	Revisions []struct {
		ID          string `json:"id"`
		Label       string `json:"label"`
		ProjectID   string `json:"project_id"`
		ProjectName string `json:"project_name"`
	} `json:"revisions"`
	Orders []struct {
		ID                string  `json:"id"`
		Status            string  `json:"status"`
		ExternalReference *string `json:"external_reference"`
		DistributorName   string  `json:"distributor_name"`
	} `json:"orders"`
	Builds []struct {
		ID            string `json:"id"`
		Status        string `json:"status"`
		Quantity      int32  `json:"quantity"`
		ProjectName   string `json:"project_name"`
		RevisionLabel string `json:"revision_label"`
	} `json:"builds"`
	StorageLocations []struct {
		ID           string  `json:"id"`
		Label        string  `json:"label"`
		AncestorPath *string `json:"ancestor_path"`
	} `json:"storage_locations"`
}

func runFind(ctx context.Context, text string) error {
	if len([]rune(strings.TrimSpace(text))) < 2 {
		return exitErrf(ExitUsage, "search for at least two characters")
	}
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	q := url.Values{"q": {text}}
	if findF.limit > 0 {
		q.Set("limit", strconv.Itoa(findF.limit))
	}
	var res findResults
	if err := client.Get(ctx, teamAPI(teamID)+"/search", q, &res); err != nil {
		return err
	}

	type row struct {
		ref   Ref
		cells []string
	}
	type group struct {
		title string
		rows  []row
	}
	groups := []group{{title: "PARTS"}, {title: "PROJECTS"}, {title: "REVISIONS"}, {title: "ORDERS"},
		{title: "BUILDS"}, {title: "LOCATIONS"}}
	for _, p := range res.Parts {
		groups[0].rows = append(groups[0].rows, row{identOf(p.ID, p.Mpn, p.Manufacturer),
			[]string{shortID(p.ID), str(p.Mpn), str(p.Manufacturer), truncate(str(p.Description), 40)}})
	}
	for _, p := range res.Projects {
		groups[1].rows = append(groups[1].rows, row{Ref{Kind: kindProject, ID: p.ID, Label: p.Name},
			[]string{shortID(p.ID), p.Name, p.Status}})
	}
	for _, r := range res.Revisions {
		groups[2].rows = append(groups[2].rows, row{Ref{Kind: kindProject, ID: r.ProjectID, Label: r.ProjectName},
			[]string{shortID(r.ID), r.ProjectName, r.Label}})
	}
	for _, o := range res.Orders {
		groups[3].rows = append(groups[3].rows, row{Ref{Kind: kindOrder, ID: o.ID, Label: strOr(o.ExternalReference, o.DistributorName)},
			[]string{shortID(o.ID), o.DistributorName, o.Status, str(o.ExternalReference)}})
	}
	for _, b := range res.Builds {
		groups[4].rows = append(groups[4].rows, row{Ref{Kind: kindBuild, ID: b.ID, Label: b.ProjectName + " " + b.RevisionLabel},
			[]string{shortID(b.ID), b.ProjectName, b.RevisionLabel, fmt.Sprintf("×%d", b.Quantity), b.Status}})
	}
	for _, l := range res.StorageLocations {
		path := l.Label
		if l.AncestorPath != nil && *l.AncestorPath != "" {
			path = *l.AncestorPath + " / " + l.Label
		}
		groups[5].rows = append(groups[5].rows, row{Ref{Kind: kindLocation, ID: l.ID, Label: l.Label},
			[]string{shortID(l.ID), path}})
	}

	var refs []Ref
	for _, g := range groups {
		for _, r := range g.rows {
			refs = append(refs, r.ref)
		}
	}
	ap.saveResults(teamID, kindMixed, refs)

	if ap.format == FormatJSON {
		items := make([]map[string]any, len(refs))
		for i, r := range refs {
			items[i] = map[string]any{"n": i + 1, "kind": r.Kind, "id": r.ID, "label": r.Label}
		}
		return writeJSON(ap.out, map[string]any{"query": text, "items": items, "groups": res})
	}
	if len(refs) == 0 {
		fmt.Fprintf(ap.out, "Nothing matches %q.\n", text)
		return nil
	}
	n := 0
	for _, g := range groups {
		if len(g.rows) == 0 {
			continue
		}
		writeSection(ap.out, g.title)
		rows := make([][]string, len(g.rows))
		for i, r := range g.rows {
			n++
			rows[i] = numberedRow(n, r.cells)
		}
		// Headerless: the section title names the kind, and the columns differ.
		writeTable(ap.out, nil, rows)
	}
	return nil
}

func init() {
	findCmd.Flags().IntVar(&findF.limit, "limit", 0, "results per kind, 1–50 (default: 5 parts, 3 of everything else)")
}
