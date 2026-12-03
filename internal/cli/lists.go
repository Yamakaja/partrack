package cli

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/spf13/cobra"
)

// Lists (the API's "collections"): a user's working sets of parts — a pick
// list, a restock list, parts set aside for a bench session. A list is private
// to its owner until shared with the team; on a shared list every member may
// edit and tick rows, but only the owner may rename, share, archive or delete it.

// listHead is what every list representation carries.
type listHead struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Archived  bool   `json:"archived"`
	Shared    bool   `json:"shared"`
	OwnerID   string `json:"owner_id"`
	OwnerName string `json:"owner_name"`
	IsOwner   bool   `json:"is_owner"`
	CanManage bool   `json:"can_manage"`
	Pinned    bool   `json:"pinned"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// listSummary is one row of GET /collections.
type listSummary struct {
	listHead
	ItemCount         int32 `json:"item_count"`
	TotalQuantity     int64 `json:"total_quantity"`
	UnquantifiedCount int32 `json:"unquantified_count"`
	CheckedCount      int32 `json:"checked_count"`
}

// listItem is one row of a list.
type listItem struct {
	ID              string  `json:"id"`
	PartID          string  `json:"part_id"`
	Quantity        *int32  `json:"quantity"`
	Note            *string `json:"note"`
	CheckedAt       *string `json:"checked_at"`
	CheckedBy       *string `json:"checked_by"`
	CheckedByName   *string `json:"checked_by_name"`
	Mpn             *string `json:"mpn"`
	Manufacturer    *string `json:"manufacturer"`
	Description     string  `json:"description"`
	LifecycleStatus string  `json:"lifecycle_status"`
	AvailableQty    *int32  `json:"available_qty"`
}

// listDetail is GET /collections/{id}.
type listDetail struct {
	listHead
	Items []listItem `json:"items"`
}

var listsF struct {
	archived   bool
	shared     bool
	note       string
	fromSearch bool
	all        bool
	none       bool
	invert     bool
	yes        bool
}

// listsSearchF holds the parts-search filters `pt lists add --from-search`
// takes — the same flags as `pt parts`, read the same way.
var listsSearchF searchOptions

var listsCmd = &cobra.Command{
	Use:   "lists",
	Short: "Your lists of parts, and the ones teammates share",
	Long: `Lists are working sets of parts — a pick list, a restock list, what is on the
bench. A list is yours alone until you share it with the team; on a shared list
anyone may add, remove and tick rows, but only you may rename, share, archive or
delete it.

With no subcommand, prints your lists and the team's shared ones, numbered so
the next command can address them as @1, @2, ….

  pt lists
  pt lists new "Bench restock" --shared
  pt lists add "Bench restock" LM358DR 10 --note "drawer B is empty"
  pt lists add "Bench restock" --from-search 10k 0402 --in-stock
  pt lists show "Bench restock"
  pt lists check "Bench restock" @2 @3
  pt lists archive "Bench restock"`,
	Args: usageArgs(cobra.NoArgs),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runListsIndex(cmd.Context())
	},
}

var listsShowCmd = &cobra.Command{
	Use:   "show <list>",
	Short: "Show a list's rows: quantity, note, checked and by whom",
	Long: `Print a list and its rows. Rows are parts, so @N addresses the part
(` + "`pt show @2`" + `) and, for the list commands that take rows, the row itself
(` + "`pt lists check <list> @2`" + `). Name the list by its name there — @N now means a row.

  pt lists show "Bench restock"
  pt lists show @1 --format json`,
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runListsShowRef(cmd.Context(), args[0])
	},
}

var listsNewCmd = &cobra.Command{
	Use:   "new <name> [--shared]",
	Short: "Create a list (private unless --shared)",
	Args:  usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runListsNew(cmd.Context(), args[0])
	},
}

var listsRenameCmd = &cobra.Command{
	Use:   "rename <list> <name>",
	Short: "Rename a list (owner only)",
	Args:  usageArgs(cobra.ExactArgs(2)),
	RunE: func(cmd *cobra.Command, args []string) error {
		name := strings.TrimSpace(args[1])
		if name == "" {
			return exitErrf(ExitUsage, "the new name cannot be empty")
		}
		return patchList(cmd.Context(), args[0], "rename", map[string]any{"name": name})
	},
}

var listsShareCmd = &cobra.Command{
	Use:   "share <list>",
	Short: "Share a list with the team (owner only)",
	Args:  usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return patchList(cmd.Context(), args[0], "share", map[string]any{"shared": true})
	},
}

var listsUnshareCmd = &cobra.Command{
	Use:   "unshare <list>",
	Short: "Make a shared list private again (owner only)",
	Args:  usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return patchList(cmd.Context(), args[0], "unshare", map[string]any{"shared": false})
	},
}

var listsPinCmd = &cobra.Command{
	Use:   "pin <list>",
	Short: "Pin a list to the top of your lists (just for you)",
	Args:  usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return pinList(cmd.Context(), args[0], true)
	},
}

var listsUnpinCmd = &cobra.Command{
	Use:   "unpin <list>",
	Short: "Unpin a list",
	Args:  usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return pinList(cmd.Context(), args[0], false)
	},
}

var listsArchiveCmd = &cobra.Command{
	Use:   "archive <list>",
	Short: "Archive a list — it leaves `pt lists` and stops being shared (owner only)",
	Args:  usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return patchList(cmd.Context(), args[0], "archive", map[string]any{"archived": true})
	},
}

var listsUnarchiveCmd = &cobra.Command{
	Use:   "unarchive <list>",
	Short: "Restore an archived list; it stays private until shared again (owner only)",
	Args:  usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return patchList(cmd.Context(), args[0], "unarchive", map[string]any{"archived": false})
	},
}

var listsRmCmd = &cobra.Command{
	Use:   "rm <list> --yes",
	Short: "Delete a list for good (owner only; `archive` is the undoable way)",
	Args:  usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runListsRm(cmd.Context(), args[0])
	},
}

var listsAddCmd = &cobra.Command{
	Use:   "add <list> <part> [qty] [--note …] | add <list> --from-search [text…] [filters]",
	Short: "Add a part to a list, or every part a search matches",
	Long: `Add one part, with an optional quantity and note. Adding a part already on the
list adds the quantity to the row's.

--from-search adds every part a ` + "`pt parts`" + ` search matches — the same words and
the same filters (-c, --param, --package, --stock, --in-stock, --lifecycle,
--scope, --location, --mpn, --literal), across every page, without quantities.

  pt lists add "Bench restock" LM358DR 10
  pt lists add @1 RC0402FR-0710KL --note "for the rework"
  pt lists add "Bench restock" --from-search 10k 0402 --in-stock
  pt lists add "Bench restock" --from-search -c Capacitors --stock low`,
	Args: usageArgs(cobra.MinimumNArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runListsAdd(cmd, args)
	},
}

var listsRemoveCmd = &cobra.Command{
	Use:   "remove <list> <part>… --yes",
	Short: "Remove parts from a list",
	Args:  usageArgs(cobra.MinimumNArgs(2)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runListsRemove(cmd.Context(), args[0], args[1:])
	},
}

var listsCheckCmd = &cobra.Command{
	Use:   "check <list> <part>… | check <list> --all|--none|--invert --yes",
	Short: "Tick rows off a list, or sweep the whole list",
	Long: `Tick rows off a list. Ticks are stored, so a teammate — or the phone's Pick
mode — sees them, with who ticked each row. A row ticked again keeps its
original tick.

--all, --none and --invert rewrite every row's tick. On a shared list that
includes a teammate's ticks, so there they need --yes.

  pt lists check "Bench restock" LM358DR @3
  pt lists check "Bench restock" --none --yes     # start a fresh pick`,
	Args: usageArgs(cobra.MinimumNArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runListsCheck(cmd.Context(), args[0], args[1:], true)
	},
}

var listsUncheckCmd = &cobra.Command{
	Use:   "uncheck <list> <part>…",
	Short: "Clear the tick on rows of a list",
	Args:  usageArgs(cobra.MinimumNArgs(2)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runListsCheck(cmd.Context(), args[0], args[1:], false)
	},
}

func listsPath(teamID string) string { return teamAPI(teamID) + "/collections" }

// fetchLists reads the caller's lists and the team's shared ones.
func fetchLists(ctx context.Context, client *Client, teamID string, archived bool) ([]listSummary, error) {
	path := listsPath(teamID)
	if archived {
		path += "?archived=true"
	}
	var resp struct {
		Collections []listSummary `json:"collections"`
	}
	if err := client.Get(ctx, path, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Collections, nil
}

func fetchList(ctx context.Context, client *Client, teamID, id string) (*listDetail, error) {
	var d listDetail
	if err := client.Get(ctx, listsPath(teamID)+"/"+id, nil, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

func listRef(l listHead) Ref { return Ref{Kind: kindList, ID: l.ID, Label: l.Name} }

// resolveListRef turns @N (from `pt lists` or `pt used-by`), an id or id prefix,
// or a name into a list the caller can see. Archived lists are included, so
// `pt lists unarchive` can name one.
func (a *app) resolveListRef(ctx context.Context, teamID, ref string) (*listSummary, error) {
	client, err := a.requireAuthedClient()
	if err != nil {
		return nil, err
	}
	lists, err := fetchLists(ctx, client, teamID, true)
	if err != nil {
		return nil, err
	}
	id, err := a.resolveRef(ctx, kindList, ref, func(_ context.Context, ref string) (string, error) {
		l, err := pickOne(ref, kindList, lists,
			func(l listSummary) matchRank {
				if strings.EqualFold(l.ID, ref) {
					return matchExact
				}
				return rankText(l.Name, ref)
			},
			func(l listSummary) string {
				return fmt.Sprintf("%-8s %-30s %s", shortID(l.ID), l.Name, listOwnerLabel(l.listHead))
			})
		if err != nil {
			return "", err
		}
		return l.ID, nil
	})
	if err != nil {
		return nil, err
	}
	for i := range lists {
		if strings.EqualFold(lists[i].ID, id) {
			a.remember(teamID, listRef(lists[i].listHead))
			return &lists[i], nil
		}
	}
	return nil, exitErrf(ExitNotFound, "no list with id %s that you can see — `pt lists` shows yours and the team's shared ones", shortID(id))
}

// listOwnerLabel names whose list it is, and who sees it.
func listOwnerLabel(l listHead) string {
	owner := l.OwnerName
	if l.IsOwner {
		owner = "you"
	}
	switch {
	case l.Archived:
		return owner + ", archived"
	case l.Shared:
		return owner + ", shared with the team"
	default:
		return owner + ", private"
	}
}

// requireListOwner refuses an owner verb on someone else's list before the
// server does, naming the owner — the server's 403 says only that it is not
// yours.
func requireListOwner(l listHead, verb string) error {
	if l.CanManage {
		return nil
	}
	return exitErrf(ExitAuth, "only %s can %s %q — it is their list, shared with the team", l.OwnerName, verb, l.Name)
}

// --- Reading ---------------------------------------------------------------------

func runListsIndex(ctx context.Context) error {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	lists, err := fetchLists(ctx, client, teamID, listsF.archived)
	if err != nil {
		return err
	}
	var mine, shared []listSummary
	for _, l := range lists {
		if l.IsOwner {
			mine = append(mine, l)
		} else {
			shared = append(shared, l)
		}
	}
	ordered := append(append([]listSummary{}, mine...), shared...)
	refs := make([]Ref, len(ordered))
	for i, l := range ordered {
		refs[i] = listRef(l.listHead)
	}
	ap.saveResults(teamID, kindList, refs)

	if ap.format == FormatJSON {
		return writeJSON(ap.out, map[string]any{"total": len(ordered), "items": ordered})
	}
	if len(ordered) == 0 {
		fmt.Fprintln(ap.out, "No lists yet — `pt lists new <name>` makes one.")
		return nil
	}
	n := 0
	name := func(l listSummary) string {
		s := l.Name
		if l.Pinned {
			s = "★ " + s
		}
		if l.Archived {
			s += " (archived)"
		}
		return s
	}
	checked := func(l listSummary) string {
		if l.CheckedCount == 0 {
			return dash
		}
		return fmt.Sprintf("%d/%d", l.CheckedCount, l.ItemCount)
	}
	if len(mine) > 0 {
		writeSection(ap.out, "MY LISTS")
		rows := make([][]string, len(mine))
		for i, l := range mine {
			n++
			sharedCol := "no"
			if l.Shared {
				sharedCol = "yes"
			}
			rows[i] = numberedRow(n, []string{name(l), fmt.Sprint(l.ItemCount), checked(l), sharedCol, shortDate(l.UpdatedAt)})
		}
		writeTable(ap.out, []string{"#", "NAME", "ITEMS", "CHECKED", "SHARED", "UPDATED"}, rows)
	}
	if len(shared) > 0 {
		writeSection(ap.out, "SHARED WITH THE TEAM")
		rows := make([][]string, len(shared))
		for i, l := range shared {
			n++
			rows[i] = numberedRow(n, []string{name(l), l.OwnerName, fmt.Sprint(l.ItemCount), checked(l), shortDate(l.UpdatedAt)})
		}
		writeTable(ap.out, []string{"#", "NAME", "OWNER", "ITEMS", "CHECKED", "UPDATED"}, rows)
	}
	return nil
}

func runListsShowRef(ctx context.Context, ref string) error {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	l, err := ap.resolveListRef(ctx, teamID, ref)
	if err != nil {
		return err
	}
	return showList(ctx, teamID, l.ID)
}

// showList prints a list and makes its rows the @N set — parts for `pt show`,
// rows for the list commands.
func showList(ctx context.Context, teamID, id string) error {
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	d, err := fetchList(ctx, client, teamID, id)
	if err != nil {
		return err
	}
	if d.Items == nil {
		d.Items = []listItem{}
	}
	refs := make([]Ref, len(d.Items))
	for i, it := range d.Items {
		r := identOf(it.PartID, it.Mpn, it.Manufacturer)
		r.Row = it.ID
		refs[i] = r
	}
	ap.saveRows(teamID, kindPart, rowListItem, nil, refs)
	ap.remember(teamID, listRef(d.listHead))

	if ap.format == FormatJSON {
		return writeJSON(ap.out, d)
	}
	checked := 0
	for _, it := range d.Items {
		if it.CheckedAt != nil {
			checked++
		}
	}
	writeKV(ap.out, [][2]string{
		{"List", d.Name},
		{"Owner", listOwnerLabel(d.listHead)},
		{"Rows", fmt.Sprintf("%d, %d checked", len(d.Items), checked)},
		{"Id", d.ID},
	})
	if len(d.Items) == 0 {
		fmt.Fprintln(ap.out, "\nNo parts on this list — `pt lists add` puts some on.")
		return nil
	}
	fmt.Fprintln(ap.out)
	rows := make([][]string, len(d.Items))
	for i, it := range d.Items {
		tick, by := "", dash
		if it.CheckedAt != nil {
			tick = "✓"
			by = strOr(it.CheckedByName, "someone")
		}
		desc := it.Description
		if desc == "" {
			desc = dash
		}
		rows[i] = numberedRow(i+1, []string{tick, str(it.Mpn), str(it.Manufacturer), truncate(desc, 36),
			num(it.Quantity), num(it.AvailableQty), truncate(str(it.Note), 30), by})
	}
	writeTable(ap.out, []string{"#", "✓", "MPN", "MFR", "DESCRIPTION", "QTY", "FREE", "NOTE", "CHECKED BY"}, rows)
	return nil
}

// --- Writing the list itself -------------------------------------------------------

func runListsNew(ctx context.Context, name string) error {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	var created listHead
	body := map[string]any{"name": strings.TrimSpace(name), "shared": listsF.shared}
	if err := client.Post(ctx, listsPath(teamID), body, &created); err != nil {
		return err
	}
	ap.remember(teamID, listRef(created))
	note("created list %s (%s)", created.Name, shortID(created.ID))
	return showList(ctx, teamID, created.ID)
}

func patchList(ctx context.Context, ref, verb string, body map[string]any) error {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	l, err := ap.resolveListRef(ctx, teamID, ref)
	if err != nil {
		return err
	}
	if err := requireListOwner(l.listHead, verb); err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	if err := client.Patch(ctx, listsPath(teamID)+"/"+l.ID, body, nil); err != nil {
		if _, code := apiErrorCode(err, http.StatusConflict); code == "COLLECTION_ARCHIVED" {
			return exitErrf(ExitFailure, "%q is archived, and an archived list is always private — `pt lists unarchive` it first", l.Name)
		}
		return err
	}
	if verb == "archive" {
		note("archived %s — it no longer shows in `pt lists` (see --archived) and is private again", l.Name)
	}
	return showList(ctx, teamID, l.ID)
}

// pinList pins or unpins a list for the caller. Pins are per user, so any list
// you can see (yours or a shared one) can be pinned — no owner check.
func pinList(ctx context.Context, ref string, pin bool) error {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	l, err := ap.resolveListRef(ctx, teamID, ref)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	path := listsPath(teamID) + "/" + l.ID + "/pin"
	if pin {
		err = client.Put(ctx, path, nil, nil)
	} else {
		err = client.Delete(ctx, path)
	}
	if err != nil {
		return err
	}
	if ap.format == FormatJSON {
		return writeJSON(ap.out, map[string]any{"id": l.ID, "name": l.Name, "pinned": pin})
	}
	if pin {
		fmt.Fprintf(ap.out, "Pinned %s — it now leads `pt lists`.\n", l.Name)
	} else {
		fmt.Fprintf(ap.out, "Unpinned %s.\n", l.Name)
	}
	return nil
}

func runListsRm(ctx context.Context, ref string) error {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	l, err := ap.resolveListRef(ctx, teamID, ref)
	if err != nil {
		return err
	}
	if err := requireListOwner(l.listHead, "delete"); err != nil {
		return err
	}
	if err := confirmed(listsF.yes, fmt.Sprintf("delete the list %q and its %d row%s for good (`pt lists archive` keeps it)",
		l.Name, l.ItemCount, plural(int(l.ItemCount)))); err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	if err := client.Delete(ctx, listsPath(teamID)+"/"+l.ID); err != nil {
		return err
	}
	note("deleted list %s", l.Name)
	if ap.format == FormatJSON {
		return writeJSON(ap.out, map[string]any{"deleted": l.ID, "name": l.Name})
	}
	return nil
}

// --- Writing rows ------------------------------------------------------------------

func runListsAdd(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	if listsF.fromSearch {
		return runListsAddFromSearch(cmd, args[0], strings.Join(args[1:], " "))
	}
	if filterFlagsChanged(cmd) {
		return exitErrf(ExitUsage, "search filters go with --from-search")
	}
	if len(args) < 2 || len(args) > 3 {
		return exitErrf(ExitUsage, "expected <list> <part> [qty], or <list> --from-search [text…]")
	}
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	l, err := ap.resolveListRef(ctx, teamID, args[0])
	if err != nil {
		return err
	}
	partID, err := ap.resolvePart(ctx, args[1])
	if err != nil {
		return err
	}
	body := map[string]any{"part_id": partID}
	if len(args) == 3 {
		qty, err := parsePositive("quantity", args[2])
		if err != nil {
			return err
		}
		body["quantity"] = qty
	}
	if cmd.Flags().Changed("note") {
		body["note"] = listsF.note
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	if err := client.Post(ctx, listsPath(teamID)+"/"+l.ID+"/items", body, nil); err != nil {
		return err
	}
	return showList(ctx, teamID, l.ID)
}

// filterFlagsChanged reports whether any parts-search filter was given.
func filterFlagsChanged(cmd *cobra.Command) bool {
	for _, name := range []string{"mpn", "category", "package", "param", "param-tolerance", "stock",
		"lifecycle", "scope", "location", "in-stock", "literal"} {
		if cmd.Flags().Changed(name) {
			return true
		}
	}
	return false
}

func runListsAddFromSearch(cmd *cobra.Command, listRefArg, text string) error {
	ctx := cmd.Context()
	if strings.TrimSpace(text) == "" && !filterFlagsChanged(cmd) {
		return exitErrf(ExitUsage, "--from-search needs search words or a filter — it would otherwise add the whole catalog")
	}
	if cmd.Flags().Changed("note") {
		return exitErrf(ExitUsage, "--note applies to one part; a search adds bare rows")
	}
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	l, err := ap.resolveListRef(ctx, teamID, listRefArg)
	if err != nil {
		return err
	}
	pq, err := listsSearchF.buildQuery(ctx, teamID, text)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	var res struct {
		Added   int `json:"added"`
		Matched int `json:"matched"`
	}
	path := listsPath(teamID) + "/" + l.ID + "/items/from-search?" + pq.q.Encode()
	if err := client.Post(ctx, path, nil, &res); err != nil {
		if apiErr, code := apiErrorCode(err, http.StatusBadRequest); code == "TOO_MANY_PARTS" {
			return exitErrf(ExitFailure, "%s — narrow the search", apiErr.Message)
		}
		return err
	}
	if res.Matched == 0 {
		note("nothing matched the search, so nothing was added")
	} else {
		note("added the %d part%s the search matched to %s", res.Matched, plural(res.Matched), l.Name)
	}
	return showList(ctx, teamID, l.ID)
}

// resolveListItems turns part references into rows of the list: @N from the
// last `pt lists show` names a row, anything else names a part on the list.
func resolveListItems(ctx context.Context, d *listDetail, refs []string) ([]listItem, error) {
	var out []listItem
	for _, ref := range refs {
		var itemID, partID string
		if strings.HasPrefix(ref, "@") {
			if s := ap.loadState(); s.RowKind == rowListItem {
				row, _, err := ap.resolveRow(ref, rowListItem, "pt lists show <list>")
				if err != nil {
					return nil, err
				}
				itemID = row.Row
			}
		}
		if itemID == "" {
			var err error
			if partID, err = ap.resolvePart(ctx, ref); err != nil {
				return nil, err
			}
		}
		found := false
		for _, it := range d.Items {
			if (itemID != "" && it.ID == itemID) || (partID != "" && it.PartID == partID) {
				out = append(out, it)
				found = true
				break
			}
		}
		if !found {
			if itemID != "" {
				return nil, exitErrf(ExitNotFound, "%s is a row of another list, not %q — run `pt lists show %s` first", ref, d.Name, d.Name)
			}
			return nil, exitErrf(ExitNotFound, "%s is not on %q — `pt lists show %s` lists its rows", ref, d.Name, d.Name)
		}
	}
	return out, nil
}

func itemNames(items []listItem) string {
	names := make([]string, len(items))
	for i, it := range items {
		names[i] = strOr(it.Mpn, strOr(&it.Description, shortID(it.PartID)))
	}
	return strings.Join(names, ", ")
}

func itemIDs(items []listItem) []string {
	ids := make([]string, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	return ids
}

// loadListForRows resolves the list and reads its rows, for the row commands.
func loadListForRows(ctx context.Context, ref string) (string, *Client, *listDetail, error) {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return "", nil, nil, err
	}
	l, err := ap.resolveListRef(ctx, teamID, ref)
	if err != nil {
		return "", nil, nil, err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return "", nil, nil, err
	}
	d, err := fetchList(ctx, client, teamID, l.ID)
	if err != nil {
		return "", nil, nil, err
	}
	return teamID, client, d, nil
}

func runListsRemove(ctx context.Context, ref string, partRefs []string) error {
	teamID, client, d, err := loadListForRows(ctx, ref)
	if err != nil {
		return err
	}
	items, err := resolveListItems(ctx, d, partRefs)
	if err != nil {
		return err
	}
	if err := confirmed(listsF.yes, fmt.Sprintf("remove %s from %q", itemNames(items), d.Name)); err != nil {
		return err
	}
	if err := client.DeleteJSON(ctx, listsPath(teamID)+"/"+d.ID+"/items",
		map[string]any{"item_ids": itemIDs(items)}, nil); err != nil {
		return err
	}
	return showList(ctx, teamID, d.ID)
}

func runListsCheck(ctx context.Context, ref string, partRefs []string, check bool) error {
	sweeps := 0
	op := ""
	for flag, name := range map[*bool]string{&listsF.all: "all", &listsF.none: "none", &listsF.invert: "invert"} {
		if *flag {
			sweeps++
			op = name
		}
	}
	switch {
	case sweeps > 1:
		return exitErrf(ExitUsage, "--all, --none and --invert are alternatives — give one")
	case sweeps == 1 && len(partRefs) > 0:
		return exitErrf(ExitUsage, "--%s sweeps the whole list — give it without parts", op)
	case sweeps == 0 && len(partRefs) == 0:
		return exitErrf(ExitUsage, "name the parts to check, or sweep the list with --all, --none or --invert")
	}

	teamID, client, d, err := loadListForRows(ctx, ref)
	if err != nil {
		return err
	}
	body := map[string]any{}
	if sweeps == 1 {
		what := map[string]string{
			"all":    "tick every row of %q",
			"none":   "clear every tick on %q",
			"invert": "flip every tick on %q",
		}[op]
		// Sweeping your own private list touches nobody else's work; on a
		// shared list it rewrites teammates' ticks too, so it needs --yes.
		if d.Shared {
			what = fmt.Sprintf(what, d.Name) + ", a teammate's ticks included"
			if err := confirmed(listsF.yes, what); err != nil {
				return err
			}
		}
		body["op"] = op
	} else {
		items, err := resolveListItems(ctx, d, partRefs)
		if err != nil {
			return err
		}
		body["op"] = "set"
		body["item_ids"] = itemIDs(items)
		body["checked"] = check
	}
	if err := client.Post(ctx, listsPath(teamID)+"/"+d.ID+"/items/checked", body, nil); err != nil {
		return err
	}
	return showList(ctx, teamID, d.ID)
}

func init() {
	listsCmd.Flags().BoolVar(&listsF.archived, "archived", false, "include archived lists")
	listsNewCmd.Flags().BoolVar(&listsF.shared, "shared", false, "share the new list with the team at once")

	af := listsAddCmd.Flags()
	af.StringVar(&listsF.note, "note", "", "a note on the row")
	af.BoolVar(&listsF.fromSearch, "from-search", false, "add every part a `pt parts` search matches (words and filters follow)")
	addPartFilterFlags(af, &listsSearchF)

	cf := listsCheckCmd.Flags()
	cf.BoolVar(&listsF.all, "all", false, "tick every row (needs --yes on a shared list)")
	cf.BoolVar(&listsF.none, "none", false, "clear every tick (needs --yes on a shared list)")
	cf.BoolVar(&listsF.invert, "invert", false, "flip every tick (needs --yes on a shared list)")
	for _, c := range []*cobra.Command{listsCheckCmd, listsRemoveCmd, listsRmCmd} {
		addYesFlag(c, &listsF.yes)
	}

	listsCmd.AddCommand(listsShowCmd, listsNewCmd, listsRenameCmd, listsShareCmd, listsUnshareCmd,
		listsArchiveCmd, listsUnarchiveCmd, listsRmCmd, listsAddCmd, listsRemoveCmd, listsCheckCmd, listsUncheckCmd,
		listsPinCmd, listsUnpinCmd)
}
