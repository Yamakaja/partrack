package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Yamakaja/partrack/internal/activity"
	"github.com/Yamakaja/partrack/internal/apitypes"
	dbgen "github.com/Yamakaja/partrack/internal/db/gen"
	"github.com/Yamakaja/partrack/internal/objectref"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// Part editing: PATCH /parts/{partId}, the generic-part name regeneration, and the
// cross-team edit history the part page shows.
//
// The safeguard on shared (global) parts is traceability, not locking: anyone who
// may work with a part may correct it (requirePartEdit), and every change is
// recorded as a part.updated activity with a field diff, readable on the part
// page by everyone who can see the part.

// Alias provenance (part_aliases.source).
const (
	aliasSourceUser        = "user"
	aliasSourceDistributor = "distributor"
)

// Part-edit activity actions. These — and only these — are what
// GET /parts/{partId}/history exposes across teams.
const (
	actionPartUpdated          = "part.updated"
	actionPartParameterSet     = "part.parameter_set"
	actionPartParameterRemoved = "part.parameter_removed"
)

var partEditActions = []string{actionPartUpdated, actionPartParameterSet, actionPartParameterRemoved}

// Field names used in diffs and in parts.user_edited_fields. The protectable set
// is what SetPartEnriched consults; category has its own category_source.
// lifecycle_status is deliberately absent: it follows the distributor, so a
// manual lifecycle edit stands only until the next enrichment reports one.
var protectableFields = map[string]bool{
	"mpn": true, "manufacturer": true, "short_description": true, "description": true,
	"package": true, "datasheet_url": true,
}

// fieldLabels gives the human wording for the "fields" summary of an edit.
var fieldLabels = map[string]string{
	"mpn":                           "MPN",
	"manufacturer":                  "manufacturer",
	"short_description":             "short description",
	"description":                   "description",
	"category":                      "category",
	"package":                       "package",
	"datasheet_url":                 "datasheet",
	"lifecycle_status":              "lifecycle",
	"preferred_parameter_source_id": "preferred parameter source",
	"aliases":                       "aliases",
}

// fieldOrder fixes the order fields are listed in a summary.
var fieldOrder = []string{
	"mpn", "manufacturer", "short_description", "description", "category", "package",
	"datasheet_url", "lifecycle_status", "preferred_parameter_source_id", "aliases",
}

var validLifecycle = map[string]bool{
	"active": true, "nrnd": true, "obsolete": true, "deprecated": true, "no_longer_available": true,
}

// optString is a JSON string field that distinguishes "absent" (set=false, keep)
// from null or "" (set=true, val=nil, clear) and a value (trimmed).
type optString struct {
	set bool
	val *string
}

func (o *optString) UnmarshalJSON(b []byte) error {
	o.set = true
	if string(b) == "null" {
		o.val = nil
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	if s = strings.TrimSpace(s); s != "" {
		o.val = &s
	} else {
		o.val = nil
	}
	return nil
}

// optInt32 is optString for an integer id.
type optInt32 struct {
	set bool
	val *int32
}

func (o *optInt32) UnmarshalJSON(b []byte) error {
	o.set = true
	if string(b) == "null" {
		o.val = nil
		return nil
	}
	var v int32
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	o.val = &v
	return nil
}

// partEditRequest is the PATCH /parts/{partId} body. Every field is optional;
// null (or "") clears an optional field.
type partEditRequest struct {
	Mpn                        optString `json:"mpn"`
	Manufacturer               optString `json:"manufacturer"`
	ShortDescription           optString `json:"short_description"`
	Description                optString `json:"description"`
	Category                   optString `json:"category"` // legacy free text
	CategoryID                 optInt32  `json:"category_id"`
	Package                    optString `json:"package"`
	DatasheetURL               optString `json:"datasheet_url"`
	LifecycleStatus            optString `json:"lifecycle_status"`
	PreferredParameterSourceID optString `json:"preferred_parameter_source_id"`
	// UserAliases, when present, replaces the part's user-sourced aliases.
	// Distributor aliases are read-only (refreshed by enrichment).
	UserAliases *[]string `json:"user_aliases"`
	// KeepOldMPNAsAlias keeps the previous MPN as a user alias on a rename, so
	// BOMs and scans carrying the old number still match.
	KeepOldMPNAsAlias bool `json:"keep_old_mpn_as_alias"`
}

// updateParamsFromPart is the identity of a part as an UpdatePart call that
// would leave it unchanged — the base a request is merged onto.
func updateParamsFromPart(p dbgen.Part) dbgen.UpdatePartParams {
	return dbgen.UpdatePartParams{
		ID:                         p.ID,
		Mpn:                        p.Mpn,
		Manufacturer:               p.Manufacturer,
		ShortDescription:           p.ShortDescription,
		Description:                p.Description,
		Category:                   p.Category,
		CategoryID:                 p.CategoryID,
		CategorySource:             p.CategorySource,
		Package:                    p.Package,
		CanonicalPackage:           p.CanonicalPackage,
		DatasheetUrl:               p.DatasheetUrl,
		LifecycleStatus:            p.LifecycleStatus,
		PreferredParameterSourceID: p.PreferredParameterSourceID,
		UserEditedFields:           p.UserEditedFields,
	}
}

func eqStrPtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func eqInt32Ptr(a, b *int32) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func strOrNilAny(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

func uuidOrNilAny(u pgtype.UUID) any {
	if !u.Valid {
		return nil
	}
	return u.String()
}

// diffPartEdit compares the current part with the proposed update and returns the
// changed fields as field → [old, new]. Category is diffed by id here; the
// caller swaps in display names.
func diffPartEdit(cur dbgen.Part, next dbgen.UpdatePartParams) map[string][2]any {
	d := map[string][2]any{}
	str := func(name string, a, b *string) {
		if !eqStrPtr(a, b) {
			d[name] = [2]any{strOrNilAny(a), strOrNilAny(b)}
		}
	}
	str("mpn", cur.Mpn, next.Mpn)
	str("manufacturer", cur.Manufacturer, next.Manufacturer)
	str("short_description", cur.ShortDescription, next.ShortDescription)
	str("description", cur.Description, next.Description)
	str("package", cur.Package, next.Package)
	str("datasheet_url", cur.DatasheetUrl, next.DatasheetUrl)
	if !eqInt32Ptr(cur.CategoryID, next.CategoryID) || !eqStrPtr(cur.Category, next.Category) {
		var a, b any
		if cur.CategoryID != nil {
			a = *cur.CategoryID
		} else {
			a = strOrNilAny(cur.Category)
		}
		if next.CategoryID != nil {
			b = *next.CategoryID
		} else {
			b = strOrNilAny(next.Category)
		}
		d["category"] = [2]any{a, b}
	}
	if cur.LifecycleStatus != next.LifecycleStatus {
		d["lifecycle_status"] = [2]any{string(cur.LifecycleStatus), string(next.LifecycleStatus)}
	}
	if cur.PreferredParameterSourceID != next.PreferredParameterSourceID {
		d["preferred_parameter_source_id"] = [2]any{uuidOrNilAny(cur.PreferredParameterSourceID), uuidOrNilAny(next.PreferredParameterSourceID)}
	}
	return d
}

// changedFieldsSummary renders the changed fields as "MPN, description".
func changedFieldsSummary(diff map[string][2]any) string {
	var out []string
	for _, f := range fieldOrder {
		if _, ok := diff[f]; ok {
			out = append(out, fieldLabels[f])
		}
	}
	return strings.Join(out, ", ")
}

// categoryDiffNames replaces a category diff's ids with display names, so the
// history reads "Resistors → Capacitors" rather than "12 → 7".
func (h *Handler) categoryDiffNames(ctx context.Context, diff map[string][2]any) {
	c, ok := diff["category"]
	if !ok {
		return
	}
	for i := range c {
		if id, isID := c[i].(int32); isID {
			if cat, err := h.Queries.GetCategory(ctx, id); err == nil {
				c[i] = cat.DisplayName
			}
		}
	}
	diff["category"] = c
}

// writePartExists answers 409 PART_EXISTS naming the part that already holds the
// identity, so the UI can link to it.
func writePartExists(w http.ResponseWriter, clash dbgen.FindPartIdentityClashRow) {
	writeJSON(w, http.StatusConflict, map[string]any{
		"error": "Another part already has this MPN and manufacturer",
		"code":  "PART_EXISTS",
		"existing_part": map[string]any{
			"id":           clash.ID.String(),
			"mpn":          clash.Mpn,
			"manufacturer": clash.Manufacturer,
			"description":  clash.Description,
			"label":        objectref.PartLabel(clash.Mpn, clash.ShortDescription, clash.Description),
		},
	})
}

// findIdentityClash returns the part that would collide with next's (mpn,
// manufacturer) under the parts_*_mpn_mfr_uniq indexes, if any.
func findIdentityClash(ctx context.Context, q *dbgen.Queries, cur dbgen.Part, next dbgen.UpdatePartParams) (dbgen.FindPartIdentityClashRow, bool, error) {
	if next.Mpn == nil || next.Manufacturer == nil {
		return dbgen.FindPartIdentityClashRow{}, false, nil
	}
	row, err := q.FindPartIdentityClash(ctx, dbgen.FindPartIdentityClashParams{
		ExcludeID:    cur.ID,
		Mpn:          next.Mpn,
		Manufacturer: *next.Manufacturer,
		Scope:        cur.Scope,
		TeamID:       cur.TeamID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return dbgen.FindPartIdentityClashRow{}, false, nil
	}
	if err != nil {
		return dbgen.FindPartIdentityClashRow{}, false, err
	}
	return row, true, nil
}

// normalizeAliases trims, de-duplicates and sorts a requested alias list, and
// drops the part's own MPN (an alias equal to the MPN is noise).
func normalizeAliases(in []string, mpn *string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, a := range in {
		a = strings.TrimSpace(a)
		if a == "" || seen[a] || (mpn != nil && a == *mpn) {
			continue
		}
		seen[a] = true
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

// UpdatePart handles PATCH /api/v1/parts/{partId}?team_id=…
//
// Edits a part's identity and catalog fields. Authorization is requirePartEdit
// (team parts: member+ of the owning team; global parts: member+ of the acting
// ?team_id=, or instance admin). Fields given as null/"" are cleared, but a part
// always keeps an MPN or a description. Every identity field the edit changes is
// pinned in user_edited_fields so enrichment won't revert it. A rename onto an
// (mpn, manufacturer) another part already holds is 409 PART_EXISTS.
func (h *Handler) UpdatePart(w http.ResponseWriter, r *http.Request) {
	var partID pgtype.UUID
	if err := partID.Scan(chi.URLParam(r, "partId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid part ID", "BAD_REQUEST")
		return
	}
	_, actingTeam, ok := h.requirePartEdit(w, r, partID)
	if !ok {
		return
	}

	var req partEditRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "BAD_REQUEST")
		return
	}
	if req.LifecycleStatus.set && (req.LifecycleStatus.val == nil || !validLifecycle[*req.LifecycleStatus.val]) {
		writeError(w, http.StatusBadRequest, "lifecycle_status must be one of active, nrnd, obsolete, deprecated, no_longer_available", "BAD_REQUEST")
		return
	}
	var prefSource pgtype.UUID
	if req.PreferredParameterSourceID.set && req.PreferredParameterSourceID.val != nil {
		if err := prefSource.Scan(*req.PreferredParameterSourceID.val); err != nil {
			writeError(w, http.StatusBadRequest, "invalid preferred_parameter_source_id", "BAD_REQUEST")
			return
		}
	}

	ctx := r.Context()
	tx, err := h.DB.Begin(ctx)
	if err != nil {
		serverError(w, r, err)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	qtx := h.Queries.WithTx(tx)

	cur, err := qtx.GetPartForUpdate(ctx, partID)
	if err != nil {
		serverError(w, r, err)
		return
	}

	next := updateParamsFromPart(cur)
	if req.Mpn.set {
		next.Mpn = req.Mpn.val
	}
	if req.Manufacturer.set {
		next.Manufacturer = req.Manufacturer.val
		if next.Manufacturer != nil {
			// Canonical spelling, as imports store it, so matching and the unique
			// index key on the manufacturer's identity, not this spelling.
			canon := h.canonicalManufacturer(*next.Manufacturer)
			next.Manufacturer = &canon
		}
	}
	if req.ShortDescription.set {
		next.ShortDescription = req.ShortDescription.val
	}
	if req.Description.set {
		next.Description = req.Description.val
	}
	if req.Category.set {
		next.Category = req.Category.val
	}
	if req.CategoryID.set {
		next.CategoryID = req.CategoryID.val
		next.CategorySource = "user"
	}
	if req.Package.set {
		next.Package = req.Package.val
		next.CanonicalPackage = canonicalPackagePtr(next.Package)
	}
	if req.DatasheetURL.set {
		next.DatasheetUrl = req.DatasheetURL.val
	}
	if req.LifecycleStatus.set {
		next.LifecycleStatus = dbgen.PartLifecycleStatus(*req.LifecycleStatus.val)
	}
	if req.PreferredParameterSourceID.set {
		next.PreferredParameterSourceID = prefSource
	}

	// A part must stay nameable: MPN or description. Checked when the edit touches
	// either, so an unrelated edit to a legacy anonymous part isn't blocked.
	if (req.Mpn.set || req.Description.set) && next.Mpn == nil && next.Description == nil {
		writeError(w, http.StatusBadRequest, "a part needs an MPN or a description", "PART_IDENTITY_REQUIRED")
		return
	}

	diff := diffPartEdit(cur, next)

	_, mpnChanged := diff["mpn"]
	if _, mfrChanged := diff["manufacturer"]; mpnChanged || mfrChanged {
		clash, found, err := findIdentityClash(ctx, qtx, cur, next)
		if err != nil {
			serverError(w, r, err)
			return
		}
		if found {
			writePartExists(w, clash)
			return
		}
	}

	// Pin every protectable field this edit changed.
	edited := slices.DeleteFunc(slices.Clone(cur.UserEditedFields), func(f string) bool { return !protectableFields[f] })
	for f := range diff {
		if protectableFields[f] && !slices.Contains(edited, f) {
			edited = append(edited, f)
		}
	}
	sort.Strings(edited)
	next.UserEditedFields = edited
	if next.UserEditedFields == nil {
		next.UserEditedFields = []string{}
	}

	updated, err := qtx.UpdatePart(ctx, next)
	if err != nil {
		if isUniqueViolation(err) {
			writeError(w, http.StatusConflict, "another part already has this MPN and manufacturer", "PART_EXISTS")
			return
		}
		serverError(w, r, err)
		return
	}

	// Aliases: keep the old MPN on request, then reconcile the user alias set.
	aliasRows, err := qtx.GetPartAliases(ctx, partID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	oldUser := []string{}
	for _, a := range aliasRows {
		if a.Source == aliasSourceUser {
			oldUser = append(oldUser, a.Alias)
		}
	}
	newUser := slices.Clone(oldUser)
	if req.UserAliases != nil {
		newUser = normalizeAliases(*req.UserAliases, updated.Mpn)
	}
	if mpnChanged && req.KeepOldMPNAsAlias && cur.Mpn != nil {
		if !slices.Contains(newUser, *cur.Mpn) {
			newUser = append(newUser, *cur.Mpn)
			sort.Strings(newUser)
		}
	}
	for _, a := range oldUser {
		if !slices.Contains(newUser, a) {
			if err := qtx.DeleteUserPartAlias(ctx, dbgen.DeleteUserPartAliasParams{PartID: partID, Alias: a}); err != nil {
				serverError(w, r, err)
				return
			}
		}
	}
	for _, a := range newUser {
		if !slices.Contains(oldUser, a) {
			if err := qtx.InsertUserPartAlias(ctx, dbgen.InsertUserPartAliasParams{PartID: partID, Alias: a}); err != nil {
				serverError(w, r, err)
				return
			}
		}
	}
	if !slices.Equal(oldUser, newUser) {
		diff["aliases"] = [2]any{oldUser, newUser}
	}

	if err := tx.Commit(ctx); err != nil {
		if isUniqueViolation(err) {
			writeError(w, http.StatusConflict, "another part already has this MPN and manufacturer", "PART_EXISTS")
			return
		}
		serverError(w, r, err)
		return
	}

	if len(diff) > 0 {
		h.recordPartUpdated(r, updated, actingTeam, diff, "")
	}
	if actingTeam.Valid {
		h.publishEvent(r, "part_changed", actingTeam.String(), map[string]string{"part_id": updated.ID.String()})
	}
	writeJSON(w, http.StatusOK, toPartFullResponse(updated))
}

// recordPartUpdated logs a part.updated activity, attributed to the user and the
// acting team. When an instance admin edits a global part with no team context
// the row is written with no team (activity_log.team_id is nullable): it shows in
// no team feed but still appears in the part's edit history, which is keyed on
// the part, not the team. via names a non-PATCH origin (e.g. "regenerate").
func (h *Handler) recordPartUpdated(r *http.Request, part dbgen.Part, actingTeam pgtype.UUID, diff map[string][2]any, via string) {
	h.categoryDiffNames(r.Context(), diff)
	label := objectref.PartLabel(part.Mpn, part.ShortDescription, part.Description)
	fields := changedFieldsSummary(diff)
	values := map[string]any{"fields": fields}
	if via != "" {
		values["via"] = via
	}
	h.record(r, activity.Event{
		TeamID:  actingTeam,
		Action:  actionPartUpdated,
		Feed:    activity.FeedTeam,
		Subject: &activity.Ref{Type: "part", ID: part.ID.String(), Label: label},
		Values:  values,
		Diff:    diff,
		Summary: "Edited " + label + " (" + fields + ")",
	})
}

// recordPartParamEdit logs a user-parameter add/replace or removal on a part.
func (h *Handler) recordPartParamEdit(r *http.Request, part dbgen.Part, actingTeam pgtype.UUID, action, name, value string) {
	label := objectref.PartLabel(part.Mpn, part.ShortDescription, part.Description)
	summary := "Set parameter " + name + " = " + value + " on " + label
	if action == actionPartParameterRemoved {
		summary = "Removed parameter " + name + " from " + label
	}
	h.record(r, activity.Event{
		TeamID:  actingTeam,
		Action:  action,
		Feed:    activity.FeedTeam,
		Subject: &activity.Ref{Type: "part", ID: part.ID.String(), Label: label},
		Values:  map[string]any{"name": name, "value": value},
		Summary: summary,
	})
}

// isGenericPart reports whether a part is generic/parametric: synthesized
// (manufacturer 'Generic') or, for non-coded categories and legacy rows, MPN-less.
func isGenericPart(p dbgen.Part) bool {
	return p.Mpn == nil || derefStr(p.Manufacturer) == "Generic"
}

// RegeneratePartName handles POST /api/v1/parts/{partId}/regenerate-name?team_id=…
//
// Re-runs generic identity synthesis on a generic part from its current category,
// package and user parameters — the fix after editing a generic's parameters.
// Categories with a generic_code get the GEN-… MPN, description and manufacturer
// 'Generic'; other categories get a description only (MPN stays NULL). A clash
// with another generic's synthesized MPN is 409 PART_EXISTS. The result is logged
// as part.updated (via "regenerate"). Fields are not pinned: they are derived.
func (h *Handler) RegeneratePartName(w http.ResponseWriter, r *http.Request) {
	var partID pgtype.UUID
	if err := partID.Scan(chi.URLParam(r, "partId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid part ID", "BAD_REQUEST")
		return
	}
	_, actingTeam, ok := h.requirePartEdit(w, r, partID)
	if !ok {
		return
	}

	ctx := r.Context()
	tx, err := h.DB.Begin(ctx)
	if err != nil {
		serverError(w, r, err)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	qtx := h.Queries.WithTx(tx)

	cur, err := qtx.GetPartForUpdate(ctx, partID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if !isGenericPart(cur) || cur.CategoryID == nil {
		writeError(w, http.StatusBadRequest, "only generic parts with a category can be renamed from their parameters", "NOT_GENERIC")
		return
	}
	cat, err := qtx.GetCategory(ctx, *cur.CategoryID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	params, err := qtx.ListParameters(ctx, partID)
	if err != nil {
		serverError(w, r, err)
		return
	}
	resolved := make([]resolvedGenericParam, 0, len(params))
	for _, p := range params {
		if p.SourceType != dbgen.ParameterSourceTypeUser {
			continue
		}
		slug := p.Name
		if p.ParameterSlug != nil {
			slug = *p.ParameterSlug
		}
		resolved = append(resolved, resolvedGenericParam{
			slug:       slug,
			value:      p.Value,
			paramID:    p.ParameterID,
			unitSymbol: derefStr(p.ParameterUnitSymbol),
			numeric:    p.NumericValue,
			numericMax: p.NumericValueMax,
		})
	}
	canonical := derefStr(cur.CanonicalPackage)
	if canonical == "" {
		canonical = strings.TrimSpace(derefStr(cur.Package))
	}
	mpn, desc, mfr := synthesizeGenericIdentity(cat, canonical, resolved)

	next := updateParamsFromPart(cur)
	next.Mpn, next.Description, next.Manufacturer = mpn, desc, mfr
	if next.UserEditedFields == nil {
		next.UserEditedFields = []string{}
	}
	diff := diffPartEdit(cur, next)
	if len(diff) == 0 {
		writeJSON(w, http.StatusOK, toPartFullResponse(cur))
		return
	}
	clash, found, err := findIdentityClash(ctx, qtx, cur, next)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if found {
		writePartExists(w, clash)
		return
	}
	updated, err := qtx.UpdatePart(ctx, next)
	if err != nil {
		if isUniqueViolation(err) {
			writeError(w, http.StatusConflict, "another part already has this name", "PART_EXISTS")
			return
		}
		serverError(w, r, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		serverError(w, r, err)
		return
	}
	h.recordPartUpdated(r, updated, actingTeam, diff, "regenerate")
	if actingTeam.Valid {
		h.publishEvent(r, "part_changed", actingTeam.String(), map[string]string{"part_id": updated.ID.String()})
	}
	writeJSON(w, http.StatusOK, toPartFullResponse(updated))
}

// GetPartHistory handles GET /api/v1/parts/{partId}/history.
//
// The part's edit history across all teams: part.updated and user-parameter
// edits, newest first (100 max). Global parts are shared, so a correction made
// from one team is visible to every team that can see the part — that visibility
// is the accountability for the open edit rule. Only part-edit actions are
// returned; nothing else a team logs is reachable through this route.
func (h *Handler) GetPartHistory(w http.ResponseWriter, r *http.Request) {
	var partID pgtype.UUID
	if err := partID.Scan(chi.URLParam(r, "partId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid part ID", "BAD_REQUEST")
		return
	}
	if _, ok := h.requirePartVisible(w, r, partID); !ok {
		return
	}
	rows, err := h.Queries.ListPartEditHistory(r.Context(), dbgen.ListPartEditHistoryParams{
		PartID:  partID,
		Actions: partEditActions,
		Limit:   100,
	})
	if err != nil {
		serverError(w, r, err)
		return
	}
	items := make([]apitypes.PartEditEvent, 0, len(rows))
	for _, row := range rows {
		ev := apitypes.PartEditEvent{
			ID:         row.ID.String(),
			Action:     row.Action,
			ActorLabel: row.ActorLabel,
			TeamName:   row.TeamName,
			Summary:    row.Summary,
			CreatedAt:  row.CreatedAt.Time.UTC().Format(time.RFC3339),
		}
		if row.TeamID.Valid {
			s := row.TeamID.String()
			ev.TeamID = &s
		}
		if len(row.Payload) > 0 {
			var p struct {
				Diff   map[string][2]any `json:"diff"`
				Values map[string]any    `json:"values"`
			}
			if json.Unmarshal(row.Payload, &p) == nil {
				ev.Diff, ev.Values = p.Diff, p.Values
			}
		}
		items = append(items, ev)
	}
	writeJSON(w, http.StatusOK, apitypes.PartHistory{Items: items})
}
