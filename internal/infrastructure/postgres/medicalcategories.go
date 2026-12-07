package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// MedicalCategoryRepository implements usecase.MedicalCategoryRepository.
type MedicalCategoryRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.MedicalCategoryRepository = (*MedicalCategoryRepository)(nil)

// NewMedicalCategoryRepository creates a MedicalCategoryRepository.
func NewMedicalCategoryRepository(pool *pgxpool.Pool) *MedicalCategoryRepository {
	return &MedicalCategoryRepository{pool: pool}
}

var selectMedicalCategories = `SELECT c.id::text, c.name, coalesce(c.parent::text, ''), ` + metaColumns("c") +
	` FROM medical_categories c WHERE c.deleted_at IS NULL`

func scanMedicalCategory(row pgx.Row) (domain.MedicalCategory, error) {
	var c domain.MedicalCategory
	if err := row.Scan(append([]any{&c.ID, &c.Name, &c.ParentID}, metaDest(&c.Meta)...)...); err != nil {
		return domain.MedicalCategory{}, fmt.Errorf("scanning medical category: %w", err)
	}

	return c, nil
}

// List returns a page of active medical categories, newest first.
func (r *MedicalCategoryRepository) List(ctx context.Context, p domain.Page) ([]domain.MedicalCategory, error) {
	rows, err := r.pool.Query(ctx, selectMedicalCategories+`
  AND ($1::uuid IS NULL OR c.id < $1)
ORDER BY c.id DESC LIMIT $2`, nullIfEmpty(p.Before), p.Limit)

	return collect(rows, err, scanMedicalCategory, "medical categories")
}

// Get returns the active medical category with the UUID id.
func (r *MedicalCategoryRepository) Get(ctx context.Context, id string) (domain.MedicalCategory, error) {
	return scanOne(r.pool.QueryRow(ctx, selectMedicalCategories+` AND c.id = $1::uuid`, id),
		scanMedicalCategory, "medical category", id)
}

func (r *MedicalCategoryRepository) get(ctx context.Context, tx pgx.Tx, id string) (domain.MedicalCategory, error) {
	return scanOne(tx.QueryRow(ctx, selectMedicalCategories+` AND c.id = $1::uuid`, id),
		scanMedicalCategory, "medical category", id)
}

// Create inserts c below its (active) parent.
func (r *MedicalCategoryRepository) Create(ctx context.Context, c domain.MedicalCategory) (domain.MedicalCategory, error) {
	var out domain.MedicalCategory

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if c.ParentID != "" {
			if err := requireActive(ctx, tx, "medical_categories", "parent_id", c.ParentID); err != nil {
				return err
			}
		}

		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO medical_categories (name, parent) VALUES ($1, $2::uuid) RETURNING id::text`,
			c.Name, nullIfEmpty(c.ParentID)).Scan(&id); err != nil {
			return mapWriteErr(err)
		}

		var err error

		out, err = r.get(ctx, tx, id)

		return err
	})

	return out, err
}

// Update changes the active medical category with the UUID id as fn decides.
// A new parent must be active and not below the category, which is checked
// with the table locked against concurrent moves, so two moves cannot form
// a cycle together.
func (r *MedicalCategoryRepository) Update(ctx context.Context, id string, fn func(*domain.MedicalCategory) error) (domain.MedicalCategory, error) {
	var out domain.MedicalCategory

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		c, err := scanOne(tx.QueryRow(ctx, selectMedicalCategories+` AND c.id = $1::uuid FOR UPDATE`, id),
			scanMedicalCategory, "medical category", id)
		if err != nil {
			return err
		}

		oldParent := c.ParentID
		if err := fn(&c); err != nil {
			return err
		}

		if c.ParentID != oldParent && c.ParentID != "" {
			if _, err := tx.Exec(ctx, `LOCK TABLE medical_categories IN SHARE ROW EXCLUSIVE MODE`); err != nil {
				return fmt.Errorf("locking medical categories: %w", err)
			}

			if err := requireActive(ctx, tx, "medical_categories", "parent_id", c.ParentID); err != nil {
				return err
			}

			var cycle bool
			if err := tx.QueryRow(ctx, `
WITH RECURSIVE up(id, parent) AS (
    SELECT id, parent FROM medical_categories WHERE id = $1::uuid
    UNION
    SELECT m.id, m.parent FROM medical_categories m JOIN up ON m.id = up.parent
)
SELECT EXISTS (SELECT 1 FROM up WHERE id = $2::uuid)`, c.ParentID, id).Scan(&cycle); err != nil {
				return fmt.Errorf("checking the parents of medical category %q: %w", id, err)
			}

			if cycle {
				return fmt.Errorf("%w: parent_id is below the medical category itself", domain.ErrInvalid)
			}
		}

		if _, err := tx.Exec(ctx, `UPDATE medical_categories SET name = $2, parent = $3::uuid WHERE id = $1::uuid`,
			id, c.Name, nullIfEmpty(c.ParentID)); err != nil {
			return mapWriteErr(err)
		}

		out, err = r.get(ctx, tx, id)

		return err
	})

	return out, err
}

// Delete soft-deletes the active medical category with the UUID id unless it
// has active children.
func (r *MedicalCategoryRepository) Delete(ctx context.Context, id string) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if _, err := r.get(ctx, tx, id); err != nil {
			return err
		}
		// Locks the children, so none is added or moved here meanwhile:
		// those writes check the parent FOR SHARE, which this row lock blocks.
		if _, err := tx.Exec(ctx, `SELECT 1 FROM medical_categories WHERE id = $1::uuid FOR UPDATE`, id); err != nil {
			return fmt.Errorf("locking medical category %q: %w", id, err)
		}

		var children bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM medical_categories WHERE parent = $1::uuid AND deleted_at IS NULL)`,
			id).Scan(&children); err != nil {
			return fmt.Errorf("checking the children of medical category %q: %w", id, err)
		}

		if children {
			return fmt.Errorf("%w: the medical category has subcategories", domain.ErrConflict)
		}

		return softDelete(ctx, tx, "medical_categories", id)
	})
}
