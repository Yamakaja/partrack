package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

var cartWriteF struct {
	listing      string
	quantity     int
	distributors []string
	yes          bool
}

var cartAddCmd = &cobra.Command{
	Use:   "add <part> <qty> [<part> <qty>…]",
	Short: "Add parts to the cart",
	Long: `Add parts to the cart. A part already in the cart has the quantity added to
it. --listing pins the listing to order from (<distributor>:<sku>, or the
distributor alone when the part has one listing there); without it the team's
sourcing policy picks one at conversion.

  pt cart add RC0402FR-0710KL 100
  pt cart add @1 50 @3 20
  pt cart add LM358DR 10 --listing DigiKey`,
	Args: usageArgs(cobra.MinimumNArgs(2)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runCartAdd(cmd.Context(), args)
	},
}

var cartSetCmd = &cobra.Command{
	Use:   "set <item> [-q N] [--listing <distributor>[:<sku>]]",
	Short: "Change a cart item's quantity or listing",
	Long: `<item> is @N from ` + "`pt cart show`" + `, or a part reference matched against the cart.
--listing auto lets the sourcing policy choose again.

  pt cart set @2 -q 250
  pt cart set LM358DR --listing Mouser`,
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runCartSet(cmd, args[0])
	},
}

var cartRmCmd = &cobra.Command{
	Use:   "rm <item>… --yes",
	Short: "Remove items from the cart",
	Args:  usageArgs(cobra.MinimumNArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runCartRm(cmd.Context(), args)
	},
}

var cartClearCmd = &cobra.Command{
	Use:   "clear --yes",
	Short: "Empty the cart",
	Args:  usageArgs(cobra.NoArgs),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runCartClear(cmd.Context())
	},
}

var cartLowStockCmd = &cobra.Command{
	Use:   "low-stock",
	Short: "Add every part below its minimum stock, at its reorder quantity",
	Args:  usageArgs(cobra.NoArgs),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runCartLowStock(cmd.Context())
	},
}

var cartRefreshCmd = &cobra.Command{
	Use:   "refresh",
	Short: "Refresh the cart's distributor prices and stock (in the background)",
	Args:  usageArgs(cobra.NoArgs),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runCartRefresh(cmd.Context())
	},
}

var cartConvertCmd = &cobra.Command{
	Use:   "convert [--distributor <name>…] --yes",
	Short: "Turn the cart into draft orders, one per distributor",
	Long: `Convert the cart into draft orders grouped by distributor, and move the
pending builds that asked for the parts on to "ordered". --distributor converts
only the items sourced from the named distributors and leaves the rest; builds
stay pending until the last of their shortfall has been converted.

  pt cart convert --yes
  pt cart convert --distributor DigiKey --yes`,
	Args: usageArgs(cobra.NoArgs),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runCartConvert(cmd.Context())
	},
}

func cartPath(teamID string) string { return teamAPI(teamID) + "/cart" }

// fetchCart reads the cart.
func fetchCart(ctx context.Context, client *Client, teamID string) ([]CartItem, error) {
	var cart struct {
		Items []CartItem `json:"items"`
	}
	if err := client.Get(ctx, cartPath(teamID), nil, &cart); err != nil {
		return nil, err
	}
	return cart.Items, nil
}

// showCart prints the cart after a write, as `pt cart show` does.
func showCart(ctx context.Context) error {
	saved := cartFlags
	defer func() { cartFlags = saved }()
	cartFlags = cartShowFlags{}
	return runCartShow(ctx)
}

// resolveListing finds the listing of a part named by <distributor>[:<sku>].
// "auto" (or "") returns "" — no pinned listing.
func resolveListing(ctx context.Context, partRef, partID, spec string) (string, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" || strings.EqualFold(spec, "auto") {
		return "", nil
	}
	dist, sku, _ := strings.Cut(spec, ":")
	distID, err := ap.resolveDistributor(ctx, dist)
	if err != nil {
		return "", err
	}
	detail, err := ap.fetchPart(ctx, partID, "")
	if err != nil {
		return "", err
	}
	var matches []Listing
	for _, l := range detail.Listings {
		if l.DistributorID == distID && (sku == "" || strings.EqualFold(l.Sku, strings.TrimSpace(sku))) {
			matches = append(matches, l)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0].ID, nil
	case 0:
		return "", exitErrf(ExitNotFound, "%s has no listing matching %s — `pt show %s --only listings` lists them",
			partRef, spec, partRef)
	default:
		var skus []string
		for _, l := range matches {
			skus = append(skus, l.Sku)
		}
		return "", exitErrf(ExitAmbiguous, "%s has %d listings at %s (%s) — name one as <distributor>:<sku>",
			partRef, len(matches), dist, strings.Join(skus, ", "))
	}
}

func runCartAdd(ctx context.Context, args []string) error {
	if len(args)%2 != 0 {
		return exitErrf(ExitUsage, "give parts and quantities in pairs: <part> <qty> [<part> <qty>…]")
	}
	if cartWriteF.listing != "" && len(args) > 2 {
		return exitErrf(ExitUsage, "--listing applies to one part; add the others separately")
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
		item := map[string]any{"part_id": partID, "quantity": qty}
		if listingID, err := resolveListing(ctx, args[i], partID, cartWriteF.listing); err != nil {
			return err
		} else if listingID != "" {
			item["listing_id"] = listingID
		}
		items = append(items, item)
	}
	if len(items) == 1 {
		err = client.Post(ctx, cartPath(teamID)+"/items", items[0], nil)
	} else {
		err = client.Post(ctx, cartPath(teamID)+"/items/bulk", map[string]any{"items": items}, nil)
	}
	if err != nil {
		return err
	}
	return showCart(ctx)
}

// resolveCartItem turns @N (from `pt cart show`) or a part reference into the
// cart item.
func resolveCartItem(ctx context.Context, client *Client, teamID, ref string) (*CartItem, error) {
	items, err := fetchCart(ctx, client, teamID)
	if err != nil {
		return nil, err
	}
	var itemID, partID string
	if strings.HasPrefix(ref, "@") {
		if s := ap.loadState(); s.RowKind == rowCartItem {
			row, _, err := ap.resolveRow(ref, rowCartItem, "pt cart show")
			if err != nil {
				return nil, err
			}
			itemID = row.Row
		}
	}
	if itemID == "" {
		if partID, err = ap.resolvePart(ctx, ref); err != nil {
			return nil, err
		}
	}
	for i := range items {
		if (itemID != "" && items[i].ID == itemID) || (partID != "" && items[i].PartID == partID) {
			return &items[i], nil
		}
	}
	return nil, exitErrf(ExitNotFound, "%s is not in the cart — `pt cart show` lists it", ref)
}

func runCartSet(cmd *cobra.Command, ref string) error {
	ctx := cmd.Context()
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	it, err := resolveCartItem(ctx, client, teamID, ref)
	if err != nil {
		return err
	}
	body := map[string]any{}
	if cmd.Flags().Changed("quantity") {
		if cartWriteF.quantity <= 0 {
			return exitErrf(ExitUsage, "--quantity must be positive (use `pt cart rm` to remove)")
		}
		body["quantity"] = cartWriteF.quantity
	}
	if cmd.Flags().Changed("listing") {
		listingID, err := resolveListing(ctx, ref, it.PartID, cartWriteF.listing)
		if err != nil {
			return err
		}
		if listingID == "" {
			body["listing_id"] = nil
		} else {
			body["listing_id"] = listingID
		}
	}
	if len(body) == 0 {
		return exitErrf(ExitUsage, "nothing to change — pass -q or --listing")
	}
	if err := client.Patch(ctx, cartPath(teamID)+"/items/"+it.ID, body, nil); err != nil {
		return err
	}
	return showCart(ctx)
}

func runCartRm(ctx context.Context, refs []string) error {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	var targets []*CartItem
	var names []string
	for _, ref := range refs {
		it, err := resolveCartItem(ctx, client, teamID, ref)
		if err != nil {
			return err
		}
		targets = append(targets, it)
		names = append(names, strOr(it.PartMpn, shortID(it.PartID)))
	}
	if err := confirmed(cartWriteF.yes, "remove "+strings.Join(names, ", ")+" from the cart"); err != nil {
		return err
	}
	for _, it := range targets {
		if err := client.Delete(ctx, cartPath(teamID)+"/items/"+it.ID); err != nil {
			return err
		}
	}
	return showCart(ctx)
}

func runCartClear(ctx context.Context) error {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	items, err := fetchCart(ctx, client, teamID)
	if err != nil {
		return err
	}
	if err := confirmed(cartWriteF.yes, fmt.Sprintf("remove all %d item%s from the cart", len(items), plural(len(items)))); err != nil {
		return err
	}
	if err := client.Delete(ctx, cartPath(teamID)); err != nil {
		return err
	}
	return showCart(ctx)
}

func runCartLowStock(ctx context.Context) error {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	var res struct {
		AddedCount int `json:"added_count"`
	}
	if err := client.Post(ctx, cartPath(teamID)+"/add-low-stock", nil, &res); err != nil {
		return err
	}
	note("added %d low-stock part%s", res.AddedCount, plural(res.AddedCount))
	return showCart(ctx)
}

func runCartRefresh(ctx context.Context) error {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	var res struct {
		JobID        string `json:"job_id"`
		ListingCount int    `json:"listing_count"`
	}
	if err := client.Post(ctx, cartPath(teamID)+"/refresh-listings", nil, &res); err != nil {
		return err
	}
	if ap.format == FormatJSON {
		return writeJSON(ap.out, res)
	}
	if res.JobID == "" {
		fmt.Fprintln(ap.out, "Nothing to refresh: no cart item has a listing.")
		return nil
	}
	fmt.Fprintf(ap.out, "Refreshing %d listing%s in the background — `pt cart show` once it is done.\n",
		res.ListingCount, plural(res.ListingCount))
	return nil
}

func runCartConvert(ctx context.Context) error {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	var distIDs, distNames []string
	for _, d := range splitList(cartWriteF.distributors) {
		id, err := ap.resolveDistributor(ctx, d)
		if err != nil {
			return err
		}
		distIDs = append(distIDs, id)
		distNames = append(distNames, d)
	}
	items, err := fetchCart(ctx, client, teamID)
	if err != nil {
		return err
	}
	what := fmt.Sprintf("convert all %d cart item%s into draft orders", len(items), plural(len(items)))
	if len(distIDs) > 0 {
		what = "convert the cart items from " + strings.Join(distNames, ", ") + " into draft orders"
	}
	if err := confirmed(cartWriteF.yes, what); err != nil {
		return err
	}
	var body any
	if len(distIDs) > 0 {
		body = map[string]any{"distributor_ids": distIDs}
	}
	var res struct {
		OrderIDs []string `json:"order_ids"`
	}
	if err := client.Post(ctx, cartPath(teamID)+"/convert", body, &res); err != nil {
		return err
	}
	return printOrderSet(ctx, client, teamID, res.OrderIDs, "Created")
}

// printOrderSet prints a handful of orders a write produced, and makes them the
// @N set so `pt orders placed @1` follows naturally.
func printOrderSet(ctx context.Context, client *Client, teamID string, ids []string, verb string) error {
	orders := make([]OrderDetail, 0, len(ids))
	refs := make([]Ref, 0, len(ids))
	for _, id := range ids {
		var o OrderDetail
		if err := client.Get(ctx, teamAPI(teamID)+"/orders/"+id, nil, &o); err != nil {
			return err
		}
		orders = append(orders, o)
		refs = append(refs, Ref{Kind: kindOrder, ID: o.ID, Label: strOr(o.ExternalReference, o.DistributorName)})
	}
	ap.saveResults(teamID, kindOrder, refs)
	if ap.format == FormatJSON {
		return writeJSON(ap.out, map[string]any{"order_ids": ids, "orders": orders})
	}
	rows := make([][]string, len(orders))
	for i, o := range orders {
		rows[i] = numberedRow(i+1, []string{shortID(o.ID), o.DistributorName, o.Status, fmt.Sprint(len(o.Items))})
	}
	writeTable(ap.out, []string{"#", "ID", "DISTRIBUTOR", "STATUS", "LINES"}, rows)
	fmt.Fprintf(ap.out, "%s %d order%s — `pt orders show @N` for the lines, `pt orders placed @N --ref …` once ordered\n",
		verb, len(orders), plural(len(orders)))
	return nil
}

func init() {
	cartAddCmd.Flags().StringVar(&cartWriteF.listing, "listing", "", "pin the listing: <distributor>[:<sku>]")
	cartSetCmd.Flags().IntVarP(&cartWriteF.quantity, "quantity", "q", 0, "new quantity")
	cartSetCmd.Flags().StringVar(&cartWriteF.listing, "listing", "", "pin the listing: <distributor>[:<sku>], or auto")
	cartConvertCmd.Flags().StringSliceVar(&cartWriteF.distributors, "distributor", nil,
		"convert only items sourced from these distributors (repeatable)")
	for _, c := range []*cobra.Command{cartRmCmd, cartClearCmd, cartConvertCmd} {
		addYesFlag(c, &cartWriteF.yes)
	}
	cartCmd.AddCommand(cartAddCmd, cartSetCmd, cartRmCmd, cartClearCmd, cartLowStockCmd, cartRefreshCmd, cartConvertCmd)
}
