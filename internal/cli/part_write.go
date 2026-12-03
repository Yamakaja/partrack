package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Yamakaja/partrack/internal/paramparse"
)

// Part editing: `pt part set|alias|param|history|regenerate-name`.
//
// Every part write is sent with ?team_id=: a global part is edited on behalf of
// a team (member+ there), and that team is who the edit history names. Writes
// print the part as `pt show` would — the identity for `set`, the parameters for
// `param` — after re-reading it, so the output is what the server now holds.

var partSetF struct {
	mpn, mfr, short, desc, category, pkg, datasheet, lifecycle string
	keepOldMPN                                                 bool
}

var partParamF struct {
	rm  []string
	yes bool
}

var partAliasF struct{ yes bool }

// lifecycleStatuses is the lifecycle_status enum.
var lifecycleStatuses = []string{"active", "nrnd", "obsolete", "deprecated", "no_longer_available"}

var partCmd = &cobra.Command{
	Use:   "part",
	Short: "Edit a part: identity, aliases, parameters; read its edit history",
	Long: `Correct what the catalog says about a part. Edits to a global part are shared
with every team, so each one is recorded — ` + "`pt part history`" + ` shows who changed
what, from which team.

  pt part set @1 --desc "10k 1% 0402 thick film"
  pt part set RC0402FR-0710KL --mpn RC0402FR-0710KL-X --keep-old-mpn
  pt part alias LM358DR add LM358-DR
  pt part param @2 tolerance=1% power_rating=1/16W
  pt part history @2
  pt part regenerate-name @3`,
	Args: usageArgs(cobra.NoArgs),
	RunE: func(cmd *cobra.Command, args []string) error { return cmd.Help() },
}

var partSetCmd = &cobra.Command{
	Use:   "set <part> [--mpn --mfr --short --desc --category --package --datasheet --lifecycle]",
	Short: "Change a part's MPN, manufacturer, description, category, package, datasheet or lifecycle",
	Long: `Change a part's identity and catalog fields. Only the flags you pass change; an
empty value ('') clears a field. A part must keep an MPN or a description.

Fields you change are pinned: a later distributor enrichment will not overwrite
them. Lifecycle is the exception — it follows the distributor again on the next
enrichment.

Renaming onto an MPN and manufacturer another part already has is refused (exit
1) and the other part is printed, addressable as @1. --keep-old-mpn keeps the
previous MPN as an alias, so BOMs and scans naming it still find the part.

  pt part set @1 --desc "10k 1% 0402 thick film" --package 0402
  pt part set LM358DR --mpn LM358DRG4 --keep-old-mpn
  pt part set @1 --short ''                 # clear the short description
  pt part set @1 --category "Chip Resistor - Surface Mount"
  pt part set @1 --lifecycle nrnd`,
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runPartSet(cmd, args[0])
	},
}

var partAliasCmd = &cobra.Command{
	Use:   "alias <part> [add <alias>… | rm <alias>… --yes]",
	Short: "List, add or remove a part's alternative part numbers",
	Long: `A part's aliases are the other numbers it is known by. BOM import and the
scanner fall back to an exact alias when no MPN matches. Aliases you add are
yours to edit; distributor aliases are replaced on each enrichment and cannot be
removed here.

  pt part alias LM358DR                  # list, with where each came from
  pt part alias LM358DR add LM358-DR LM358DRE4
  pt part alias LM358DR rm LM358-DR --yes`,
	Args: usageArgs(cobra.MinimumNArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runPartAlias(cmd.Context(), args)
	},
}

var partParamCmd = &cobra.Command{
	Use:   "param <part> [name=value…] [--rm name… --yes]",
	Short: "Set or remove a part's own parameter values",
	Long: `Set a parameter on a part by hand. A value you set wins over every
distributor's. Name a parameter by its slug (` + "`pt filters`" + `), its display name, or the
name it already has on the part; the value is read with the same SI grammar as
--param (10k, 4k7, 100n, 1/16W, 1%), so it takes part in value search.

A name the parameter registry does not know is stored as free text: shown, but
never matched by a filter. Removing a value (--rm, which needs --yes) reverts
the part to the distributor's value, if it has one.

  pt part param @1                       # list
  pt part param @1 resistance=10k tolerance=1%
  pt part param @1 --rm tolerance --yes`,
	Args: usageArgs(cobra.MinimumNArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runPartParam(cmd.Context(), args[0], args[1:])
	},
}

var partHistoryCmd = &cobra.Command{
	Use:   "history <part>",
	Short: "Who edited a part, when, from which team, and what changed",
	Long: `Every manual edit to a part — identity fields, aliases, parameters — newest
first, across every team (a global part is shared; its history is too).

  pt part history @1
  pt part history LM358DR --format json`,
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runPartHistory(cmd.Context(), args[0])
	},
}

var partRegenerateCmd = &cobra.Command{
	Use:   "regenerate-name <part>",
	Short: "Rebuild a generic part's MPN and description from its parameters",
	Long: `A generic part (no MPN, or manufacturer "Generic") is named from its
category, package and parameters when it is created. After changing those, this
names it again.

  pt part param @1 resistance=4k7
  pt part regenerate-name @1`,
	Args: usageArgs(cobra.ExactArgs(1)),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runPartRegenerate(cmd.Context(), args[0])
	},
}

// partAPI is a part-edit endpoint, always naming the acting team.
func partAPI(partID, teamID, suffix string) string {
	return "/parts/" + partID + suffix + "?team_id=" + url.QueryEscape(teamID)
}

func runPartSet(cmd *cobra.Command, ref string) error {
	ctx := cmd.Context()
	f := cmd.Flags()
	body := map[string]any{}
	text := func(flag, key, val string) {
		if !f.Changed(flag) {
			return
		}
		if v := strings.TrimSpace(val); v != "" {
			body[key] = v
		} else {
			body[key] = nil
		}
	}
	text("mpn", "mpn", partSetF.mpn)
	text("mfr", "manufacturer", partSetF.mfr)
	text("short", "short_description", partSetF.short)
	text("desc", "description", partSetF.desc)
	text("package", "package", partSetF.pkg)
	text("datasheet", "datasheet_url", partSetF.datasheet)
	if f.Changed("lifecycle") {
		v := normalizeLifecycle([]string{partSetF.lifecycle})
		if v == "" {
			return exitErrf(ExitUsage, "--lifecycle cannot be cleared — one of: %s", strings.Join(lifecycleStatuses, ", "))
		}
		if !contains(lifecycleStatuses, v) {
			return exitErrf(ExitUsage, "unknown lifecycle %q — one of: %s", partSetF.lifecycle, strings.Join(lifecycleStatuses, ", "))
		}
		body["lifecycle_status"] = v
	}
	if f.Changed("category") {
		if strings.TrimSpace(partSetF.category) == "" {
			body["category_id"] = nil
		} else {
			rd, err := ap.loadRefData(ctx)
			if err != nil {
				return err
			}
			c, err := rd.resolveCategory(partSetF.category)
			if err != nil {
				return err
			}
			body["category_id"] = c.ID
		}
	}
	if partSetF.keepOldMPN {
		if !f.Changed("mpn") {
			return exitErrf(ExitUsage, "--keep-old-mpn goes with --mpn: it keeps the MPN being replaced as an alias")
		}
		body["keep_old_mpn_as_alias"] = true
	}
	if len(body) == 0 {
		return exitErrf(ExitUsage,
			"nothing to change — pass --mpn, --mfr, --short, --desc, --category, --package, --datasheet or --lifecycle")
	}

	detail, teamID, err := ap.resolveAndFetch(ctx, ref)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	if err := client.Patch(ctx, partAPI(detail.ID, teamID, ""), body, nil); err != nil {
		return partWriteError(teamID, err)
	}
	return printPartAfterWrite(ctx, detail.ID, teamID, "identity")
}

// partWriteError turns the part-edit refusals into messages that say what to
// do. A PART_EXISTS clash makes the other part the @N set, so it can be looked
// at straight away.
func partWriteError(teamID string, err error) error {
	if apiErr, code := apiErrorCode(err, http.StatusConflict); code == "PART_EXISTS" {
		var body struct {
			ExistingPart *struct {
				ID           string  `json:"id"`
				Mpn          *string `json:"mpn"`
				Manufacturer *string `json:"manufacturer"`
				Description  *string `json:"description"`
				Label        string  `json:"label"`
			} `json:"existing_part"`
		}
		_ = json.Unmarshal(apiErr.Body, &body)
		if ep := body.ExistingPart; ep != nil {
			ap.saveResults(teamID, kindPart, []Ref{identOf(ep.ID, ep.Mpn, ep.Manufacturer)})
			return exitErrf(ExitFailure,
				"another part already has that MPN and manufacturer — nothing was changed:\n  @1  %s  %s  %s  %s\n"+
					"`pt show @1` to look at it",
				shortID(ep.ID), strOr(ep.Mpn, ep.Label), strOr(ep.Manufacturer, dash), truncate(strOr(ep.Description, ""), 40))
		}
		return exitErrf(ExitFailure, "another part already has that MPN and manufacturer — nothing was changed")
	}
	if _, code := apiErrorCode(err, http.StatusBadRequest); code == "PART_IDENTITY_REQUIRED" {
		return exitErrf(ExitFailure,
			"a part needs an MPN or a description, and this edit would leave it with neither — set one in the same command")
	}
	return err
}

// printPartAfterWrite re-reads the part and prints the named sections of its
// dossier, or the whole part as JSON — the same `{"part": …}` `pt show` emits.
func printPartAfterWrite(ctx context.Context, partID, teamID string, sections ...string) error {
	detail, err := ap.fetchPart(ctx, partID, teamID)
	if err != nil {
		return err
	}
	if ap.format == FormatJSON {
		return writeJSON(ap.out, map[string]any{"part": detail})
	}
	for _, s := range sections {
		switch s {
		case "identity":
			printIdentity(detail, nil)
		case "params":
			printPartHeading(detail)
			if len(detail.Parameters.UserSpecified)+len(detail.Parameters.DistributorSourced) == 0 {
				fmt.Fprintln(ap.out, "No parameters.")
			}
			printParameters(detail)
		}
	}
	return nil
}

// printPartHeading is the one-line "which part" above a section printed alone.
func printPartHeading(p *PartDetail) {
	fmt.Fprintf(ap.out, "%s  %s  %s\n", displayName(p), strOr(p.Manufacturer, dash), shortID(p.ID))
}

// --- Aliases ---------------------------------------------------------------------

// partAlias is one alias with its provenance, for listing and JSON.
type partAlias struct {
	Alias  string `json:"alias"`
	Source string `json:"source"`
}

// splitAliases separates a part's aliases by source. The detail carries every
// alias plus the user-added subset; the rest came from a distributor.
func splitAliases(p *PartDetail) []partAlias {
	user := map[string]bool{}
	var out []partAlias
	for _, a := range p.UserAliases {
		user[a] = true
		out = append(out, partAlias{a, "user"})
	}
	for _, a := range p.Aliases {
		if !user[a] {
			out = append(out, partAlias{a, "distributor"})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Source != out[j].Source {
			return out[i].Source == "user"
		}
		return out[i].Alias < out[j].Alias
	})
	return out
}

func runPartAlias(ctx context.Context, args []string) error {
	ref := args[0]
	verb := ""
	if len(args) > 1 {
		verb = strings.ToLower(args[1])
		if verb != "add" && verb != "rm" {
			return exitErrf(ExitUsage, "expected `add` or `rm` after the part, not %q", args[1])
		}
		if len(args) < 3 {
			return exitErrf(ExitUsage, "name the aliases to %s: pt part alias %s %s <alias>…", verb, ref, verb)
		}
	}
	detail, teamID, err := ap.resolveAndFetch(ctx, ref)
	if err != nil {
		return err
	}
	if verb == "" {
		return printAliases(detail)
	}

	current := append([]string(nil), detail.UserAliases...)
	all := map[string]string{}
	for _, a := range splitAliases(detail) {
		all[a.Alias] = a.Source
	}
	next := current
	switch verb {
	case "add":
		for _, a := range args[2:] {
			a = strings.TrimSpace(a)
			switch {
			case a == "":
				continue
			case detail.Mpn != nil && a == *detail.Mpn:
				note("%s is the part's own MPN — not added as an alias", a)
			case all[a] != "":
				note("%s is already an alias (%s)", a, all[a])
			default:
				next = append(next, a)
				all[a] = "user"
			}
		}
		if len(next) == len(current) {
			return printAliases(detail)
		}
	case "rm":
		drop := map[string]bool{}
		for _, a := range args[2:] {
			a = strings.TrimSpace(a)
			switch all[a] {
			case "user":
				drop[a] = true
			case "distributor":
				return exitErrf(ExitUsage,
					"%s comes from a distributor and is replaced on each enrichment — only aliases added by hand can be removed", a)
			default:
				return exitErrf(ExitNotFound, "%s is not an alias of %s — `pt part alias %s` lists them", a, displayName(detail), ref)
			}
		}
		var names []string
		next = nil
		for _, a := range current {
			if drop[a] {
				names = append(names, a)
			} else {
				next = append(next, a)
			}
		}
		if err := confirmed(partAliasF.yes, fmt.Sprintf("remove alias%s %s from %s",
			pluralES(len(names)), strings.Join(names, ", "), displayName(detail))); err != nil {
			return err
		}
	}
	if next == nil {
		next = []string{}
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	if err := client.Patch(ctx, partAPI(detail.ID, teamID, ""), map[string]any{"user_aliases": next}, nil); err != nil {
		return partWriteError(teamID, err)
	}
	updated, err := ap.fetchPart(ctx, detail.ID, teamID)
	if err != nil {
		return err
	}
	return printAliases(updated)
}

func printAliases(p *PartDetail) error {
	aliases := splitAliases(p)
	if ap.format == FormatJSON {
		if aliases == nil {
			aliases = []partAlias{}
		}
		return writeJSON(ap.out, map[string]any{"part": p, "aliases": aliases})
	}
	printPartHeading(p)
	if len(aliases) == 0 {
		fmt.Fprintln(ap.out, "No aliases.")
		return nil
	}
	rows := make([][]string, len(aliases))
	for i, a := range aliases {
		rows[i] = []string{a.Alias, a.Source}
	}
	writeTable(ap.out, []string{"ALIAS", "SOURCE"}, rows)
	return nil
}

// --- Parameters ------------------------------------------------------------------

// paramMatches reports whether a parameter on the part answers to name: its own
// name, its registry slug or its registry display name.
func paramMatches(p PartParameter, name string) bool {
	return strings.EqualFold(p.Name, name) ||
		(p.ParameterSlug != nil && strings.EqualFold(*p.ParameterSlug, name)) ||
		(p.ParameterDisplayName != nil && strings.EqualFold(*p.ParameterDisplayName, name)) ||
		(p.ParameterSlug != nil && strings.EqualFold(strings.ReplaceAll(*p.ParameterSlug, "_", " "), name))
}

// paramSet is one name=value to send, with the name already chosen.
type paramSet struct {
	name, value string
}

func runPartParam(ctx context.Context, ref string, specs []string) error {
	rmNames := splitParamSpecs(partParamF.rm)
	for _, s := range specs {
		if name, _, ok := strings.Cut(s, "="); !ok || strings.TrimSpace(name) == "" {
			return exitErrf(ExitUsage, "expected name=value, not %q", s)
		}
	}
	detail, teamID, err := ap.resolveAndFetch(ctx, ref)
	if err != nil {
		return err
	}
	if len(specs) == 0 && len(rmNames) == 0 {
		return printPartAfterWrite(ctx, detail.ID, teamID, "params")
	}

	var rd *refData
	registry := func() (*refData, error) {
		if rd == nil {
			var err error
			if rd, err = ap.loadRefData(ctx); err != nil {
				return nil, err
			}
		}
		return rd, nil
	}

	sets := make([]paramSet, 0, len(specs))
	for _, s := range specs {
		name, value, _ := strings.Cut(s, "=")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if value == "" {
			return exitErrf(ExitUsage, "%s has no value — to remove a value use --rm %s --yes", name, name)
		}
		set, valueType, err := chooseParamName(detail, name, registry)
		if err != nil {
			return err
		}
		set.value = value
		if valueType == "numeric" || valueType == "range" {
			if paramparse.Parse(value, valueType).Value == nil {
				note("warning: %s=%s does not read as a number, so value filters will not match it", name, value)
			}
		}
		sets = append(sets, set)
	}

	var removals []PartParameter
	var removedNames []string
	for _, name := range rmNames {
		var found *PartParameter
		for i := range detail.Parameters.UserSpecified {
			if paramMatches(detail.Parameters.UserSpecified[i].PartParameter, name) {
				found = &detail.Parameters.UserSpecified[i].PartParameter
				break
			}
		}
		if found == nil {
			for _, d := range detail.Parameters.DistributorSourced {
				if paramMatches(d.PartParameter, name) {
					return exitErrf(ExitUsage,
						"%s on %s comes from %s — only values set by hand can be removed",
						name, displayName(detail), strOr(d.SourceDistributorName, "a distributor"))
				}
			}
			return exitErrf(ExitNotFound, "%s has no parameter %q — `pt part param %s` lists them", displayName(detail), name, ref)
		}
		removals = append(removals, *found)
		removedNames = append(removedNames, found.Name)
	}
	if len(removals) > 0 {
		if err := confirmed(partParamF.yes, fmt.Sprintf("remove %s from %s",
			strings.Join(removedNames, ", "), displayName(detail))); err != nil {
			return err
		}
	}

	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	for _, s := range sets {
		if err := client.Post(ctx, partAPI(detail.ID, teamID, "/parameters"),
			map[string]any{"name": s.name, "value": s.value}, nil); err != nil {
			return err
		}
	}
	for _, p := range removals {
		if err := client.Delete(ctx, partAPI(detail.ID, teamID, "/parameters/"+p.ID)); err != nil {
			return err
		}
	}
	return printPartAfterWrite(ctx, detail.ID, teamID, "params")
}

// chooseParamName picks the name a user value is stored under, and returns the
// parameter's value type when it is known. The server maps a user value onto
// the registry by the name it is given — inheriting the mapping of a
// distributor parameter of the same name, else matching a slug or display name
// — so the name decides whether the value can be filtered on:
//
//  1. a parameter already on the part (by its name, slug or display name):
//     reuse its name, so an override replaces that row's value and inherits
//     its mapping;
//  2. a registry parameter: its display name, which the server maps;
//  3. anything else: the name as typed, stored as free text — said on stderr.
func chooseParamName(p *PartDetail, name string, registry func() (*refData, error)) (paramSet, string, error) {
	rd, err := registry()
	if err != nil {
		return paramSet{}, "", err
	}
	valueTypeOf := func(id *int32) string {
		if id == nil {
			return ""
		}
		for _, d := range rd.Params {
			if d.ID == *id {
				return d.ValueType
			}
		}
		return ""
	}
	for _, u := range p.Parameters.UserSpecified {
		if paramMatches(u.PartParameter, name) {
			return paramSet{name: u.Name}, valueTypeOf(u.ParameterID), nil
		}
	}
	for _, d := range p.Parameters.DistributorSourced {
		if paramMatches(d.PartParameter, name) {
			return paramSet{name: d.Name}, valueTypeOf(d.ParameterID), nil
		}
	}
	if def := rd.paramBySlug(name); def != nil {
		return paramSet{name: def.DisplayName}, def.ValueType, nil
	}
	note("%q is not in the parameter registry — stored as free text, which is shown but never matched by a filter", name)
	return paramSet{name: name}, "", nil
}

// --- History ---------------------------------------------------------------------

func runPartHistory(ctx context.Context, ref string) error {
	detail, _, err := ap.resolveAndFetch(ctx, ref)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	var hist PartHistory
	if err := client.Get(ctx, "/parts/"+detail.ID+"/history", nil, &hist); err != nil {
		return err
	}
	if ap.format == FormatJSON {
		if hist.Items == nil {
			hist.Items = []PartEditEvent{}
		}
		return writeJSON(ap.out, map[string]any{"part_id": detail.ID, "items": hist.Items})
	}
	printPartHeading(detail)
	if len(hist.Items) == 0 {
		fmt.Fprintln(ap.out, "No edits recorded.")
		return nil
	}
	for _, ev := range hist.Items {
		team := "no team"
		if ev.TeamName != nil && *ev.TeamName != "" {
			team = *ev.TeamName
		}
		summary := strOr(ev.Summary, ev.Action)
		fmt.Fprintf(ap.out, "\n%s  %s · %s\n  %s\n", historyTime(ev.CreatedAt), strOr(ev.ActorLabel, "someone"), team, summary)
		fields := make([]string, 0, len(ev.Diff))
		for k := range ev.Diff {
			fields = append(fields, k)
		}
		sort.Slice(fields, func(i, j int) bool { return diffOrder(fields[i]) < diffOrder(fields[j]) })
		var rows [][]string
		for _, k := range fields {
			d := ev.Diff[k]
			rows = append(rows, []string{"   ", k, diffValue(d[0]), "→", diffValue(d[1])})
		}
		if len(rows) > 0 {
			writeTable(ap.out, nil, rows)
		}
	}
	return nil
}

// historyFieldOrder lists diff fields the way a part reads, top to bottom.
var historyFieldOrder = []string{
	"mpn", "manufacturer", "short_description", "description", "category", "package",
	"datasheet_url", "lifecycle_status", "preferred_parameter_source_id", "aliases",
}

func diffOrder(field string) int {
	for i, f := range historyFieldOrder {
		if f == field {
			return i
		}
	}
	return len(historyFieldOrder)
}

// diffValue renders one side of a field diff: absent as —, a list joined.
func diffValue(v any) string {
	switch x := v.(type) {
	case nil:
		return dash
	case string:
		if x == "" {
			return dash
		}
		return x
	case []any:
		if len(x) == 0 {
			return dash
		}
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = fmt.Sprint(e)
		}
		return strings.Join(parts, ", ")
	default:
		return fmt.Sprint(x)
	}
}

// historyTime shows an edit's time to the minute, in local time.
func historyTime(ts string) string {
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return ts
	}
	return t.Local().Format("2006-01-02 15:04")
}

// --- Regenerate ------------------------------------------------------------------

func runPartRegenerate(ctx context.Context, ref string) error {
	detail, teamID, err := ap.resolveAndFetch(ctx, ref)
	if err != nil {
		return err
	}
	client, err := ap.requireAuthedClient()
	if err != nil {
		return err
	}
	var updated PartDetail
	if err := client.Post(ctx, partAPI(detail.ID, teamID, "/regenerate-name"), nil, &updated); err != nil {
		if _, code := apiErrorCode(err, http.StatusBadRequest); code == "NOT_GENERIC" {
			return exitErrf(ExitFailure,
				"%s is not a generic part — only parts with no MPN, or made by \"Generic\", and with a category are named from their parameters (`pt part set` renames any part)",
				displayName(detail))
		}
		return partWriteError(teamID, err)
	}
	if strOr(updated.Mpn, "") == strOr(detail.Mpn, "") && strOr(updated.Description, "") == strOr(detail.Description, "") {
		note("the name is already what the parameters give — nothing changed")
	}
	return printPartAfterWrite(ctx, detail.ID, teamID, "identity")
}

func init() {
	sf := partSetCmd.Flags()
	sf.StringVar(&partSetF.mpn, "mpn", "", "new MPN ('' clears it)")
	sf.StringVar(&partSetF.mfr, "mfr", "", "new manufacturer ('' clears it)")
	sf.StringVar(&partSetF.short, "short", "", "new short description ('' clears it)")
	sf.StringVar(&partSetF.desc, "desc", "", "new description ('' clears it)")
	sf.StringVar(&partSetF.category, "category", "", "category by name, slug or id ('' clears it)")
	sf.StringVar(&partSetF.pkg, "package", "", "package / footprint ('' clears it)")
	sf.StringVar(&partSetF.datasheet, "datasheet", "", "datasheet URL ('' clears it)")
	sf.StringVar(&partSetF.lifecycle, "lifecycle", "", "active, nrnd, obsolete, deprecated or nla")
	sf.BoolVar(&partSetF.keepOldMPN, "keep-old-mpn", false, "with --mpn: keep the replaced MPN as an alias")

	partParamCmd.Flags().StringArrayVar(&partParamF.rm, "rm", nil, "remove a value set by hand (repeatable; needs --yes)")
	addYesFlag(partParamCmd, &partParamF.yes)
	addYesFlag(partAliasCmd, &partAliasF.yes)

	partCmd.AddCommand(partSetCmd, partAliasCmd, partParamCmd, partHistoryCmd, partRegenerateCmd)
}
