package cli

import (
	"context"
	"strings"

	"github.com/spf13/cobra"
)

var projectWriteF struct {
	name   string
	desc   string
	status string
	source string
}

// projectStatuses is the project_status enum.
var projectStatuses = []string{"active", "archived", "completed"}

var projectsNewCmd = &cobra.Command{
	Use:   "new <name>",
	Short: "Create a project",
	Long: `Create a project. Import its BOM next with ` + "`pt bom import`" + `.

  pt projects new "Power Supply v3" --desc "48V → 12V buck"`,
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runProjectsNew(cmd.Context(), args[0])
	},
}

var projectsSetCmd = &cobra.Command{
	Use:   "set <project>",
	Short: "Rename a project, or change its description or status",
	Long: `Change a project's name, description, source URL or status. Only the flags
you pass are changed; an empty --desc clears the description.

  pt projects set @1 --name "Power Supply v3.1"
  pt projects set "Power Supply v3" --status completed`,
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runProjectsSet(cmd, args[0])
	},
}

var projectsArchiveCmd = &cobra.Command{
	Use:   "archive <project>",
	Short: "Archive a project (set --status active to undo)",
	Args:  usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return patchProject(cmd.Context(), args[0], map[string]any{"status": "archived"})
	},
}

func runProjectsNew(ctx context.Context, name string) error {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	body := map[string]any{"name": strings.TrimSpace(name)}
	if projectWriteF.desc != "" {
		body["description"] = projectWriteF.desc
	}
	if projectWriteF.source != "" {
		body["source_url"] = projectWriteF.source
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := client.Post(ctx, teamAPI(teamID)+"/projects", body, &created); err != nil {
		return err
	}
	ap.remember(teamID, Ref{Kind: kindProject, ID: created.ID, Label: name})
	note("created project %s (%s)", name, shortID(created.ID))
	return runProjectsShow(ctx, created.ID)
}

func runProjectsSet(cmd *cobra.Command, ref string) error {
	body := map[string]any{}
	f := cmd.Flags()
	if f.Changed("name") {
		if strings.TrimSpace(projectWriteF.name) == "" {
			return exitErrf(ExitUsage, "--name cannot be empty")
		}
		body["name"] = strings.TrimSpace(projectWriteF.name)
	}
	if f.Changed("desc") {
		if projectWriteF.desc == "" {
			body["description"] = nil
		} else {
			body["description"] = projectWriteF.desc
		}
	}
	if f.Changed("source-url") {
		if projectWriteF.source == "" {
			body["source_url"] = nil
		} else {
			body["source_url"] = projectWriteF.source
		}
	}
	if f.Changed("status") {
		s := strings.ToLower(strings.TrimSpace(projectWriteF.status))
		valid := false
		for _, v := range projectStatuses {
			valid = valid || v == s
		}
		if !valid {
			return exitErrf(ExitUsage, "unknown project status %q — one of: %s", projectWriteF.status,
				strings.Join(projectStatuses, ", "))
		}
		body["status"] = s
	}
	if len(body) == 0 {
		return exitErrf(ExitUsage, "nothing to change — pass --name, --desc, --source-url or --status")
	}
	return patchProject(cmd.Context(), ref, body)
}

func patchProject(ctx context.Context, ref string, body map[string]any) error {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	p, err := ap.resolveProjectRef(ctx, teamID, ref)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	if err := client.Patch(ctx, teamAPI(teamID)+"/projects/"+p.ID, body, nil); err != nil {
		return err
	}
	return runProjectsShow(ctx, p.ID)
}

func init() {
	nf := projectsNewCmd.Flags()
	nf.StringVar(&projectWriteF.desc, "desc", "", "description")
	nf.StringVar(&projectWriteF.source, "source-url", "", "where the design lives (repository, EDA project)")

	sf := projectsSetCmd.Flags()
	sf.StringVar(&projectWriteF.name, "name", "", "new name")
	sf.StringVar(&projectWriteF.desc, "desc", "", "new description (empty clears it)")
	sf.StringVar(&projectWriteF.source, "source-url", "", "new source URL (empty clears it)")
	sf.StringVar(&projectWriteF.status, "status", "", "active, archived or completed")

	projectsCmd.AddCommand(projectsNewCmd, projectsSetCmd, projectsArchiveCmd)
}
