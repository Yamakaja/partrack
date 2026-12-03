package cli

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

var stockWriteF struct {
	reason   string
	location string
	min      string
	reorder  string
}

var stockAddCmd = &cobra.Command{
	Use:   "add <part> <qty>",
	Short: "Add stock (a deposit, found parts, a correction up)",
	Long: `Write a positive adjustment to the part's stock ledger. A part with no
inventory entry gets one.

  pt stock add RC0402FR-0710KL 500 --reason "reel from the lab"`,
	Args: usageArgs(cobra.ExactArgs(2)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runStockAdjust(cmd.Context(), args[0], args[1], 1)
	},
}

var stockRemoveCmd = &cobra.Command{
	Use:   "remove <part> <qty>",
	Short: "Remove stock (scrap, loss, a correction down)",
	Long: `Write a negative adjustment to the part's stock ledger. For parts taken to be
used, ` + "`pt checkout`" + ` records the withdrawal as a checkout instead.

  pt stock remove LM358DR 2 --reason "damaged"`,
	Args: usageArgs(cobra.ExactArgs(2)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runStockAdjust(cmd.Context(), args[0], args[1], -1)
	},
}

var stockSetCmd = &cobra.Command{
	Use:   "set <part> [<qty>] [--location L] [--min N] [--reorder N]",
	Short: "Set the count after a stocktake, or the part's location and thresholds",
	Long: `With a quantity, write the adjustment that brings the count to it. --location
moves the part (none clears it), --min and --reorder set the restock
thresholds (none clears them).

  pt stock set LM358DR 37 --reason stocktake
  pt stock set LM358DR --location "Drawer A" --min 10 --reorder 50`,
	Args: usageArgs(cobra.RangeArgs(1, 2)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runStockSet(cmd, args)
	},
}

var checkoutWriteF struct{ reason string }

var checkoutCmd = &cobra.Command{
	Use:   "checkout <part> <qty> [<part> <qty>…]",
	Short: "Take parts out of stock for use outside a build",
	Long: `Record an ad-hoc withdrawal — bench work, repairs, samples — as one checkout
that deducts every listed part. It fails, changing nothing, when any part has
too little stock. ` + "`pt checkout list`" + ` and ` + "`pt checkout show`" + ` read past checkouts.

  pt checkout LM358DR 2 RC0402FR-0710KL 10 --reason "repair #41"`,
	Args: usageArgs(cobra.ArbitraryArgs),
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			return cmd.Help()
		}
		return runCheckout(cmd.Context(), args)
	},
}

var whereMvCmd = &cobra.Command{
	Use:   "mv <part>… <location>",
	Short: "Move parts to a storage location",
	Long: `Assign every listed part to a location. Parts with no inventory entry get one.

  pt where mv LM358DR LM2904DR "Drawer B"
  pt where mv @1 @2 @3 "Reel rack"`,
	Args: usageArgs(cobra.MinimumNArgs(2)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runWhereMv(cmd.Context(), args[:len(args)-1], args[len(args)-1])
	},
}

var locationWriteF struct {
	parent string
	desc   string
	yes    bool
}

var locationsCmd = &cobra.Command{
	Use:     "locations",
	Aliases: []string{"location", "locs"},
	Short:   "Storage locations: print the tree, create, rename, remove",
	Long: `With no subcommand, print the storage tree (as ` + "`pt where`" + ` does).

  pt locations
  pt locations new "Drawer C" --parent "Cabinet 1"
  pt locations rename "Drawer C" "Drawer C (SMD)"
  pt locations rm "Drawer C (SMD)" --yes`,
	Args: usageArgs(cobra.NoArgs),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runLocationsTree(cmd.Context())
	},
}

var locationsTreeCmd = &cobra.Command{
	Use:   "tree",
	Short: "Print the storage tree",
	Args:  usageArgs(cobra.NoArgs),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runLocationsTree(cmd.Context())
	},
}

var locationsNewCmd = &cobra.Command{
	Use:   "new <label>",
	Short: "Create a storage location",
	Args:  usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runLocationsNew(cmd.Context(), args[0])
	},
}

var locationsRenameCmd = &cobra.Command{
	Use:   "rename <location> <label>",
	Short: "Rename a storage location (and/or change --desc)",
	Args:  usageArgs(cobra.RangeArgs(1, 2)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runLocationsRename(cmd, args)
	},
}

var locationsRmCmd = &cobra.Command{
	Use:   "rm <location> --yes",
	Short: "Delete an empty storage location",
	Args:  usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runLocationsRm(cmd.Context(), args[0])
	},
}

// ensureEntry returns the team's inventory entry for a part, creating an empty
// one when there is none.
func ensureEntry(ctx context.Context, client *Client, teamID string, p *PartDetail) (string, error) {
	if p.InventoryEntryID != nil && *p.InventoryEntryID != "" {
		return *p.InventoryEntryID, nil
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := client.Post(ctx, teamAPI(teamID)+"/inventory", map[string]any{"part_id": p.ID}, &created); err != nil {
		return "", err
	}
	note("created an inventory entry for %s", displayName(p))
	return created.ID, nil
}

// showStock prints a part's stock after a write, as `pt stock` does.
func showStock(ctx context.Context, partID string) error {
	saved := stockFlags
	defer func() { stockFlags = saved }()
	stockFlags.history = 0
	return runStock(ctx, partID)
}

func runStockAdjust(ctx context.Context, ref, qtyArg string, sign int32) error {
	qty, err := parsePositive("quantity", qtyArg)
	if err != nil {
		return err
	}
	return adjustStock(ctx, ref, sign*qty)
}

func adjustStock(ctx context.Context, ref string, delta int32) error {
	p, teamID, err := ap.resolveAndFetch(ctx, ref)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	entryID, err := ensureEntry(ctx, client, teamID, p)
	if err != nil {
		return err
	}
	if delta != 0 {
		body := map[string]any{"delta": delta}
		if stockWriteF.reason != "" {
			body["reason"] = stockWriteF.reason
		}
		if err := client.Post(ctx, teamAPI(teamID)+"/inventory/"+entryID+"/adjustments", body, nil); err != nil {
			return err
		}
	}
	return showStock(ctx, p.ID)
}

// optionalCount reads --min / --reorder: a count, or "none" to clear.
func optionalCount(flag, v string) (any, error) {
	if strings.EqualFold(strings.TrimSpace(v), "none") {
		return nil, nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 {
		return nil, exitErrf(ExitUsage, "%s must be a count or none, not %q", flag, v)
	}
	return n, nil
}

func runStockSet(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	f := cmd.Flags()
	patch := map[string]any{}
	if f.Changed("min") {
		v, err := optionalCount("--min", stockWriteF.min)
		if err != nil {
			return err
		}
		patch["minimum_stock_quantity"] = v
	}
	if f.Changed("reorder") {
		v, err := optionalCount("--reorder", stockWriteF.reorder)
		if err != nil {
			return err
		}
		patch["reorder_quantity"] = v
	}
	if len(args) == 1 && len(patch) == 0 && !f.Changed("location") {
		return exitErrf(ExitUsage, "nothing to set — give a quantity, or --location / --min / --reorder")
	}
	p, teamID, err := ap.resolveAndFetch(ctx, args[0])
	if err != nil {
		return err
	}
	if f.Changed("location") {
		if strings.EqualFold(stockWriteF.location, "none") {
			patch["storage_location_id"] = nil
		} else {
			locID, _, err := ap.resolveLocation(ctx, teamID, stockWriteF.location)
			if err != nil {
				return err
			}
			patch["storage_location_id"] = locID
		}
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	entryID, err := ensureEntry(ctx, client, teamID, p)
	if err != nil {
		return err
	}
	if len(patch) > 0 {
		if err := client.Patch(ctx, teamAPI(teamID)+"/inventory/"+entryID, patch, nil); err != nil {
			return err
		}
	}
	if len(args) == 2 {
		target, err := strconv.Atoi(strings.TrimSpace(args[1]))
		if err != nil || target < 0 {
			return exitErrf(ExitUsage, "quantity must be a whole number ≥ 0, not %q", args[1])
		}
		current := int32(0)
		if p.QuantityOnHand != nil {
			current = *p.QuantityOnHand
		}
		if delta := int32(target) - current; delta != 0 {
			body := map[string]any{"delta": delta}
			reason := stockWriteF.reason
			if reason == "" {
				reason = fmt.Sprintf("count set to %d", target)
			}
			body["reason"] = reason
			if err := client.Post(ctx, teamAPI(teamID)+"/inventory/"+entryID+"/adjustments", body, nil); err != nil {
				return err
			}
		}
	}
	return showStock(ctx, p.ID)
}

func runCheckout(ctx context.Context, args []string) error {
	if len(args)%2 != 0 {
		return exitErrf(ExitUsage, "give parts and quantities in pairs: <part> <qty> [<part> <qty>…]")
	}
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	var items []map[string]any
	for i := 0; i < len(args); i += 2 {
		partID, err := ap.resolvePart(ctx, args[i])
		if err != nil {
			return err
		}
		qty, err := parsePositive("quantity", args[i+1])
		if err != nil {
			return err
		}
		items = append(items, map[string]any{"part_id": partID, "quantity": qty})
	}
	body := map[string]any{"items": items}
	if checkoutWriteF.reason != "" {
		body["reason"] = checkoutWriteF.reason
	}
	var res struct {
		ID                  string `json:"id"`
		ReservationWarnings []struct {
			PartID string `json:"part_id"`
		} `json:"reservation_warnings"`
	}
	if err := client.Post(ctx, teamAPI(teamID)+"/checkouts", body, &res); err != nil {
		return err
	}
	if n := len(res.ReservationWarnings); n > 0 {
		note("warning: %d part%s dipped into stock reserved for builds", n, plural(n))
	}
	ap.remember(teamID, Ref{Kind: kindCheckout, ID: res.ID})
	return runCheckoutsShow(ctx, res.ID)
}

func runWhereMv(ctx context.Context, partRefs []string, locRef string) error {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	ids := make([]string, len(partRefs))
	for i, ref := range partRefs {
		if ids[i], err = ap.resolvePart(ctx, ref); err != nil {
			return err
		}
	}
	locID, label, err := ap.resolveLocation(ctx, teamID, locRef)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	var res struct {
		Assigned int64 `json:"assigned"`
		Created  int64 `json:"created"`
	}
	if err := client.Post(ctx, teamAPI(teamID)+"/inventory/bulk-assign-storage",
		map[string]any{"part_ids": ids, "storage_location_id": locID}, &res); err != nil {
		return err
	}
	if res.Created > 0 {
		note("created %d inventory entr%s", res.Created, map[bool]string{true: "y", false: "ies"}[res.Created == 1])
	}
	note("moved %d part%s to %s", res.Assigned, plural(int(res.Assigned)), label)
	return runWhereLocation(ctx, teamID, locID)
}

func runLocationsTree(ctx context.Context) error {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	return runStorageTree(ctx, teamID)
}

func runLocationsNew(ctx context.Context, label string) error {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	body := map[string]any{"label": strings.TrimSpace(label)}
	if locationWriteF.desc != "" {
		body["description"] = locationWriteF.desc
	}
	if locationWriteF.parent != "" {
		parentID, _, err := ap.resolveLocation(ctx, teamID, locationWriteF.parent)
		if err != nil {
			return err
		}
		body["parent_id"] = parentID
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	var created StorageLocation
	if err := client.Post(ctx, teamAPI(teamID)+"/storage-locations", body, &created); err != nil {
		return err
	}
	if ap.format == FormatJSON {
		return writeJSON(ap.out, created)
	}
	note("created %s (%s)", created.Label, shortID(created.ID))
	return runStorageTree(ctx, teamID)
}

func runLocationsRename(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	body := map[string]any{}
	if len(args) == 2 {
		body["label"] = strings.TrimSpace(args[1])
	}
	if cmd.Flags().Changed("desc") {
		body["description"] = locationWriteF.desc
	}
	if len(body) == 0 {
		return exitErrf(ExitUsage, "give a new label, or --desc")
	}
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	locID, _, err := ap.resolveLocation(ctx, teamID, args[0])
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	var updated StorageLocation
	if err := client.Patch(ctx, teamAPI(teamID)+"/storage-locations/"+locID, body, &updated); err != nil {
		return err
	}
	if ap.format == FormatJSON {
		return writeJSON(ap.out, updated)
	}
	return runStorageTree(ctx, teamID)
}

func runLocationsRm(ctx context.Context, ref string) error {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	locID, label, err := ap.resolveLocation(ctx, teamID, ref)
	if err != nil {
		return err
	}
	if err := confirmed(locationWriteF.yes, "delete the storage location "+label); err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	if err := client.Delete(ctx, teamAPI(teamID)+"/storage-locations/"+locID); err != nil {
		return err
	}
	note("deleted %s", label)
	if ap.format == FormatJSON {
		return writeJSON(ap.out, map[string]any{"deleted": locID})
	}
	return runStorageTree(ctx, teamID)
}

func init() {
	for _, c := range []*cobra.Command{stockAddCmd, stockRemoveCmd, stockSetCmd} {
		c.Flags().StringVar(&stockWriteF.reason, "reason", "", "why, recorded on the ledger entry")
	}
	sf := stockSetCmd.Flags()
	sf.StringVarP(&stockWriteF.location, "location", "l", "", "storage location by label or id, or none")
	sf.StringVar(&stockWriteF.min, "min", "", "minimum stock level, or none")
	sf.StringVar(&stockWriteF.reorder, "reorder", "", "reorder quantity, or none")
	stockCmd.AddCommand(stockAddCmd, stockRemoveCmd, stockSetCmd)

	checkoutCmd.Flags().StringVar(&checkoutWriteF.reason, "reason", "", "what the parts are for")
	// `pt checkout list|show` read past checkouts with the same runners as
	// `pt checkouts list|show`.
	checkoutListCmd := &cobra.Command{Use: checkoutsListCmd.Use, Short: checkoutsListCmd.Short,
		Long: checkoutsListCmd.Long, Args: checkoutsListCmd.Args, RunE: checkoutsListCmd.RunE}
	checkoutListCmd.Flags().AddFlagSet(checkoutsListCmd.Flags())
	checkoutShowCmd := &cobra.Command{Use: checkoutsShowCmd.Use, Short: checkoutsShowCmd.Short,
		Long: checkoutsShowCmd.Long, Args: checkoutsShowCmd.Args, RunE: checkoutsShowCmd.RunE}
	checkoutCmd.AddCommand(checkoutListCmd, checkoutShowCmd)

	whereCmd.AddCommand(whereMvCmd)

	locationsNewCmd.Flags().StringVar(&locationWriteF.parent, "parent", "", "the parent location")
	locationsNewCmd.Flags().StringVar(&locationWriteF.desc, "desc", "", "description")
	locationsRenameCmd.Flags().StringVar(&locationWriteF.desc, "desc", "", "new description")
	addYesFlag(locationsRmCmd, &locationWriteF.yes)
	locationsCmd.AddCommand(locationsTreeCmd, locationsNewCmd, locationsRenameCmd, locationsRmCmd)
}
