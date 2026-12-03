package cli

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

var orderWriteF struct {
	notes  string
	po     string
	lines  []string
	output string
	ref    string
	yes    bool
}

var ordersEditCmd = &cobra.Command{
	Use:   "edit <order>",
	Short: "Change a draft order's notes, PO number or line quantities",
	Long: `Only a draft order can be edited. --line takes <line>=<qty>, where <line> is
the SKU, the part's MPN, or a line id prefix.

  pt orders edit @1 --po PO-2291 --notes "expedite"
  pt orders edit @1 --line LM358DR=20 --line 296-1395-5-ND=50`,
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runOrdersEdit(cmd, args[0])
	},
}

var ordersExportCmd = &cobra.Command{
	Use:   "export <order> --yes [-o file]",
	Short: "Export a draft order as the distributor's upload CSV",
	Long: `Write the order as a CSV for the distributor's cart upload, to stdout or -o.
Exporting moves the order from draft to exported — it can no longer be
edited — so it needs --yes.

  pt orders export @1 --yes -o digikey.csv`,
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runOrdersExport(cmd.Context(), args[0])
	},
}

var ordersPlacedCmd = &cobra.Command{
	Use:   "placed <order> [--ref <distributor order number>]",
	Short: "Record that an order was placed with the distributor",
	Long: `Mark the order placed, optionally with the distributor's order number. Its
parts then count as on order, and it can be received.

  pt orders placed @1 --ref 81234567`,
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runOrdersPlaced(cmd.Context(), args[0])
	},
}

var ordersReceiveCmd = &cobra.Command{
	Use:   "receive <order> [--line <line>=<qty>…]",
	Short: "Receive an order into stock",
	Long: `Book a delivery into stock, in one transaction. Without --line every line's
outstanding quantity is received; --line <line>=<qty> receives part of a
delivery (<line> is the SKU, the part's MPN, or a line id prefix). Received
parts go to the builds waiting on them first, and parts with no inventory entry
get one.

  pt orders receive @1
  pt orders receive @1 --line LM358DR=6`,
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runOrdersReceive(cmd.Context(), args[0])
	},
}

var ordersCancelCmd = &cobra.Command{
	Use:   "cancel <order> --yes",
	Short: "Cancel an order",
	Long: `Cancel an order. Builds waiting on it go back to pending and their shortfall
returns to the cart.`,
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runOrdersCancel(cmd.Context(), args[0])
	},
}

func orderPath(teamID, orderID string) string { return teamAPI(teamID) + "/orders/" + orderID }

func orderTarget(ctx context.Context, ref string) (string, *OrderDetail, *Client, error) {
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return "", nil, nil, err
	}
	orderID, err := ap.resolveOrderRef(ctx, teamID, ref)
	if err != nil {
		return "", nil, nil, err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return "", nil, nil, err
	}
	var o OrderDetail
	if err := client.Get(ctx, orderPath(teamID, orderID), nil, &o); err != nil {
		return "", nil, nil, err
	}
	return teamID, &o, client, nil
}

// showOrder prints an order after a write, as `pt orders show` does.
func showOrder(ctx context.Context, orderID string) error {
	saved := orderShowFlags
	defer func() { orderShowFlags = saved }()
	orderShowFlags = ordersShowFlags{}
	return runOrdersShow(ctx, orderID)
}

// orderLine finds a line of an order by SKU, part MPN or id prefix.
func orderLine(o *OrderDetail, ref string) (*OrderLineItem, error) {
	l, err := pickOne(ref, "order line", o.Items,
		func(l OrderLineItem) matchRank {
			if strings.EqualFold(l.ID, ref) || (len(ref) >= minPrefixLen && hexPrefixRe.MatchString(ref) &&
				strings.HasPrefix(strings.ToLower(l.ID), strings.ToLower(ref))) {
				return matchExact
			}
			if r := rankText(l.Sku, ref); r != matchNone {
				return r
			}
			return rankText(strOr(l.PartMpn, ""), ref)
		},
		func(l OrderLineItem) string {
			return fmt.Sprintf("%-8s %-24s %s", shortID(l.ID), l.Sku, strOr(l.PartMpn, dash))
		})
	if err != nil {
		return nil, err
	}
	return &l, nil
}

// parseLineQty splits <line>=<qty>.
func parseLineQty(spec string) (string, int32, error) {
	i := strings.LastIndex(spec, "=")
	if i <= 0 {
		return "", 0, exitErrf(ExitUsage, "bad --line %q: expected <line>=<qty>", spec)
	}
	qty, err := parsePositive("--line quantity", spec[i+1:])
	return strings.TrimSpace(spec[:i]), qty, err
}

func runOrdersEdit(cmd *cobra.Command, ref string) error {
	ctx := cmd.Context()
	teamID, o, client, err := orderTarget(ctx, ref)
	if err != nil {
		return err
	}
	body := map[string]any{}
	if cmd.Flags().Changed("notes") {
		body["notes"] = orderWriteF.notes
	}
	if cmd.Flags().Changed("po") {
		body["purchase_order_number"] = orderWriteF.po
	}
	var lines []map[string]any
	for _, spec := range orderWriteF.lines {
		lineRef, qty, err := parseLineQty(spec)
		if err != nil {
			return err
		}
		l, err := orderLine(o, lineRef)
		if err != nil {
			return err
		}
		lines = append(lines, map[string]any{"id": l.ID, "quantity": qty})
	}
	if len(lines) > 0 {
		body["line_items"] = lines
	}
	if len(body) == 0 {
		return exitErrf(ExitUsage, "nothing to change — pass --notes, --po or --line")
	}
	if err := client.Patch(ctx, orderPath(teamID, o.ID), body, nil); err != nil {
		return err
	}
	return showOrder(ctx, o.ID)
}

func runOrdersExport(ctx context.Context, ref string) error {
	teamID, o, client, err := orderTarget(ctx, ref)
	if err != nil {
		return err
	}
	what := fmt.Sprintf("export the %s order (%d lines) and mark it exported", o.DistributorName, len(o.Items))
	if o.Status != "draft" {
		what = fmt.Sprintf("re-export the %s %s order", o.Status, o.DistributorName)
	}
	if err := confirmed(orderWriteF.yes, what); err != nil {
		return err
	}
	data, _, err := client.GetRaw(ctx, orderPath(teamID, o.ID)+"/export", nil)
	if err != nil {
		return err
	}
	if orderWriteF.output == "" || orderWriteF.output == "-" {
		_, err := ap.out.Write(data)
		return err
	}
	if err := os.WriteFile(orderWriteF.output, data, 0o644); err != nil {
		return exitErr(ExitFailure, err)
	}
	note("wrote %s (%d bytes); order %s is now exported", orderWriteF.output, len(data), shortID(o.ID))
	return nil
}

func runOrdersPlaced(ctx context.Context, ref string) error {
	teamID, o, client, err := orderTarget(ctx, ref)
	if err != nil {
		return err
	}
	body := map[string]any{}
	if orderWriteF.ref != "" {
		body["external_reference"] = orderWriteF.ref
	}
	if err := client.Post(ctx, orderPath(teamID, o.ID)+"/reference", body, nil); err != nil {
		return err
	}
	return showOrder(ctx, o.ID)
}

func runOrdersReceive(ctx context.Context, ref string) error {
	teamID, o, client, err := orderTarget(ctx, ref)
	if err != nil {
		return err
	}
	var body map[string]any
	if len(orderWriteF.lines) > 0 {
		var items []map[string]any
		for _, spec := range orderWriteF.lines {
			lineRef, qty, err := parseLineQty(spec)
			if err != nil {
				return err
			}
			l, err := orderLine(o, lineRef)
			if err != nil {
				return err
			}
			items = append(items, map[string]any{"line_item_id": l.ID, "quantity_received": qty})
		}
		body = map[string]any{"items": items}
	}
	var res struct {
		OrderStatus string `json:"order_status"`
		Lines       []struct {
			PartID            string `json:"part_id"`
			Received          int32  `json:"received"`
			NewQuantityOnHand int32  `json:"new_quantity_on_hand"`
		} `json:"lines"`
		ReadyBuildIDs []string `json:"ready_build_ids"`
	}
	if err := client.Post(ctx, orderPath(teamID, o.ID)+"/receive", body, &res); err != nil {
		return err
	}
	units := int32(0)
	for _, l := range res.Lines {
		units += l.Received
	}
	note("received %d unit%s on %d line%s; the order is %s", units, plural(int(units)),
		len(res.Lines), plural(len(res.Lines)), strings.ReplaceAll(res.OrderStatus, "_", " "))
	if n := len(res.ReadyBuildIDs); n > 0 {
		note("%d build%s now ready to assemble", n, plural(n))
	}
	return showOrder(ctx, o.ID)
}

func runOrdersCancel(ctx context.Context, ref string) error {
	teamID, o, client, err := orderTarget(ctx, ref)
	if err != nil {
		return err
	}
	if err := confirmed(orderWriteF.yes, fmt.Sprintf("cancel the %s %s order (%d lines)",
		o.Status, o.DistributorName, len(o.Items))); err != nil {
		return err
	}
	if err := client.Delete(ctx, orderPath(teamID, o.ID)); err != nil {
		return err
	}
	return showOrder(ctx, o.ID)
}

func init() {
	ef := ordersEditCmd.Flags()
	ef.StringVar(&orderWriteF.notes, "notes", "", "order notes")
	ef.StringVar(&orderWriteF.po, "po", "", "purchase order number")
	ef.StringArrayVar(&orderWriteF.lines, "line", nil, "set a line's quantity: <line>=<qty>, repeatable")

	ordersExportCmd.Flags().StringVarP(&orderWriteF.output, "output", "o", "", "write the CSV here (default stdout)")
	ordersPlacedCmd.Flags().StringVar(&orderWriteF.ref, "ref", "", "the distributor's order number")
	ordersReceiveCmd.Flags().StringArrayVar(&orderWriteF.lines, "line", nil,
		"receive part of a line: <line>=<qty>, repeatable (default: everything outstanding)")
	addYesFlag(ordersExportCmd, &orderWriteF.yes)
	addYesFlag(ordersCancelCmd, &orderWriteF.yes)

	ordersCmd.AddCommand(ordersEditCmd, ordersExportCmd, ordersPlacedCmd, ordersReceiveCmd, ordersCancelCmd)
}
