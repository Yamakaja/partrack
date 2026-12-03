package cli

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// searchOptions are the `pt parts` flags. Named so tests can reset them in one
// assignment.
type searchOptions struct {
	mpn        string
	category   string
	pkg        string
	params     []string
	tolerance  float64
	stock      []string
	lifecycle  []string
	scope      string
	location   string
	fields     []string
	showParams []string
	withParams bool
	limit      int
	offset     int
	all        bool
	sortBy     string
	wide       bool
	inStock    bool
	literal    bool
}

var searchFlags searchOptions

// pageLimit is the server's maximum page size; --all walks in these steps.
const pageLimit = 200

// allCap bounds --all so a bare `pt search --all` on a large catalog cannot walk
// forever. Anything beyond this is reported rather than silently dropped.
const allCap = 2000

var searchCmd = &cobra.Command{
	Use:     "parts [text…]",
	Aliases: []string{"search"},
	Short:   "Find parts in the catalog and your inventory",
	Long: `Find parts by text, value, identity, category, package, stock state and
parameters. The whole catalog is searched; --in-stock keeps what you hold.

Free text is read for values before it is searched for. A word with a unit
becomes a parameter filter, and the unit implies the category:

  pt parts 10k 0402 1%          resistance=10k, tolerance=1%, package 0402, Resistors
  pt parts 100n 50V X7R         capacitance, voltage, dielectric, Capacitors
  pt parts 10uH 2A              inductance, current rating, Inductors
  pt parts STM32 --in-stock     no value: matched as text

4k7 / 0R22 / 100R / 47Ω read as resistance, 100n / 22p / 10uF as capacitance,
nH/uH/mH as inductance; %, V, A, W (1/4W) and Hz as tolerance, voltage, current,
power and frequency; 0402-style sizes and SOT-23/SOIC-8-style names as the
package. With -c, a bare number reads as that category's own value. Every other
word stays text, and each must appear in the MPN, description, manufacturer,
package or an alias. How the query was read is printed on stderr; --literal
turns the reading off.

--param takes the full grammar when a word is not enough:

  pt parts -c Capacitors --param capacitance=100n..1u --package 0603
  pt parts --stock low --fields mpn,stock,min,loc --sort stock

Rows are numbered so the next command can address them as @1, @2, ….`,
	Args: usageArgs(cobra.ArbitraryArgs),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runSearch(cmd.Context(), strings.Join(args, " "))
	},
}

func runSearch(ctx context.Context, query string) error {
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	teamID, err := ap.teamID(ctx)
	if err != nil {
		return err
	}

	pq, err := searchFlags.buildQuery(ctx, teamID, query)
	if err != nil {
		return err
	}
	q, category, filters, tq, pkg := pq.q, pq.category, pq.filters, pq.tq, pq.pkg

	wantParams := searchFlags.withParams || len(searchFlags.showParams) > 0
	if wantParams && category == nil {
		return exitErrf(ExitUsage,
			"--params needs a --category (the server only returns parameter values for a category filter)")
	}

	limit := searchFlags.limit
	if limit <= 0 {
		limit = 50
	}
	if searchFlags.all {
		limit = pageLimit
	}
	q.Set("limit", strconv.Itoa(limit))
	q.Set("offset", strconv.Itoa(searchFlags.offset))

	var resp PartListResponse
	if err := client.Get(ctx, "/parts", q, &resp); err != nil {
		return err
	}
	items := resp.Items

	if searchFlags.all {
		offset := searchFlags.offset + len(items)
		for int64(len(items)) < resp.Total && len(items) < allCap {
			q.Set("offset", strconv.Itoa(offset))
			var page PartListResponse
			if err := client.Get(ctx, "/parts", q, &page); err != nil {
				return err
			}
			if len(page.Items) == 0 {
				break
			}
			items = append(items, page.Items...)
			offset += len(page.Items)
		}
		if int64(len(items)) < resp.Total {
			fmt.Fprintf(os.Stderr, "pt: stopped at %d of %d matches (--all cap)\n", len(items), resp.Total)
		}
	}

	cols, err := resolveFields(pickFieldsFrom(searchFlags.fields, defaultPartFields), partColumns)
	if err != nil {
		return err
	}
	var paramCols []string
	if wantParams {
		paramCols = paramColumns(items, splitList(searchFlags.showParams))
	}

	if searchFlags.sortBy != "" {
		if err := sortItems(items, searchFlags.sortBy); err != nil {
			return err
		}
		if int64(len(items)) < resp.Total {
			fmt.Fprintf(os.Stderr,
				"pt: sorted the %d fetched rows of %d matches — add --all to sort the whole result set\n",
				len(items), resp.Total)
		}
	}

	// Record the result set before rendering, so @N works even if the caller
	// pipes stdout into something that closes early.
	idents := make([]Ref, len(items))
	for i, it := range items {
		idents[i] = partIdent(it)
	}
	ap.saveResults(teamID, kindPart, idents)

	if ap.format == FormatJSON {
		rows := make([]map[string]any, len(items))
		for i, it := range items {
			row := partJSONRow(it, cols, paramCols)
			row["n"] = i + 1
			row["uuid"] = it.ID
			rows[i] = row
		}
		out := map[string]any{
			"total":   resp.Total,
			"fetched": len(items),
			"items":   rows,
		}
		if tq.interpreted() {
			out["read_as"] = tq
		}
		return writeJSON(ap.out, out)
	}

	if len(items) == 0 {
		fmt.Fprintln(ap.out, "No parts matched.")
		return nil
	}

	descWidth := 42
	if searchFlags.wide {
		descWidth = 0
	}
	rows := make([][]string, len(items))
	for i, it := range items {
		rows[i] = numberedRow(i+1, partRowFor(it, cols, paramCols, descWidth))
	}
	writeTable(ap.out, numberedHeader(cols, paramCols), rows)
	fmt.Fprintln(ap.out, searchFooter(len(items), resp.Total, category, filters, pkg))
	return nil
}

// partQuery is a parts search translated into GET /parts query parameters,
// with what the translation decided kept alongside for the footer and JSON.
type partQuery struct {
	q        url.Values
	category *Category
	filters  []*paramFilter
	tq       textQuery
	pkg      string
}

// buildQuery turns the filter flags and free text into the query GET /parts
// takes. It is shared with every command that hands the server "the parts
// matching this search" (`pt lists add --from-search`), so the two
// can never read the same words differently.
func (o *searchOptions) buildQuery(ctx context.Context, teamID, query string) (*partQuery, error) {
	q := url.Values{}
	q.Set("team_id", teamID)
	if o.mpn != "" {
		q.Set("mpn", o.mpn)
	}
	pkg := o.pkg
	if o.scope != "" {
		if o.scope != "global" && o.scope != "team" {
			return nil, exitErrf(ExitUsage, "--scope must be global or team")
		}
		q.Set("scope", o.scope)
	}
	stock := o.stock
	if o.inStock {
		stock = append(stock, "in")
	}
	if v := normalizeStockStatus(stock); v != "" {
		q.Set("stock_status", v)
	}
	if v := normalizeLifecycle(o.lifecycle); v != "" {
		q.Set("lifecycle_status", v)
	}

	words := strings.Fields(query)
	interpret := !o.literal && len(words) > 0

	// Category resolution also decides whether parameter columns are available:
	// the server only attaches them when a category filter is present.
	var category *Category
	var filters []*paramFilter
	var tq textQuery
	if o.category != "" || len(o.params) > 0 || interpret {
		rd, err := ap.loadRefData(ctx)
		if err != nil {
			return nil, err
		}
		if o.category != "" {
			category, err = rd.resolveCategory(o.category)
			if err != nil {
				return nil, err
			}
		}
		specs := splitParamSpecs(o.params)
		if interpret {
			valueParam := ""
			if category != nil {
				valueParam, _, _ = rd.effectiveProfile(category)
			}
			tq, err = interpretQuery(words, valueParam, pkg != "")
			if err != nil {
				return nil, err
			}
			words = tq.Text
			if tq.interpreted() {
				fmt.Fprintf(os.Stderr, "pt: read %q as %s (--literal to search the words as text)\n",
					query, tq.describe())
			}
			if tq.CategorySlug != "" && category == nil {
				if c, err := rd.resolveCategory(tq.CategorySlug); err == nil {
					category = c
				} else {
					fmt.Fprintf(os.Stderr, "pt: warning: no %s category on this server, so not filtering by one\n",
						tq.CategorySlug)
				}
			}
			if tq.Package != "" {
				pkg = tq.Package
			}
			for _, p := range tq.Params {
				if rd.paramBySlug(p.Slug) == nil {
					// A registry without the parameter cannot filter by it; the
					// word still narrows as text rather than vanishing.
					fmt.Fprintf(os.Stderr, "pt: warning: no %s parameter on this server, searching %q as text\n",
						p.Slug, p.Raw)
					words = append(words, p.Raw)
					continue
				}
				specs = append(specs, p.Slug+"="+p.Raw)
			}
		}
		if category != nil {
			q.Set("category_id", strconv.FormatInt(int64(category.ID), 10))
		}
		for _, spec := range specs {
			f, err := parseParamSpec(spec, rd, o.tolerance)
			if err != nil {
				return nil, err
			}
			f.apply(q)
			if warn := f.rangeCaveat(); warn != "" {
				fmt.Fprintf(os.Stderr, "pt: warning: %s\n", warn)
			}
			filters = append(filters, f)
		}
	}
	if len(words) > 0 {
		q.Set("q", strings.Join(words, " "))
	}
	if pkg != "" {
		q.Set("package", pkg)
	}

	if o.location != "" {
		locID, _, err := ap.resolveLocation(ctx, teamID, o.location)
		if err != nil {
			return nil, err
		}
		q.Set("storage_location_id", locID)
	}

	return &partQuery{q: q, category: category, filters: filters, tq: tq, pkg: pkg}, nil
}

// searchFooter summarises what was shown and, crucially, what a bare --param
// value actually became — a band, not an exact match.
func searchFooter(shown int, total int64, category *Category, filters []*paramFilter, pkg string) string {
	var b strings.Builder
	if int64(shown) < total {
		fmt.Fprintf(&b, "%d of %d parts", shown, total)
	} else {
		fmt.Fprintf(&b, "%d part%s", shown, plural(shown))
	}
	if ap.teamName != "" {
		fmt.Fprintf(&b, " · team %s", ap.teamName)
	}
	if category != nil {
		fmt.Fprintf(&b, " · %s", category.DisplayName)
	}
	if pkg != "" {
		fmt.Fprintf(&b, " · package %s", pkg)
	}
	for _, f := range filters {
		fmt.Fprintf(&b, " · %s", f.describe())
	}
	return b.String()
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// splitParamSpecs splits repeated --param flags. Unlike other list flags it does
// not split on commas, because enum filters legitimately contain them
// (mounting=SMD,THT is one filter with two values).
func splitParamSpecs(vals []string) []string {
	var out []string
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// normalizeStockStatus maps friendly names onto the server's stock_status set.
func normalizeStockStatus(vals []string) string {
	var out []string
	for _, v := range splitList(vals) {
		switch strings.ToLower(v) {
		case "in", "in_stock", "in-stock":
			out = append(out, "in_stock")
		case "low", "low_stock", "low-stock":
			out = append(out, "low_stock")
		case "out", "out_of_stock", "out-of-stock", "empty":
			out = append(out, "out_of_stock")
		case "untracked", "not_tracked", "not-tracked":
			out = append(out, "not_tracked")
		default:
			out = append(out, v)
		}
	}
	return strings.Join(out, ",")
}

// normalizeLifecycle maps friendly names onto the lifecycle enum.
func normalizeLifecycle(vals []string) string {
	var out []string
	for _, v := range splitList(vals) {
		switch strings.ToLower(v) {
		case "nla", "no-longer-available":
			out = append(out, "no_longer_available")
		default:
			out = append(out, strings.ToLower(strings.ReplaceAll(v, "-", "_")))
		}
	}
	return strings.Join(out, ",")
}

// sortItems orders the fetched rows client-side. The parts endpoint always
// sorts by MPN, so any other order has to happen here.
func sortItems(items []PartListItem, spec string) error {
	key, dir, _ := strings.Cut(spec, ":")
	descending := strings.EqualFold(dir, "desc")
	col, ok := lookupColumn(strings.ToLower(strings.TrimSpace(key)), partColumns)
	if !ok {
		return exitErrf(ExitUsage, "unknown sort field %q — available: %s", key, availableFields(partColumns))
	}

	// Numeric columns must not sort lexically: 9 belongs after 100.
	numeric := map[string]func(PartListItem) *int32{
		"stock":   func(p PartListItem) *int32 { return p.QuantityOnHand },
		"min":     func(p PartListItem) *int32 { return p.MinimumStockQuantity },
		"reorder": func(p PartListItem) *int32 { return p.ReorderQuantity },
	}
	if get, isNum := numeric[col.Key]; isNum {
		sort.SliceStable(items, func(i, j int) bool {
			a, b := get(items[i]), get(items[j])
			switch {
			case a == nil && b == nil:
				return false
			case a == nil: // absent values sort last regardless of direction
				return false
			case b == nil:
				return true
			}
			if descending {
				return *a > *b
			}
			return *a < *b
		})
		return nil
	}

	sort.SliceStable(items, func(i, j int) bool {
		a, b := col.Value(items[i]), col.Value(items[j])
		if descending {
			return a > b
		}
		return a < b
	})
	return nil
}

// addPartFilterFlags registers the flags that narrow a parts search — the ones
// that become GET /parts query parameters, as opposed to how rows are shown.
// Every command that acts on "the parts matching a search" takes them.
func addPartFilterFlags(f *pflag.FlagSet, o *searchOptions) {
	f.StringVar(&o.mpn, "mpn", "", "exact MPN match")
	f.StringVarP(&o.category, "category", "c", "", "category by name, slug or id")
	f.StringVarP(&o.pkg, "package", "p", "", "package / footprint (exact)")
	f.StringArrayVar(&o.params, "param", nil,
		"parameter filter, repeatable: slug=10k | slug=9k..11k | slug='>=10k' | slug=A,B")
	f.Float64Var(&o.tolerance, "param-tolerance", defaultParamTolerancePct,
		"percent band applied to a bare --param value (0 for exact)")
	f.StringSliceVar(&o.stock, "stock", nil, "stock state: in, low, out, untracked")
	f.StringSliceVar(&o.lifecycle, "lifecycle", nil,
		"lifecycle: active, nrnd, obsolete, deprecated, nla")
	f.StringVar(&o.scope, "scope", "", "part scope: global or team")
	f.StringVarP(&o.location, "location", "l", "", "storage location by label or id (includes descendants)")
	f.BoolVar(&o.inStock, "in-stock", false, "only parts you hold (same as --stock in)")
	f.BoolVar(&o.literal, "literal", false, "search the words as text; do not read values, units or packages")
}

func init() {
	f := searchCmd.Flags()
	addPartFilterFlags(f, &searchFlags)
	f.StringSliceVar(&searchFlags.fields, "fields", nil,
		"columns to show, in order (default "+strings.Join(defaultPartFields, ",")+")")
	f.StringSliceVar(&searchFlags.showParams, "params", nil,
		"add parameter columns; bare adds all, or name a subset (needs --category)")
	f.IntVar(&searchFlags.limit, "limit", 50, "maximum rows to fetch (server caps a page at 200)")
	f.IntVar(&searchFlags.offset, "offset", 0, "row offset to start from")
	f.BoolVar(&searchFlags.all, "all", false, "fetch every matching page")
	f.StringVar(&searchFlags.sortBy, "sort", "", "sort fetched rows by a field, e.g. stock:desc")
	f.BoolVar(&searchFlags.wide, "wide", false, "do not truncate the description column")

	// `--params` with no value means "every parameter in the result set".
	f.Lookup("params").NoOptDefVal = " "
	searchCmd.PreRun = func(cmd *cobra.Command, args []string) {
		if cmd.Flags().Changed("params") {
			searchFlags.withParams = true
			searchFlags.showParams = splitList(searchFlags.showParams)
		}
	}
}
