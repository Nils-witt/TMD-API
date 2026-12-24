package handler

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-api/internal/delivery/http/problem"
	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/slicesx"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// UnitTypeResponse is the JSON representation of a unit type.
type UnitTypeResponse struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	FunctionCode string `json:"function_code"`
	MetaResponse
}

// UnitTypesHandler serves the /api/v1/unit-types routes.
type UnitTypesHandler struct {
	types UnitTypeService
}

// NewUnitTypesHandler creates a UnitTypesHandler.
func NewUnitTypesHandler(types UnitTypeService) *UnitTypesHandler {
	return &UnitTypesHandler{types: types}
}

// List returns a page of unit types.
func (h *UnitTypesHandler) List(c *gin.Context) {
	p, ok := parsePage(c)
	if !ok {
		return
	}

	types, next, err := h.types.List(c.Request.Context(), p)
	if err != nil {
		writeError(c, err)
		return
	}

	writeList(c, "unit_types", mapList(types, toUnitTypeResponse), next)
}

// Get returns the unit type with the id path parameter.
func (h *UnitTypesHandler) Get(c *gin.Context) {
	t, err := h.types.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toUnitTypeResponse(t))
}

// Units returns the units of the units server that have the type with the
// id path parameter now, so that whoever edits a type sees what it matches.
func (h *UnitTypesHandler) Units(c *gin.Context) {
	units, err := h.types.Units(c.Request.Context(), c.Param("id"))
	if err != nil {
		if errors.Is(err, usecase.ErrUnitsUnavailable) {
			problem.Write(c, http.StatusServiceUnavailable, usecase.ErrUnitsUnavailable.Error())
			return
		}

		writeError(c, err)

		return
	}

	writeList(c, "units", mapList(units, toUnitResponse), "")
}

// Create adds a unit type.
func (h *UnitTypesHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	name := requiredField[string](d, "name")
	code := requiredField[string](d, "function_code")

	description := field[string](d, "description")
	if !d.finish(c) {
		return
	}

	t, err := h.types.Create(c.Request.Context(), domain.UnitType{
		Name: name.Value, FunctionCode: code.Value, Description: description.Value,
	})
	if err != nil {
		writeError(c, err)
		return
	}

	writeCreated(c, "/api/v1/unit-types/"+t.ID, toUnitTypeResponse(t))
}

// Replace (PUT) replaces the unit type with the id path parameter.
func (h *UnitTypesHandler) Replace(c *gin.Context) { h.update(c, modePut) }

// Patch (PATCH) applies a JSON merge patch to the unit type.
func (h *UnitTypesHandler) Patch(c *gin.Context) { h.update(c, modePatch) }

//nolint:dupl // the same update flow as MapStylesHandler.update, for another entity
func (h *UnitTypesHandler) update(c *gin.Context, mode decodeMode) {
	d := readBody(c, mode)
	if d == nil {
		return
	}

	p := usecase.UnitTypePatch{
		Name:         field[string](d, "name"),
		Description:  field[string](d, "description"),
		FunctionCode: field[string](d, "function_code"),
	}
	if !d.finish(c) {
		return
	}

	t, err := h.types.Update(c.Request.Context(), c.Param("id"), p)
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toUnitTypeResponse(t))
}

// Delete soft-deletes the unit type with the id path parameter.
func (h *UnitTypesHandler) Delete(c *gin.Context) {
	if err := h.types.Delete(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

func toUnitTypeResponse(t domain.UnitType) UnitTypeResponse {
	return UnitTypeResponse{
		ID: t.ID, Name: t.Name, Description: t.Description, FunctionCode: t.FunctionCode,
		MetaResponse: toMetaResponse(t.Meta),
	}
}

// AaoRuleResponse is the JSON representation of an AAO rule.
type AaoRuleResponse struct {
	ID            string `json:"id"`
	MissionTypeID string `json:"mission_type_id"`
	// MaxDistanceM is null for no limit.
	MaxDistanceM *int                  `json:"max_distance_m"`
	Description  string                `json:"description"`
	Items        []AaoRuleItemResponse `json:"items"`
	MetaResponse
}

// AaoRuleItemResponse is one unit type and count of a rule, in position
// order.
type AaoRuleItemResponse struct {
	ID         string `json:"id"`
	UnitTypeID string `json:"unit_type_id"`
	Count      int    `json:"count"`
}

// aaoRuleItemRequest is an item of a rule's request body. Items are matched
// to the stored ones by unit type, so an echoed id is ignored.
type aaoRuleItemRequest struct {
	ID         string `json:"id"`
	UnitTypeID string `json:"unit_type_id"`
	Count      int    `json:"count"`
}

// AaoRulesHandler serves the /api/v1/aao-rules routes.
type AaoRulesHandler struct {
	rules AaoRuleService
}

// NewAaoRulesHandler creates an AaoRulesHandler.
func NewAaoRulesHandler(rules AaoRuleService) *AaoRulesHandler {
	return &AaoRulesHandler{rules: rules}
}

// List returns a page of rules with their items.
func (h *AaoRulesHandler) List(c *gin.Context) {
	p, ok := parsePage(c)
	if !ok {
		return
	}

	rules, next, err := h.rules.List(c.Request.Context(), p)
	if err != nil {
		writeError(c, err)
		return
	}

	writeList(c, "aao_rules", mapList(rules, toAaoRuleResponse), next)
}

// Get returns the rule with the id path parameter.
func (h *AaoRulesHandler) Get(c *gin.Context) {
	r, err := h.rules.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toAaoRuleResponse(r))
}

// Create adds a rule.
func (h *AaoRulesHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	missionType := requiredField[string](d, "mission_type_id")
	maxDistance := field[*int](d, "max_distance_m")
	description := field[string](d, "description")

	items := field[[]aaoRuleItemRequest](d, "items")
	if !d.finish(c) {
		return
	}

	r, err := h.rules.Create(c.Request.Context(), domain.AaoRule{
		MissionTypeID: missionType.Value, MaxDistanceM: maxDistance.Value,
		Description: description.Value, Items: toAaoRuleItems(items.Value),
	})
	if err != nil {
		writeError(c, err)
		return
	}

	writeCreated(c, "/api/v1/aao-rules/"+r.ID, toAaoRuleResponse(r))
}

// Replace (PUT) replaces the rule with the id path parameter, its items as a
// whole.
func (h *AaoRulesHandler) Replace(c *gin.Context) { h.update(c, modePut) }

// Patch (PATCH) applies a JSON merge patch to the rule; items, when given,
// replace the rule's items.
func (h *AaoRulesHandler) Patch(c *gin.Context) { h.update(c, modePatch) }

func (h *AaoRulesHandler) update(c *gin.Context, mode decodeMode) {
	d := readBody(c, mode)
	if d == nil {
		return
	}

	p := usecase.AaoRulePatch{
		MissionTypeID: field[string](d, "mission_type_id"),
		MaxDistanceM:  field[*int](d, "max_distance_m"),
		Description:   field[string](d, "description"),
	}

	if items := field[[]aaoRuleItemRequest](d, "items"); items.Set {
		p.Items = usecase.Set(toAaoRuleItems(items.Value))
	}

	if !d.finish(c) {
		return
	}

	r, err := h.rules.Update(c.Request.Context(), c.Param("id"), p)
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toAaoRuleResponse(r))
}

// Delete soft-deletes the rule with the id path parameter.
func (h *AaoRulesHandler) Delete(c *gin.Context) {
	if err := h.rules.Delete(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// toAaoRuleItems keeps the request's order, which is the items' position.
func toAaoRuleItems(items []aaoRuleItemRequest) []domain.AaoRuleItem {
	out := make([]domain.AaoRuleItem, len(items))
	for i, it := range items {
		out[i] = domain.AaoRuleItem{UnitTypeID: it.UnitTypeID, Count: it.Count, Position: i}
	}

	return out
}

func toAaoRuleResponse(r domain.AaoRule) AaoRuleResponse {
	items := make([]AaoRuleItemResponse, len(r.Items))
	for i, it := range r.Items {
		items[i] = AaoRuleItemResponse{ID: it.ID, UnitTypeID: it.UnitTypeID, Count: it.Count}
	}

	return AaoRuleResponse{
		ID: r.ID, MissionTypeID: r.MissionTypeID, MaxDistanceM: r.MaxDistanceM, Description: r.Description,
		Items: items, MetaResponse: toMetaResponse(r.Meta),
	}
}

// AaoSubstitutionResponse is the JSON representation of a substitution.
type AaoSubstitutionResponse struct {
	ID string `json:"id"`
	// RuleID is null for a global substitution.
	RuleID       *string `json:"rule_id"`
	UnitTypeID   string  `json:"unit_type_id"`
	SubstituteID string  `json:"substitute_id"`
	Priority     int     `json:"priority"`
	MetaResponse
}

// AaoSubstitutionsHandler serves the /api/v1/aao-substitutions routes.
type AaoSubstitutionsHandler struct {
	subs AaoSubstitutionService
}

// NewAaoSubstitutionsHandler creates an AaoSubstitutionsHandler.
func NewAaoSubstitutionsHandler(subs AaoSubstitutionService) *AaoSubstitutionsHandler {
	return &AaoSubstitutionsHandler{subs: subs}
}

// List returns the substitutions of the rule query parameter, the global
// ones for rule=global, or all of them. They are few, so there are no pages.
func (h *AaoSubstitutionsHandler) List(c *gin.Context) {
	var f domain.AaoSubstitutionFilter
	if rule := c.Query("rule"); rule == "global" {
		f.Global = true
	} else {
		f.RuleID = rule
	}

	subs, err := h.subs.List(c.Request.Context(), f)
	if err != nil {
		writeError(c, err)
		return
	}

	writeList(c, "aao_substitutions", mapList(subs, toAaoSubstitutionResponse), "")
}

// Get returns the substitution with the id path parameter.
func (h *AaoSubstitutionsHandler) Get(c *gin.Context) {
	s, err := h.subs.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toAaoSubstitutionResponse(s))
}

// Create adds a substitution; without rule_id it is global.
func (h *AaoSubstitutionsHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	rule := nullableID(field[*string](d, "rule_id"))
	unitType := requiredField[string](d, "unit_type_id")
	substitute := requiredField[string](d, "substitute_id")

	priority := field[int](d, "priority")
	if !d.finish(c) {
		return
	}

	s, err := h.subs.Create(c.Request.Context(), domain.AaoSubstitution{
		RuleID: rule.Value, UnitTypeID: unitType.Value, SubstituteID: substitute.Value, Priority: priority.Value,
	})
	if err != nil {
		writeError(c, err)
		return
	}

	writeCreated(c, "/api/v1/aao-substitutions/"+s.ID, toAaoSubstitutionResponse(s))
}

// Replace (PUT) replaces the substitution with the id path parameter.
func (h *AaoSubstitutionsHandler) Replace(c *gin.Context) {
	d := readBody(c, modePut)
	if d == nil {
		return
	}

	p := usecase.AaoSubstitutionPatch{
		RuleID:       nullableID(field[*string](d, "rule_id")),
		UnitTypeID:   field[string](d, "unit_type_id"),
		SubstituteID: field[string](d, "substitute_id"),
		Priority:     field[int](d, "priority"),
	}
	if !d.finish(c) {
		return
	}

	s, err := h.subs.Update(c.Request.Context(), c.Param("id"), p)
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toAaoSubstitutionResponse(s))
}

// Delete soft-deletes the substitution with the id path parameter.
func (h *AaoSubstitutionsHandler) Delete(c *gin.Context) {
	if err := h.subs.Delete(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

func toAaoSubstitutionResponse(s domain.AaoSubstitution) AaoSubstitutionResponse {
	return AaoSubstitutionResponse{
		ID: s.ID, RuleID: optionalID(s.RuleID), UnitTypeID: s.UnitTypeID, SubstituteID: s.SubstituteID,
		Priority: s.Priority, MetaResponse: toMetaResponse(s.Meta),
	}
}

// AaoSettingsResponse is the JSON representation of the AAO settings. The
// metadata is absent before the first change.
type AaoSettingsResponse struct {
	ProposableStatuses []int `json:"proposable_statuses"`
	*MetaResponse
}

// etag is empty before the first change, when there is no metadata.
func (r AaoSettingsResponse) etag() string {
	if r.MetaResponse == nil {
		return ""
	}

	return r.MetaResponse.etag()
}

// AaoSettingsHandler serves the /api/v1/aao-settings routes.
type AaoSettingsHandler struct {
	settings AaoSettingsService
}

// NewAaoSettingsHandler creates an AaoSettingsHandler.
func NewAaoSettingsHandler(settings AaoSettingsService) *AaoSettingsHandler {
	return &AaoSettingsHandler{settings: settings}
}

// Get returns the AAO settings.
func (h *AaoSettingsHandler) Get(c *gin.Context) {
	s, err := h.settings.Get(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toAaoSettingsResponse(s))
}

// Replace (PUT) replaces the AAO settings.
func (h *AaoSettingsHandler) Replace(c *gin.Context) {
	d := readBody(c, modePut)
	if d == nil {
		return
	}

	p := usecase.AaoSettingsPatch{ProposableStatuses: field[[]int](d, "proposable_statuses")}
	if !d.finish(c) {
		return
	}

	p.ProposableStatuses.Value = slicesx.NonNil(p.ProposableStatuses.Value)

	s, err := h.settings.Update(c.Request.Context(), p)
	if err != nil {
		writeError(c, err)
		return
	}

	writeEntity(c, http.StatusOK, toAaoSettingsResponse(s))
}

func toAaoSettingsResponse(s domain.AaoSettings) AaoSettingsResponse {
	out := AaoSettingsResponse{ProposableStatuses: slicesx.NonNil(s.ProposableStatuses)}
	if !s.CreatedAt.IsZero() {
		meta := toMetaResponse(s.Meta)
		out.MetaResponse = &meta
	}

	return out
}

// ProposalResponse is the AAO's proposal of units for a mission.
type ProposalResponse struct {
	Status string `json:"status"`
	// RuleID is null without a rule.
	RuleID *string                `json:"rule_id"`
	Items  []ProposalItemResponse `json:"items"`
}

// ProposalItemResponse is what the proposal makes of one rule item.
type ProposalItemResponse struct {
	ItemID        string                 `json:"item_id"`
	UnitType      UnitTypeRefResponse    `json:"unit_type"`
	Required      int                    `json:"required"`
	Assigned      int                    `json:"assigned"`
	Missing       int                    `json:"missing"`
	Proposed      []ProposedUnitResponse `json:"proposed"`
	Substitutes   []ProposedUnitResponse `json:"substitutes"`
	MoreAvailable int                    `json:"more_available"`
}

// UnitTypeRefResponse names a unit type within a proposal.
type UnitTypeRefResponse struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	FunctionCode string `json:"function_code"`
}

// ProposedUnitResponse is a unit the proposal offers.
type ProposedUnitResponse struct {
	UnitID   string              `json:"unit_id"`
	Name     string              `json:"name"`
	CallSign string              `json:"call_sign"`
	UnitType UnitTypeRefResponse `json:"unit_type"`
	// Status is the unit's FMS status code, null when unknown.
	Status *int `json:"status"`
	// DistanceM is null when the unit's position is unknown.
	DistanceM *float64 `json:"distance_m"`
	// AccuracyM is the radius in meters the unit's position is accurate to,
	// so a client can tell an unreliable distance; null when unknown.
	AccuracyM *float64 `json:"accuracy_m"`
	// SubstituteFor is the ID of the required type the unit stands in for,
	// null when it is of that type.
	SubstituteFor *string `json:"substitute_for"`
	Level         int     `json:"level"`
}

// ProposalCandidatesResponse is a page of further candidates of a rule item.
type ProposalCandidatesResponse struct {
	Status        string                 `json:"status"`
	Units         []ProposedUnitResponse `json:"units"`
	MoreAvailable int                    `json:"more_available"`
}

// AaoAssignResultResponse is the result for one unit of an AAO assignment.
type AaoAssignResultResponse struct {
	UnitID  string `json:"unit_id"`
	Outcome string `json:"outcome"`
	// MissionUnit is null when the assignment failed.
	MissionUnit *MissionUnitResponse `json:"mission_unit"`
	// Error is null unless the assignment or the alarm failed.
	Error *string `json:"error"`
}

// aaoAssignUnitRequest is one unit of an AAO assignment's request body.
type aaoAssignUnitRequest struct {
	UnitID        string  `json:"unit_id"`
	SubstituteFor *string `json:"substitute_for"`
}

// AaoHandler serves the AAO routes of a mission.
type AaoHandler struct {
	aao AaoService
}

// NewAaoHandler creates an AaoHandler.
func NewAaoHandler(aao AaoService) *AaoHandler {
	return &AaoHandler{aao: aao}
}

// Proposal returns the AAO's proposal for the mission with the id path
// parameter.
func (h *AaoHandler) Proposal(c *gin.Context) {
	p, err := h.aao.Proposal(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}

	c.JSON(http.StatusOK, toProposalResponse(p))
}

// Candidates returns a page of the further candidates of the rule item named
// by the item query parameter.
func (h *AaoHandler) Candidates(c *gin.Context) {
	offset, ok := parseOffset(c)
	if !ok {
		return
	}

	limit, ok := parsePositiveInt(c, "limit")
	if !ok {
		return
	}

	cands, err := h.aao.Candidates(c.Request.Context(), c.Param("id"), c.Query("item"), offset, limit)
	if err != nil {
		writeError(c, err)
		return
	}

	c.JSON(http.StatusOK, ProposalCandidatesResponse{
		Status: string(cands.Status), Units: mapList(cands.Units, toProposedUnitResponse),
		MoreAvailable: cands.MoreAvailable,
	})
}

// Assign assigns the units of the request to the mission with the id path
// parameter, and alarms them when asked to. The units are independent: the
// answer is 200 with a result per unit even when some failed.
func (h *AaoHandler) Assign(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	units := requiredField[[]aaoAssignUnitRequest](d, "units")

	alarm := field[bool](d, "alarm")
	if !d.finish(c) {
		return
	}

	req := make([]domain.AaoAssignment, len(units.Value))
	for i, u := range units.Value {
		req[i] = domain.AaoAssignment{UnitID: u.UnitID}
		if u.SubstituteFor != nil {
			req[i].SubstituteFor = *u.SubstituteFor
		}
	}

	results, err := h.aao.Assign(c.Request.Context(), c.Param("id"), req, alarm.Value)
	if err != nil {
		writeError(c, err)
		return
	}

	out := make([]AaoAssignResultResponse, len(results))
	for i, r := range results {
		out[i] = AaoAssignResultResponse{UnitID: r.UnitID, Outcome: string(r.Outcome)}
		if r.Outcome != domain.AaoAssignFailed {
			mu := toMissionUnitResponse(r.MissionUnit)
			out[i].MissionUnit = &mu
		}

		if r.Err != nil {
			msg := aaoAssignError(c, r)
			out[i].Error = &msg
		}
	}

	c.JSON(http.StatusOK, gin.H{"results": out})
}

// Alarm alarms the unit of the mission unit with the id path parameter to
// its mission again. The units server takes it from there, so the answer is
// 204.
func (h *AaoHandler) Alarm(c *gin.Context) {
	writeUnitSent(c, h.aao.Alarm(c.Request.Context(), c.Param("id")), "the units server could not alarm the unit")
}

// Notify sends the unit of the mission unit with the id path parameter an
// update or the abort of its mission; 204, as Alarm.
func (h *AaoHandler) Notify(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}

	kind := requiredField[string](d, "kind")
	changed := field[[]string](d, "changed")
	reason := field[string](d, "reason")

	if !d.finish(c) {
		return
	}

	notice := domain.MissionNotice{Kind: domain.UnitNotificationKind(kind.Value), Reason: reason.Value}
	for _, f := range changed.Value {
		notice.Changed = append(notice.Changed, domain.UnitNotificationField(f))
	}

	writeUnitSent(c, h.aao.Notify(c.Request.Context(), c.Param("id"), notice), "the units server could not notify the unit")
}

// writeUnitSent answers a request that sent something to a mission unit's
// unit: 204, or the error err. refused is the detail when the units server
// refused it.
func writeUnitSent(c *gin.Context, err error, refused string) {
	if err == nil {
		c.Status(http.StatusNoContent)
		return
	}

	switch {
	case errors.Is(err, usecase.ErrUnitsUnavailable):
		problem.Write(c, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, usecase.ErrNoAlarmLocation):
		problem.Write(c, http.StatusConflict, err.Error())
	default:
		if _, _, ok := classifyError(err); ok {
			writeError(c, err)
			return
		}

		slog.WarnContext(c.Request.Context(), "notifying a mission unit failed", "mission_unit", c.Param("id"), "error", err)
		problem.Write(c, http.StatusBadGateway, refused)
	}
}

// aaoAssignError is the client-safe message of a unit's failure; anything
// unexpected stays in the log.
func aaoAssignError(c *gin.Context, r domain.AaoAssignResult) string {
	if _, detail, ok := classifyError(r.Err); ok {
		return detail
	}

	for _, known := range []error{usecase.ErrUnitsUnavailable, usecase.ErrNoAlarmLocation} {
		if errors.Is(r.Err, known) {
			return known.Error()
		}
	}

	slog.WarnContext(c.Request.Context(), "AAO assignment of a unit failed",
		"mission", c.Param("id"), "unit", r.UnitID, "outcome", r.Outcome, "error", r.Err)

	if r.Outcome == domain.AaoAssignedAlarmFailed {
		return "the units server could not alarm the unit"
	}

	return "assigning the unit failed"
}

// parseOffset reads the optional offset query parameter, an integer of at
// least 0.
func parseOffset(c *gin.Context) (int, bool) {
	v := c.Query("offset")
	if v == "" {
		return 0, true
	}

	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		problem.Write(c, http.StatusBadRequest, "offset must be a non-negative integer")
		return 0, false
	}

	return n, true
}

func toProposalResponse(p domain.Proposal) ProposalResponse {
	items := make([]ProposalItemResponse, len(p.Items))
	for i, it := range p.Items {
		items[i] = ProposalItemResponse{
			ItemID: it.ItemID, UnitType: toUnitTypeRef(it.UnitType),
			Required: it.Required, Assigned: it.Assigned, Missing: it.Missing,
			Proposed:      mapList(it.Proposed, toProposedUnitResponse),
			Substitutes:   mapList(it.Substitutes, toProposedUnitResponse),
			MoreAvailable: it.MoreAvailable,
		}
	}

	return ProposalResponse{Status: string(p.Status), RuleID: optionalID(p.RuleID), Items: items}
}

func toUnitTypeRef(t domain.UnitType) UnitTypeRefResponse {
	return UnitTypeRefResponse{ID: t.ID, Name: t.Name, FunctionCode: t.FunctionCode}
}

func toProposedUnitResponse(u domain.ProposedUnit) ProposedUnitResponse {
	r := ProposedUnitResponse{
		UnitID: u.Unit.ID, Name: u.Unit.Name, CallSign: u.Unit.CallSign, UnitType: toUnitTypeRef(u.UnitType),
		DistanceM: u.DistanceM, SubstituteFor: optionalID(u.SubstituteFor), Level: u.Level,
	}
	if u.Unit.Status != nil {
		code := u.Unit.Status.Code
		r.Status = &code
	}

	if u.Unit.Position != nil {
		r.AccuracyM = u.Unit.Position.Accuracy
	}

	return r
}

// mapList converts items with to; the result is never nil, so it encodes as
// an empty JSON array rather than null.
func mapList[T, R any](items []T, to func(T) R) []R {
	out := make([]R, len(items))
	for i, it := range items {
		out[i] = to(it)
	}

	return out
}
