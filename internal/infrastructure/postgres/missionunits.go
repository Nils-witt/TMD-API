package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// MissionUnitRepository implements usecase.MissionUnitRepository.
// Assignments of deleted missions are invisible.
type MissionUnitRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.MissionUnitRepository = (*MissionUnitRepository)(nil)

// NewMissionUnitRepository creates a MissionUnitRepository.
func NewMissionUnitRepository(pool *pgxpool.Pool) *MissionUnitRepository {
	return &MissionUnitRepository{pool: pool}
}

const selectMissionUnits = `
SELECT u.id::text, u.mission::text, u.unit_id, u.unit_name, u.unit_call_sign, u.unit_function,
       u.aao_assigned, coalesce(u.aao_substitutes::text, ''), u.released_at, u.released_by,
       u.created_at, u.created_by, u.updated_at, u.updated_by
FROM mission_units u JOIN missions m ON m.id = u.mission AND m.deleted_at IS NULL
WHERE u.deleted_at IS NULL`

// The partial unique index that keeps a unit on one mission at a time.
const activeUnitIndex = "mission_units_active_unit"

func scanMissionUnit(row pgx.Row) (domain.MissionUnit, error) {
	var u domain.MissionUnit

	dest := []any{&u.ID, &u.MissionID, &u.UnitID, &u.UnitName, &u.UnitCallSign, &u.UnitFunction, &u.AaoAssigned, &u.AaoSubstitutes, &u.ReleasedAt, &u.ReleasedBy}
	if err := row.Scan(append(dest, metaDest(&u.Meta)...)...); err != nil {
		return domain.MissionUnit{}, fmt.Errorf("scanning mission unit: %w", err)
	}

	return u, nil
}

// List returns a page of the mission's assignments (released included), or
// of every current one, newest first.
func (r *MissionUnitRepository) List(ctx context.Context, f domain.MissionUnitFilter) ([]domain.MissionUnit, error) {
	rows, err := r.pool.Query(ctx, selectMissionUnits+`
  AND ($1::uuid IS NULL OR u.mission = $1::uuid)
  AND (NOT $2 OR u.released_at IS NULL)
  AND ($3::uuid IS NULL OR u.id < $3)
ORDER BY u.id DESC LIMIT $4`, nullIfEmpty(f.MissionID), f.Active, nullIfEmpty(f.Before), f.Limit)

	return collect(rows, err, scanMissionUnit, "mission units")
}

// Get returns the assignment with the UUID id.
func (r *MissionUnitRepository) Get(ctx context.Context, id string) (domain.MissionUnit, error) {
	return scanOne(r.pool.QueryRow(ctx, selectMissionUnits+` AND u.id = $1::uuid`, id), scanMissionUnit, "mission unit", id)
}

// ActiveForUnit returns the unit's current assignment.
func (r *MissionUnitRepository) ActiveForUnit(ctx context.Context, unitID string) (domain.MissionUnit, error) {
	return scanOne(r.pool.QueryRow(ctx, selectMissionUnits+` AND u.unit_id = $1 AND u.released_at IS NULL`, unitID),
		scanMissionUnit, "assignment of unit", unitID)
}

// ActiveOfMission returns the mission's current assignments.
func (r *MissionUnitRepository) ActiveOfMission(ctx context.Context, missionID string) ([]domain.MissionUnit, error) {
	rows, err := r.pool.Query(ctx, selectMissionUnits+` AND u.mission = $1::uuid AND u.released_at IS NULL ORDER BY u.id`, missionID)

	return collect(rows, err, scanMissionUnit, "mission units")
}

// AssignedUnitIDs returns the units with a current assignment. It selects
// what the unique index that keeps a unit on one mission covers, so it
// counts the assignments of deleted missions too.
func (r *MissionUnitRepository) AssignedUnitIDs(ctx context.Context) ([]string, error) {
	rows, err := r.pool.Query(ctx, `SELECT unit_id FROM mission_units WHERE released_at IS NULL`)
	if err != nil {
		return nil, fmt.Errorf("listing assigned units: %w", err)
	}

	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("scanning assigned units: %w", err)
	}

	return ids, nil
}

// Create inserts mu after guard approved its mission. An AaoSubstitutes
// type must exist; it may be deleted, since the assignment only records it.
func (r *MissionUnitRepository) Create(ctx context.Context, mu domain.MissionUnit, guard usecase.MissionGuard) (domain.MissionUnit, error) {
	var out domain.MissionUnit

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if err := lockMission(ctx, tx, mu.MissionID, guard); err != nil {
			return err
		}

		var id string
		if err := tx.QueryRow(ctx, `
INSERT INTO mission_units (mission, unit_id, unit_name, unit_call_sign, unit_function, aao_assigned, aao_substitutes)
VALUES ($1::uuid, $2, $3, $4, $5, $6, $7::uuid) RETURNING id::text`,
			mu.MissionID, mu.UnitID, mu.UnitName, mu.UnitCallSign, mu.UnitFunction,
			mu.AaoAssigned, nullIfEmpty(mu.AaoSubstitutes)).Scan(&id); err != nil {
			return mapMissionUnitErr(err)
		}

		var err error

		out, err = scanOne(tx.QueryRow(ctx, selectMissionUnits+` AND u.id = $1::uuid`, id), scanMissionUnit, "mission unit", id)

		return err
	})

	return out, err
}

// Release releases the assignment with the UUID id for by, after guard
// approved its mission.
func (r *MissionUnitRepository) Release(ctx context.Context, id, by string, guard usecase.MissionGuard) (domain.MissionUnit, error) {
	var out domain.MissionUnit

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		u, err := scanOne(tx.QueryRow(ctx, selectMissionUnits+` AND u.id = $1::uuid FOR UPDATE OF u`, id), scanMissionUnit, "mission unit", id)
		if err != nil {
			return err
		}

		if err := lockMission(ctx, tx, u.MissionID, guard); err != nil {
			return err
		}

		if u.ReleasedAt != nil {
			return fmt.Errorf("%w: the unit is released already", domain.ErrConflict)
		}

		if _, err := tx.Exec(ctx, `UPDATE mission_units SET released_at = now(), released_by = $2 WHERE id = $1::uuid`, id, by); err != nil {
			return mapWriteErr(err)
		}

		out, err = scanOne(tx.QueryRow(ctx, selectMissionUnits+` AND u.id = $1::uuid`, id), scanMissionUnit, "mission unit", id)

		return err
	})

	return out, err
}

// mapMissionUnitErr reports a unit already on a mission as a conflict, not
// as the duplicate name mapWriteErr assumes.
func mapMissionUnitErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == activeUnitIndex {
		return fmt.Errorf("%w: the unit is assigned to another mission", domain.ErrConflict)
	}

	return mapWriteErr(err)
}
