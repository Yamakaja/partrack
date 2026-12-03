package handler

import (
	"encoding/json"
	"errors"
	"net/http"

	dbgen "github.com/Yamakaja/partrack/internal/db/gen"
	"github.com/Yamakaja/partrack/internal/paramparse"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// ListParameters handles GET /api/v1/parts/{partId}/parameters
func (h *Handler) ListParameters(w http.ResponseWriter, r *http.Request) {
	var partID pgtype.UUID
	if err := partID.Scan(chi.URLParam(r, "partId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid part ID", "BAD_REQUEST")
		return
	}
	if _, ok := h.requirePartVisible(w, r, partID); !ok {
		return
	}

	params, err := h.Queries.ListParameters(r.Context(), partID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	type paramBase struct {
		ID                   string   `json:"id"`
		Name                 string   `json:"name"`
		Value                string   `json:"value"`
		Unit                 *string  `json:"unit"`
		ParameterID          *int32   `json:"parameter_id"`
		ParameterSlug        *string  `json:"parameter_slug"`
		ParameterDisplayName *string  `json:"parameter_display_name"`
		ParameterUnitSymbol  *string  `json:"parameter_unit_symbol"`
		NumericValue         *float64 `json:"numeric_value"`
		NumericValueMax      *float64 `json:"numeric_value_max"`
	}
	type userParam struct {
		paramBase
	}
	type distParam struct {
		paramBase
		SourceDistributorID   string  `json:"source_distributor_id"`
		SourceDistributorName *string `json:"source_distributor_name"`
	}
	userParams := []userParam{}
	distParams := []distParam{}
	for _, p := range params {
		base := paramBase{
			ID:                   p.ID.String(),
			Name:                 p.Name,
			Value:                p.Value,
			Unit:                 p.Unit,
			ParameterID:          p.ParameterID,
			ParameterSlug:        p.ParameterSlug,
			ParameterDisplayName: p.ParameterDisplayName,
			ParameterUnitSymbol:  p.ParameterUnitSymbol,
			NumericValue:         p.NumericValue,
			NumericValueMax:      p.NumericValueMax,
		}
		if p.SourceType == dbgen.ParameterSourceTypeUser {
			userParams = append(userParams, userParam{base})
		} else {
			distParams = append(distParams, distParam{
				paramBase:             base,
				SourceDistributorID:   p.SourceDistributorID.String(),
				SourceDistributorName: p.SourceDistributorName,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user_specified":      userParams,
		"distributor_sourced": distParams,
	})
}

// CreateParameter handles POST /api/v1/parts/{partId}/parameters
// Body: {name, value, unit?}
func (h *Handler) CreateParameter(w http.ResponseWriter, r *http.Request) {
	var partID pgtype.UUID
	if err := partID.Scan(chi.URLParam(r, "partId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid part ID", "BAD_REQUEST")
		return
	}

	part, actingTeam, ok := h.requirePartEdit(w, r, partID)
	if !ok {
		return
	}

	var req struct {
		Name  string  `json:"name"`
		Value string  `json:"value"`
		Unit  *string `json:"unit"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Name == "" || req.Value == "" {
		writeError(w, http.StatusBadRequest, "name and value are required", "BAD_REQUEST")
		return
	}

	// Resolve the user value to a canonical parameter where possible so the
	// override carries a parameter_id + parsed numeric value, letting it appear in
	// the list-view parameter columns and participate in value search — the same
	// treatment distributor-sourced values get during enrichment. When the name
	// resolves to nothing (custom free-text param), parameter_id stays NULL.
	var paramID *int32
	var numericValue, numericValueMax *float64
	var enumValues []string
	if m, err := h.Queries.ResolveUserParameterMapping(r.Context(), dbgen.ResolveUserParameterMappingParams{
		PartID: partID,
		Name:   req.Name,
	}); err == nil {
		id := m.ID
		paramID = &id
		if m.ValueType == "enum_set" {
			enumValues = paramparse.ParseEnumSet(req.Value)
		} else {
			pr := paramparse.Parse(req.Value, m.ValueType)
			numericValue = pr.Value
			numericValueMax = pr.ValueMax
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}

	param, err := h.Queries.UpsertUserParameter(r.Context(), dbgen.UpsertUserParameterParams{
		PartID:          partID,
		Name:            req.Name,
		Value:           req.Value,
		Unit:            req.Unit,
		ParameterID:     paramID,
		NumericValue:    numericValue,
		NumericValueMax: numericValueMax,
		EnumValues:      enumValues,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	h.recordPartParamEdit(r, part, actingTeam, actionPartParameterSet, param.Name, param.Value)
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":                param.ID.String(),
		"name":              param.Name,
		"value":             param.Value,
		"unit":              param.Unit,
		"source_type":       string(param.SourceType),
		"parameter_id":      param.ParameterID,
		"numeric_value":     param.NumericValue,
		"numeric_value_max": param.NumericValueMax,
	})
}

// DeleteParameter handles DELETE /api/v1/parts/{partId}/parameters/{parameterId}
func (h *Handler) DeleteParameter(w http.ResponseWriter, r *http.Request) {
	var partID pgtype.UUID
	if err := partID.Scan(chi.URLParam(r, "partId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid part ID", "BAD_REQUEST")
		return
	}
	var paramID pgtype.UUID
	if err := paramID.Scan(chi.URLParam(r, "parameterId")); err != nil {
		writeError(w, http.StatusBadRequest, "invalid parameter ID", "BAD_REQUEST")
		return
	}
	part, actingTeam, ok := h.requirePartEdit(w, r, partID)
	if !ok {
		return
	}

	removed, err := h.Queries.DeleteParameter(r.Context(), dbgen.DeleteParameterParams{
		ID:     paramID,
		PartID: partID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal error", "INTERNAL_ERROR")
		return
	}
	for _, p := range removed {
		h.recordPartParamEdit(r, part, actingTeam, actionPartParameterRemoved, p.Name, p.Value)
	}
	w.WriteHeader(http.StatusNoContent)
}
