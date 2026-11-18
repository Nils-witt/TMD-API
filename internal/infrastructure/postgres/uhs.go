package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// UHSRepository implements usecase.UHSRepository. Every UHS has a user
// function (user_functions.uhs), written in the same transaction.
type UHSRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.UHSRepository = (*UHSRepository)(nil)

// NewUHSRepository creates a UHSRepository.
func NewUHSRepository(pool *pgxpool.Pool) *UHSRepository {
	return &UHSRepository{pool: pool}
}

const selectUHS = `
SELECT u.id::text, u.name, u.active, coalesce(u.scope::text, ''),
       coalesce((SELECT f.id::text FROM user_functions f WHERE f.uhs = u.id AND f.deleted_at IS NULL), ''),
       (SELECT count(*) FROM patient_uhs s JOIN patients p ON p.id = s.patient AND p.deleted_at IS NULL
        WHERE s.uhs = u.id AND s.released_at IS NULL AND s.deleted_at IS NULL),
       u.address_street, u.address_house_number, u.address_city, u.address_district,
       u.address_object_name, u.address_coordinates,
       u.created_at, u.created_by, u.updated_at, u.updated_by
FROM uhs u
WHERE u.deleted_at IS NULL`

func scanUHS(row pgx.Row) (domain.UHS, error) {
	var u domain.UHS
	var coords []byte
	dest := []any{
		&u.ID, &u.Name, &u.Active, &u.ScopeID, &u.FunctionID, &u.PatientCount,
		&u.Address.Street, &u.Address.HouseNumber, &u.Address.City, &u.Address.District,
		&u.Address.ObjectName, &coords,
	}
	if err := row.Scan(append(dest, metaDest(&u.Meta)...)...); err != nil {
		return domain.UHS{}, fmt.Errorf("scanning UHS: %w", err)
	}
	var err error
	if u.Address.Coordinates, err = decodeCoordinates(coords); err != nil {
		return domain.UHS{}, fmt.Errorf("address of UHS %q: %w", u.ID, err)
	}
	return u, nil
}

// List returns the active UHS matching f, ordered by name.
func (r *UHSRepository) List(ctx context.Context, f domain.UHSFilter) ([]domain.UHS, error) {
	rows, err := r.pool.Query(ctx, selectUHS+`
  AND ($1::text IS NULL OR ($1 = '`+domain.MissionScopeGlobal+`' AND u.scope IS NULL) OR u.scope::text = $1)
  AND (NOT $2::boolean OR u.active)
ORDER BY lower(u.name), u.id`, nullIfEmpty(f.Scope), f.ActiveOnly)
	return collect(rows, err, scanUHS, "UHS")
}

// Get returns the UHS with the UUID id.
func (r *UHSRepository) Get(ctx context.Context, id string) (domain.UHS, error) {
	return scanOne(r.pool.QueryRow(ctx, selectUHS+` AND u.id = $1::uuid`, id), scanUHS, "UHS", id)
}

// Create inserts u with its user function, which may edit patients and
// shows only the responsive UHS view.
func (r *UHSRepository) Create(ctx context.Context, u domain.UHS) (domain.UHS, error) {
	coords, err := encodeCoordinates(u.Address.Coordinates)
	if err != nil {
		return domain.UHS{}, err
	}
	var out domain.UHS
	err = writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if u.ScopeID != "" {
			if err := requireActive(ctx, tx, "scopes", "scope", u.ScopeID); err != nil {
				return err
			}
		}
		var id string
		if err := tx.QueryRow(ctx, `
INSERT INTO uhs (name, active, scope, address_street, address_house_number, address_city, address_district,
    address_object_name, address_coordinates)
VALUES ($1, $2, $3::uuid, $4, $5, $6, $7, $8, $9) RETURNING id::text`,
			u.Name, u.Active, nullIfEmpty(u.ScopeID), u.Address.Street, u.Address.HouseNumber, u.Address.City,
			u.Address.District, u.Address.ObjectName, coords).Scan(&id); err != nil {
			return mapWriteErr(err)
		}
		var fn string
		if err := tx.QueryRow(ctx, `
INSERT INTO user_functions (name, description, uhs, views, responsive_pages)
VALUES ($1, '', $2::uuid, $3, $4) RETURNING id::text`,
			u.Name, id, []string{domain.ViewResponsive}, []string{domain.ResponsivePageUHS}).Scan(&fn); err != nil {
			return mapWriteErr(err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO user_function_permissions (function, permission) VALUES ($1::uuid, $2)`,
			fn, domain.PermissionPatientsEdit); err != nil {
			return mapWriteErr(err)
		}
		var err error
		out, err = scanOne(tx.QueryRow(ctx, selectUHS+` AND u.id = $1::uuid`, id), scanUHS, "UHS", id)
		return err
	})
	return out, err
}

// Update changes the name, active flag and address of the UHS id through
// fn; its function is renamed with it.
func (r *UHSRepository) Update(ctx context.Context, id string, fn func(*domain.UHS) error) (domain.UHS, error) {
	var out domain.UHS
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		u, err := r.lock(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := fn(&u); err != nil {
			return err
		}
		coords, err := encodeCoordinates(u.Address.Coordinates)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
UPDATE uhs SET name = $2, active = $3, address_street = $4, address_house_number = $5, address_city = $6,
    address_district = $7, address_object_name = $8, address_coordinates = $9
WHERE id = $1::uuid`,
			id, u.Name, u.Active, u.Address.Street, u.Address.HouseNumber, u.Address.City, u.Address.District,
			u.Address.ObjectName, coords); err != nil {
			return mapWriteErr(err)
		}
		if _, err := tx.Exec(ctx, `UPDATE user_functions SET name = $2 WHERE uhs = $1::uuid AND deleted_at IS NULL AND name <> $2`,
			id, u.Name); err != nil {
			return mapWriteErr(err)
		}
		out, err = scanOne(tx.QueryRow(ctx, selectUHS+` AND u.id = $1::uuid`, id), scanUHS, "UHS", id)
		return err
	})
	return out, err
}

// Delete soft-deletes the UHS id with its function, unless patients are in
// it (domain.ErrConflict). It returns the function's ID.
func (r *UHSRepository) Delete(ctx context.Context, id string) (string, error) {
	var fnID string
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		u, err := r.lock(ctx, tx, id)
		if err != nil {
			return err
		}
		if u.PatientCount > 0 {
			return fmt.Errorf("%w: %d patients are in UHS %q", domain.ErrConflict, u.PatientCount, u.Name)
		}
		// Releases the stays of deleted patients, which are not counted.
		if _, err := tx.Exec(ctx, `UPDATE patient_uhs SET released_at = now()
WHERE uhs = $1::uuid AND released_at IS NULL AND deleted_at IS NULL`, id); err != nil {
			return fmt.Errorf("releasing the stays of UHS %q: %w", id, mapWriteErr(err))
		}
		if err := softDelete(ctx, tx, "uhs", id); err != nil {
			return mapWriteErr(err)
		}
		fnID = u.FunctionID
		if fnID == "" {
			return nil
		}
		if err := softDelete(ctx, tx, "user_functions", fnID); err != nil {
			return err
		}
		for _, table := range []string{"user_function_permissions", "user_function_groups"} {
			if _, err := tx.Exec(ctx, `UPDATE `+table+` SET deleted_at = now()
WHERE function = $1::uuid AND deleted_at IS NULL`, fnID); err != nil {
				return fmt.Errorf("revoking %s of the function of UHS %q: %w", table, id, err)
			}
		}
		return nil
	})
	return fnID, err
}

// lock locks the UHS id until the transaction ends and returns it.
func (r *UHSRepository) lock(ctx context.Context, tx pgx.Tx, id string) (domain.UHS, error) {
	var one int
	err := tx.QueryRow(ctx, `SELECT 1 FROM uhs WHERE id = $1::uuid AND deleted_at IS NULL FOR UPDATE`, id).Scan(&one)
	if notFound(err) {
		return domain.UHS{}, fmt.Errorf("%w: UHS %q", domain.ErrNotFound, id)
	}
	if err != nil {
		return domain.UHS{}, fmt.Errorf("locking UHS %q: %w", id, err)
	}
	return scanOne(tx.QueryRow(ctx, selectUHS+` AND u.id = $1::uuid`, id), scanUHS, "UHS", id)
}
