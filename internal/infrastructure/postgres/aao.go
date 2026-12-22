package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/slicesx"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// The unique indexes of migration 00053 whose violations get their own
// message.
const (
	unitTypeNameIndex     = "unit_types_name_key"
	unitTypeFunctionIndex = "unit_types_function_code_key"
	aaoRuleTypeIndex      = "aao_rules_mission_type_key"
	aaoRuleItemTypeIndex  = "aao_rule_items_type_key"
	aaoSubstitutionIndex  = "aao_substitutions_key"
)

const (
	fieldUnitTypeID    = "unit_type_id"
	fieldMissionTypeID = "mission_type_id"
	fieldRuleID        = "rule_id"
	fieldSubstituteID  = "substitute_id"
)

// mapAaoErr names the duplicate behind a unique violation of the AAO
// tables; other errors go through mapWriteErr.
func mapAaoErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		switch pgErr.ConstraintName {
		case unitTypeNameIndex:
			return fmt.Errorf("%w: a unit type with this name already exists", domain.ErrDuplicate)
		case unitTypeFunctionIndex:
			return fmt.Errorf("%w: another unit type has this function code", domain.ErrDuplicate)
		case aaoRuleTypeIndex:
			return fmt.Errorf("%w: the mission type already has a rule", domain.ErrDuplicate)
		case aaoRuleItemTypeIndex:
			return fmt.Errorf("%w: the rule names a unit type twice", domain.ErrDuplicate)
		case aaoSubstitutionIndex:
			return fmt.Errorf("%w: the substitution already exists", domain.ErrDuplicate)
		}
	}

	return mapWriteErr(err)
}

// UnitTypeRepository implements usecase.UnitTypeRepository.
type UnitTypeRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.UnitTypeRepository = (*UnitTypeRepository)(nil)

// NewUnitTypeRepository creates a UnitTypeRepository.
func NewUnitTypeRepository(pool *pgxpool.Pool) *UnitTypeRepository {
	return &UnitTypeRepository{pool: pool}
}

var selectUnitTypes = `SELECT t.id::text, t.name, t.description, t.function_code, ` + metaColumns("t") +
	` FROM unit_types t WHERE t.deleted_at IS NULL`

func scanUnitType(row pgx.Row) (domain.UnitType, error) {
	var t domain.UnitType
	if err := row.Scan(append([]any{&t.ID, &t.Name, &t.Description, &t.FunctionCode}, metaDest(&t.Meta)...)...); err != nil {
		return domain.UnitType{}, fmt.Errorf("scanning unit type: %w", err)
	}

	return t, nil
}

// List returns a page of active unit types, newest first.
func (r *UnitTypeRepository) List(ctx context.Context, p domain.Page) ([]domain.UnitType, error) {
	rows, err := r.pool.Query(ctx, selectUnitTypes+`
  AND ($1::uuid IS NULL OR t.id < $1)
ORDER BY t.id DESC LIMIT $2`, nullIfEmpty(p.Before), p.Limit)

	return collect(rows, err, scanUnitType, "unit types")
}

// All returns every active unit type.
func (r *UnitTypeRepository) All(ctx context.Context) ([]domain.UnitType, error) {
	rows, err := r.pool.Query(ctx, selectUnitTypes+` ORDER BY t.id`)

	return collect(rows, err, scanUnitType, "unit types")
}

// Get returns the active unit type with the UUID id.
func (r *UnitTypeRepository) Get(ctx context.Context, id string) (domain.UnitType, error) {
	return scanOne(r.pool.QueryRow(ctx, selectUnitTypes+` AND t.id = $1::uuid`, id), scanUnitType, "unit type", id)
}

// Create inserts t.
func (r *UnitTypeRepository) Create(ctx context.Context, t domain.UnitType) (domain.UnitType, error) {
	var out domain.UnitType

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO unit_types (name, description, function_code) VALUES ($1, $2, $3) RETURNING id::text`,
			t.Name, t.Description, t.FunctionCode).Scan(&id); err != nil {
			return mapAaoErr(err)
		}

		var err error

		out, err = scanOne(tx.QueryRow(ctx, selectUnitTypes+` AND t.id = $1::uuid`, id), scanUnitType, "unit type", id)

		return err
	})

	return out, err
}

// Update changes the active unit type with the UUID id as fn decides.
func (r *UnitTypeRepository) Update(ctx context.Context, id string, fn func(*domain.UnitType) error) (domain.UnitType, error) {
	var out domain.UnitType

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		t, err := scanOne(tx.QueryRow(ctx, selectUnitTypes+` AND t.id = $1::uuid FOR UPDATE`, id), scanUnitType, "unit type", id)
		if err != nil {
			return err
		}

		if err := fn(&t); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `UPDATE unit_types SET name = $2, description = $3, function_code = $4 WHERE id = $1::uuid`,
			id, t.Name, t.Description, t.FunctionCode); err != nil {
			return mapAaoErr(err)
		}

		out, err = scanOne(tx.QueryRow(ctx, selectUnitTypes+` AND t.id = $1::uuid`, id), scanUnitType, "unit type", id)

		return err
	})

	return out, err
}

// Delete soft-deletes the active unit type with the UUID id. It fails with
// domain.ErrConflict while an active rule item or substitution uses it. The
// row lock comes first: a rule writing the type concurrently either sees it
// deleted (requireActive) or is seen here.
func (r *UnitTypeRepository) Delete(ctx context.Context, id string) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if _, err := scanOne(tx.QueryRow(ctx, selectUnitTypes+` AND t.id = $1::uuid FOR UPDATE`, id), scanUnitType, "unit type", id); err != nil {
			return err
		}

		var used bool
		if err := tx.QueryRow(ctx, `
SELECT EXISTS (SELECT 1 FROM aao_rule_items WHERE unit_type = $1::uuid AND deleted_at IS NULL)
    OR EXISTS (SELECT 1 FROM aao_substitutions WHERE (unit_type = $1::uuid OR substitute = $1::uuid) AND deleted_at IS NULL)`,
			id).Scan(&used); err != nil {
			return fmt.Errorf("checking uses of unit type %q: %w", id, err)
		}

		if used {
			return fmt.Errorf("%w: an AAO rule or substitution uses the unit type", domain.ErrConflict)
		}

		return softDelete(ctx, tx, "unit_types", id)
	})
}

// AaoRuleRepository implements usecase.AaoRuleRepository.
type AaoRuleRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.AaoRuleRepository = (*AaoRuleRepository)(nil)

// NewAaoRuleRepository creates an AaoRuleRepository.
func NewAaoRuleRepository(pool *pgxpool.Pool) *AaoRuleRepository {
	return &AaoRuleRepository{pool: pool}
}

var selectAaoRules = `SELECT r.id::text, r.mission_type::text, r.max_distance_m, r.description, ` + metaColumns("r") +
	` FROM aao_rules r WHERE r.deleted_at IS NULL`

func scanAaoRule(row pgx.Row) (domain.AaoRule, error) {
	var rule domain.AaoRule
	if err := row.Scan(append([]any{&rule.ID, &rule.MissionTypeID, &rule.MaxDistanceM, &rule.Description}, metaDest(&rule.Meta)...)...); err != nil {
		return domain.AaoRule{}, fmt.Errorf("scanning AAO rule: %w", err)
	}

	rule.Items = []domain.AaoRuleItem{}

	return rule, nil
}

// ruleItemRow is an item with the rule it belongs to.
type ruleItemRow struct {
	ruleID string
	item   domain.AaoRuleItem
}

func scanAaoRuleItem(row pgx.Row) (ruleItemRow, error) {
	var v ruleItemRow
	if err := row.Scan(&v.ruleID, &v.item.ID, &v.item.UnitTypeID, &v.item.Count, &v.item.Position); err != nil {
		return ruleItemRow{}, fmt.Errorf("scanning AAO rule item: %w", err)
	}

	return v, nil
}

// withItems loads the active items of rules into them.
func withItems(ctx context.Context, q querier, rules []domain.AaoRule) ([]domain.AaoRule, error) {
	if len(rules) == 0 {
		return rules, nil
	}

	ids := make([]string, len(rules))
	byID := make(map[string]int, len(rules))

	for i, rule := range rules {
		ids[i] = rule.ID
		byID[rule.ID] = i
	}

	rows, err := q.Query(ctx, `SELECT rule::text, id::text, unit_type::text, count, position FROM aao_rule_items
WHERE rule = ANY($1::uuid[]) AND deleted_at IS NULL ORDER BY position, id`, ids)

	items, err := collect(rows, err, scanAaoRuleItem, "AAO rule items")
	if err != nil {
		return nil, err
	}

	for _, it := range items {
		i := byID[it.ruleID]
		rules[i].Items = append(rules[i].Items, it.item)
	}

	return rules, nil
}

// querier is a pool or a transaction.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func (r *AaoRuleRepository) getRule(ctx context.Context, tx pgx.Tx, id, suffix string) (domain.AaoRule, error) {
	rule, err := scanOne(tx.QueryRow(ctx, selectAaoRules+` AND r.id = $1::uuid`+suffix, id), scanAaoRule, "AAO rule", id)
	if err != nil {
		return domain.AaoRule{}, err
	}

	rules, err := withItems(ctx, tx, []domain.AaoRule{rule})
	if err != nil {
		return domain.AaoRule{}, err
	}

	return rules[0], nil
}

// List returns a page of active rules with their items, newest first.
func (r *AaoRuleRepository) List(ctx context.Context, p domain.Page) ([]domain.AaoRule, error) {
	rows, err := r.pool.Query(ctx, selectAaoRules+`
  AND ($1::uuid IS NULL OR r.id < $1)
ORDER BY r.id DESC LIMIT $2`, nullIfEmpty(p.Before), p.Limit)

	rules, err := collect(rows, err, scanAaoRule, "AAO rules")
	if err != nil {
		return nil, err
	}

	return withItems(ctx, r.pool, rules)
}

// Get returns the active rule with the UUID id and its items.
func (r *AaoRuleRepository) Get(ctx context.Context, id string) (domain.AaoRule, error) {
	var out domain.AaoRule

	err := pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error

		out, err = r.getRule(ctx, tx, id, "")

		return err
	})

	return out, err
}

// ForMissionType returns the active rule of the mission type, or
// domain.ErrNotFound.
func (r *AaoRuleRepository) ForMissionType(ctx context.Context, missionTypeID string) (domain.AaoRule, error) {
	rule, err := scanOne(r.pool.QueryRow(ctx, selectAaoRules+` AND r.mission_type = $1::uuid`, missionTypeID),
		scanAaoRule, "AAO rule of mission type", missionTypeID)
	if err != nil {
		return domain.AaoRule{}, err
	}

	rules, err := withItems(ctx, r.pool, []domain.AaoRule{rule})
	if err != nil {
		return domain.AaoRule{}, err
	}

	return rules[0], nil
}

// Create inserts rule with its items. The mission type and every item's
// unit type must be active.
func (r *AaoRuleRepository) Create(ctx context.Context, rule domain.AaoRule) (domain.AaoRule, error) {
	var out domain.AaoRule

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if err := requireActive(ctx, tx, "mission_types", fieldMissionTypeID, rule.MissionTypeID); err != nil {
			return err
		}

		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO aao_rules (mission_type, max_distance_m, description) VALUES ($1::uuid, $2, $3) RETURNING id::text`,
			rule.MissionTypeID, rule.MaxDistanceM, rule.Description).Scan(&id); err != nil {
			return mapAaoErr(err)
		}

		if err := replaceItems(ctx, tx, id, nil, rule.Items); err != nil {
			return err
		}

		var err error

		out, err = r.getRule(ctx, tx, id, "")

		return err
	})

	return out, err
}

// Update changes the active rule with the UUID id as fn decides. A new
// mission type, and the unit types of items fn adds, must be active.
func (r *AaoRuleRepository) Update(ctx context.Context, id string, fn func(*domain.AaoRule) error) (domain.AaoRule, error) {
	var out domain.AaoRule

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		rule, err := r.getRule(ctx, tx, id, " FOR UPDATE")
		if err != nil {
			return err
		}

		oldType, oldItems := rule.MissionTypeID, rule.Items
		if err := fn(&rule); err != nil {
			return err
		}

		if rule.MissionTypeID != oldType {
			if err := requireActive(ctx, tx, "mission_types", fieldMissionTypeID, rule.MissionTypeID); err != nil {
				return err
			}
		}

		if _, err := tx.Exec(ctx, `UPDATE aao_rules SET mission_type = $2::uuid, max_distance_m = $3, description = $4 WHERE id = $1::uuid`,
			id, rule.MissionTypeID, rule.MaxDistanceM, rule.Description); err != nil {
			return mapAaoErr(err)
		}

		if err := replaceItems(ctx, tx, id, oldItems, rule.Items); err != nil {
			return err
		}

		out, err = r.getRule(ctx, tx, id, "")

		return err
	})

	return out, err
}

// replaceItems makes items the active items of the rule ruleID, which has
// old. Items are matched by unit type, so an item that stays keeps its ID
// (the proposal's "more" action refers to it), and only changed rows are
// written.
func replaceItems(ctx context.Context, tx pgx.Tx, ruleID string, old, items []domain.AaoRuleItem) error {
	oldByType := make(map[string]domain.AaoRuleItem, len(old))
	for _, it := range old {
		oldByType[it.UnitTypeID] = it
	}

	keep := make(map[string]bool, len(items))

	for _, it := range items {
		keep[it.UnitTypeID] = true
	}

	for _, it := range old {
		if !keep[it.UnitTypeID] {
			if err := softDelete(ctx, tx, "aao_rule_items", it.ID); err != nil {
				return err
			}
		}
	}

	for _, it := range items {
		prev, ok := oldByType[it.UnitTypeID]
		switch {
		case !ok:
			if err := requireActive(ctx, tx, "unit_types", fieldUnitTypeID, it.UnitTypeID); err != nil {
				return err
			}

			if _, err := tx.Exec(ctx, `INSERT INTO aao_rule_items (rule, unit_type, count, position) VALUES ($1::uuid, $2::uuid, $3, $4)`,
				ruleID, it.UnitTypeID, it.Count, it.Position); err != nil {
				return mapAaoErr(err)
			}
		case prev.Count != it.Count || prev.Position != it.Position:
			if _, err := tx.Exec(ctx, `UPDATE aao_rule_items SET count = $2, position = $3 WHERE id = $1::uuid`,
				prev.ID, it.Count, it.Position); err != nil {
				return mapAaoErr(err)
			}
		}
	}

	return nil
}

// Delete soft-deletes the active rule with the UUID id, its items and its
// own substitutions.
func (r *AaoRuleRepository) Delete(ctx context.Context, id string) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if err := softDelete(ctx, tx, "aao_rules", id); err != nil {
			return err
		}

		return deleteRuleChildren(ctx, tx, `rule = $1::uuid`, id)
	})
}

// deleteRuleChildren soft-deletes the active items and own substitutions of
// the rules that the condition on rule, with $1 = arg, selects.
func deleteRuleChildren(ctx context.Context, tx pgx.Tx, cond, arg string) error {
	for _, table := range []string{"aao_rule_items", "aao_substitutions"} {
		if _, err := tx.Exec(ctx, `UPDATE `+table+` SET deleted_at = now() WHERE deleted_at IS NULL AND `+cond, arg); err != nil {
			return fmt.Errorf("deleting from %s: %w", table, err)
		}
	}

	return nil
}

// deleteRuleOfMissionType soft-deletes the rule of the mission type
// missionTypeID with its items and own substitutions, if it has one.
func deleteRuleOfMissionType(ctx context.Context, tx pgx.Tx, missionTypeID string) error {
	if err := deleteRuleChildren(ctx, tx,
		`rule IN (SELECT id FROM aao_rules WHERE mission_type = $1::uuid AND deleted_at IS NULL)`, missionTypeID); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, `UPDATE aao_rules SET deleted_at = now() WHERE mission_type = $1::uuid AND deleted_at IS NULL`,
		missionTypeID); err != nil {
		return fmt.Errorf("deleting the AAO rule of mission type %q: %w", missionTypeID, err)
	}

	return nil
}

// AaoSubstitutionRepository implements usecase.AaoSubstitutionRepository.
type AaoSubstitutionRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.AaoSubstitutionRepository = (*AaoSubstitutionRepository)(nil)

// NewAaoSubstitutionRepository creates an AaoSubstitutionRepository.
func NewAaoSubstitutionRepository(pool *pgxpool.Pool) *AaoSubstitutionRepository {
	return &AaoSubstitutionRepository{pool: pool}
}

var selectAaoSubstitutions = `SELECT s.id::text, coalesce(s.rule::text, ''), s.unit_type::text, s.substitute::text, s.priority, ` +
	metaColumns("s") + ` FROM aao_substitutions s WHERE s.deleted_at IS NULL`

func scanAaoSubstitution(row pgx.Row) (domain.AaoSubstitution, error) {
	var s domain.AaoSubstitution
	if err := row.Scan(append([]any{&s.ID, &s.RuleID, &s.UnitTypeID, &s.SubstituteID, &s.Priority}, metaDest(&s.Meta)...)...); err != nil {
		return domain.AaoSubstitution{}, fmt.Errorf("scanning AAO substitution: %w", err)
	}

	return s, nil
}

// List returns the active substitutions f selects, by rule (global last),
// unit type, priority and ID.
func (r *AaoSubstitutionRepository) List(ctx context.Context, f domain.AaoSubstitutionFilter) ([]domain.AaoSubstitution, error) {
	rows, err := r.pool.Query(ctx, selectAaoSubstitutions+`
  AND ($1::uuid IS NULL OR s.rule = $1::uuid)
  AND (NOT $2 OR s.rule IS NULL)
ORDER BY s.rule NULLS LAST, s.unit_type, s.priority, s.id`, nullIfEmpty(f.RuleID), f.Global)

	return collect(rows, err, scanAaoSubstitution, "AAO substitutions")
}

// Get returns the active substitution with the UUID id.
func (r *AaoSubstitutionRepository) Get(ctx context.Context, id string) (domain.AaoSubstitution, error) {
	return scanOne(r.pool.QueryRow(ctx, selectAaoSubstitutions+` AND s.id = $1::uuid`, id), scanAaoSubstitution, "AAO substitution", id)
}

// Create inserts s. Its rule, if any, and both unit types must be active.
func (r *AaoSubstitutionRepository) Create(ctx context.Context, s domain.AaoSubstitution) (domain.AaoSubstitution, error) {
	var out domain.AaoSubstitution

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if err := requireSubstitutionRefs(ctx, tx, s, domain.AaoSubstitution{}); err != nil {
			return err
		}

		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO aao_substitutions (rule, unit_type, substitute, priority)
VALUES ($1::uuid, $2::uuid, $3::uuid, $4) RETURNING id::text`,
			nullIfEmpty(s.RuleID), s.UnitTypeID, s.SubstituteID, s.Priority).Scan(&id); err != nil {
			return mapAaoErr(err)
		}

		var err error

		out, err = scanOne(tx.QueryRow(ctx, selectAaoSubstitutions+` AND s.id = $1::uuid`, id), scanAaoSubstitution, "AAO substitution", id)

		return err
	})

	return out, err
}

// Update changes the active substitution with the UUID id as fn decides;
// changed references must be active.
func (r *AaoSubstitutionRepository) Update(ctx context.Context, id string, fn func(*domain.AaoSubstitution) error) (domain.AaoSubstitution, error) {
	var out domain.AaoSubstitution

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		s, err := scanOne(tx.QueryRow(ctx, selectAaoSubstitutions+` AND s.id = $1::uuid FOR UPDATE`, id), scanAaoSubstitution, "AAO substitution", id)
		if err != nil {
			return err
		}

		old := s
		if err := fn(&s); err != nil {
			return err
		}

		if err := requireSubstitutionRefs(ctx, tx, s, old); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `UPDATE aao_substitutions SET rule = $2::uuid, unit_type = $3::uuid, substitute = $4::uuid, priority = $5
WHERE id = $1::uuid`, id, nullIfEmpty(s.RuleID), s.UnitTypeID, s.SubstituteID, s.Priority); err != nil {
			return mapAaoErr(err)
		}

		out, err = scanOne(tx.QueryRow(ctx, selectAaoSubstitutions+` AND s.id = $1::uuid`, id), scanAaoSubstitution, "AAO substitution", id)

		return err
	})

	return out, err
}

// requireSubstitutionRefs checks that the references of s that differ from
// old's are active.
func requireSubstitutionRefs(ctx context.Context, tx pgx.Tx, s, old domain.AaoSubstitution) error {
	if s.RuleID != "" && s.RuleID != old.RuleID {
		if err := requireActive(ctx, tx, "aao_rules", fieldRuleID, s.RuleID); err != nil {
			return err
		}
	}

	if s.UnitTypeID != old.UnitTypeID {
		if err := requireActive(ctx, tx, "unit_types", fieldUnitTypeID, s.UnitTypeID); err != nil {
			return err
		}
	}

	if s.SubstituteID != old.SubstituteID {
		if err := requireActive(ctx, tx, "unit_types", fieldSubstituteID, s.SubstituteID); err != nil {
			return err
		}
	}

	return nil
}

// Delete soft-deletes the active substitution with the UUID id.
func (r *AaoSubstitutionRepository) Delete(ctx context.Context, id string) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error { return softDelete(ctx, tx, "aao_substitutions", id) })
}

// AaoSettingsRepository implements usecase.AaoSettingsRepository.
type AaoSettingsRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.AaoSettingsRepository = (*AaoSettingsRepository)(nil)

// NewAaoSettingsRepository creates an AaoSettingsRepository.
func NewAaoSettingsRepository(pool *pgxpool.Pool) *AaoSettingsRepository {
	return &AaoSettingsRepository{pool: pool}
}

var selectAaoSettings = `SELECT s.proposable_statuses::int[], ` + metaColumns("s") +
	` FROM aao_settings s WHERE s.deleted_at IS NULL`

// getAaoSettings returns the active row, the defaults without one.
func getAaoSettings(ctx context.Context, q rowQuerier, suffix string) (domain.AaoSettings, error) {
	var (
		s     domain.AaoSettings
		codes []int32
	)

	err := q.QueryRow(ctx, selectAaoSettings+suffix).Scan(append([]any{&codes}, metaDest(&s.Meta)...)...)
	if notFound(err) {
		return domain.AaoSettings{ProposableStatuses: domain.DefaultProposableStatuses()}, nil
	}

	if err != nil {
		return domain.AaoSettings{}, fmt.Errorf("selecting AAO settings: %w", err)
	}

	s.ProposableStatuses = make([]int, len(codes))
	for i, c := range codes {
		s.ProposableStatuses[i] = int(c)
	}

	s.ProposableStatuses = slicesx.NonNil(s.ProposableStatuses)

	return s, nil
}

// Get returns the AAO settings.
func (r *AaoSettingsRepository) Get(ctx context.Context) (domain.AaoSettings, error) {
	return getAaoSettings(ctx, r.pool, "")
}

// Update changes the AAO settings as fn decides, inserting the row on the
// first change.
//
//nolint:dupl // the same singleton upsert as MissionSettingsRepository.Update, for another table
func (r *AaoSettingsRepository) Update(ctx context.Context, fn func(*domain.AaoSettings) error) (domain.AaoSettings, error) {
	var out domain.AaoSettings

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		s, err := getAaoSettings(ctx, tx, " FOR UPDATE")
		if err != nil {
			return err
		}

		if err := fn(&s); err != nil {
			return err
		}
		// Two first changes at once: the later one updates the row the
		// earlier inserted.
		if _, err := tx.Exec(ctx, `INSERT INTO aao_settings (proposable_statuses) VALUES ($1::smallint[])
ON CONFLICT ((true)) WHERE deleted_at IS NULL DO UPDATE SET proposable_statuses = EXCLUDED.proposable_statuses`,
			s.ProposableStatuses); err != nil {
			return mapWriteErr(err)
		}

		out, err = getAaoSettings(ctx, tx, "")

		return err
	})

	return out, err
}
