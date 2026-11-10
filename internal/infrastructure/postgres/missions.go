package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// MissionRepository implements usecase.MissionRepository.
type MissionRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.MissionRepository = (*MissionRepository)(nil)

// NewMissionRepository creates a MissionRepository.
func NewMissionRepository(pool *pgxpool.Pool) *MissionRepository {
	return &MissionRepository{pool: pool}
}

// selectMissions selects active missions m with the group of their type.
// Append conditions with AND; lock with FOR UPDATE/SHARE OF m.
const selectMissions = `
SELECT m.id::text, m.occurred_event, m.status, m.tags,
       coalesce(m.mission_type::text, ''), coalesce(mt.group_id::text, ''),
       m.address_street, m.address_house_number, m.address_city, m.address_district,
       m.address_object_name, m.address_coordinates, m.callee, m.callee_phone,
       m.created_at, m.created_by, m.updated_at, m.updated_by
FROM missions m LEFT JOIN mission_types mt ON mt.id = m.mission_type
WHERE m.deleted_at IS NULL`

// coordinatesJSON is the stored form of domain.Coordinates.
type coordinatesJSON struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

func scanMission(row pgx.Row) (domain.Mission, error) {
	var (
		m      domain.Mission
		status string
		coords []byte
	)
	dest := []any{
		&m.ID, &m.OccurredEvent, &status, &m.Tags, &m.TypeID, &m.TypeGroupID,
		&m.Address.Street, &m.Address.HouseNumber, &m.Address.City, &m.Address.District,
		&m.Address.ObjectName, &coords, &m.Callee, &m.CalleePhone,
	}
	if err := row.Scan(append(dest, metaDest(&m.Meta)...)...); err != nil {
		return domain.Mission{}, fmt.Errorf("scanning mission: %w", err)
	}
	m.Status = domain.MissionStatus(status)
	if coords != nil {
		var c coordinatesJSON
		if err := json.Unmarshal(coords, &c); err != nil {
			return domain.Mission{}, fmt.Errorf("decoding coordinates of mission %q: %w", m.ID, err)
		}
		m.Address.Coordinates = &domain.Coordinates{Lat: c.Lat, Lon: c.Lon}
	}
	return m, nil
}

func encodeCoordinates(c *domain.Coordinates) ([]byte, error) {
	if c == nil {
		return nil, nil
	}
	b, err := json.Marshal(coordinatesJSON{Lat: c.Lat, Lon: c.Lon})
	if err != nil {
		return nil, fmt.Errorf("encoding coordinates: %w", err)
	}
	return b, nil
}

// List returns a page of active missions matching f, newest first. Closed
// missions last updated before f.ClosedSince (if set) are omitted.
func (r *MissionRepository) List(ctx context.Context, f domain.MissionFilter) ([]domain.Mission, error) {
	var tags []string
	if len(f.Tags) > 0 {
		tags = f.Tags
	}
	var closedSince *time.Time
	if !f.ClosedSince.IsZero() {
		closedSince = &f.ClosedSince
	}
	rows, err := r.pool.Query(ctx, selectMissions+`
  AND ($1::text IS NULL OR m.status = $1)
  AND ($2::text[] IS NULL OR m.tags @> $2)
  AND ($3::uuid IS NULL OR m.id < $3)
  AND ($5::timestamptz IS NULL OR m.status <> 'closed' OR m.updated_at >= $5)
ORDER BY m.id DESC LIMIT $4`, nullIfEmpty(string(f.Status)), tags, nullIfEmpty(f.Before), f.Limit, closedSince)
	return collect(rows, err, scanMission, "missions")
}

// Get returns the active mission with the UUID id.
func (r *MissionRepository) Get(ctx context.Context, id string) (domain.Mission, error) {
	return scanOne(r.pool.QueryRow(ctx, selectMissions+` AND m.id = $1::uuid`, id), scanMission, "mission", id)
}

// Create inserts m. Its mission type, if any, must be active.
func (r *MissionRepository) Create(ctx context.Context, m domain.Mission) (domain.Mission, error) {
	coords, err := encodeCoordinates(m.Address.Coordinates)
	if err != nil {
		return domain.Mission{}, err
	}
	var out domain.Mission
	err = writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if m.TypeID != "" {
			if err := requireActive(ctx, tx, "mission_types", "mission_type", m.TypeID); err != nil {
				return err
			}
		}
		var id string
		if err := tx.QueryRow(ctx, `
INSERT INTO missions (occurred_event, status, tags, mission_type,
    address_street, address_house_number, address_city, address_district,
    address_object_name, address_coordinates, callee, callee_phone)
VALUES ($1, $2, $3, $4::uuid, $5, $6, $7, $8, $9, $10, $11, $12)
RETURNING id::text`,
			m.OccurredEvent, string(m.Status), m.Tags, nullIfEmpty(m.TypeID),
			m.Address.Street, m.Address.HouseNumber, m.Address.City, m.Address.District,
			m.Address.ObjectName, coords, m.Callee, m.CalleePhone,
		).Scan(&id); err != nil {
			return mapWriteErr(err)
		}
		var err error
		out, err = scanOne(tx.QueryRow(ctx, selectMissions+` AND m.id = $1::uuid`, id), scanMission, "mission", id)
		return err
	})
	return out, err
}

// Update changes the active mission with the UUID id as fn decides. A new
// mission type must be active.
func (r *MissionRepository) Update(ctx context.Context, id string, fn func(*domain.Mission) error) (domain.Mission, error) {
	var out domain.Mission
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		m, err := scanOne(tx.QueryRow(ctx, selectMissions+` AND m.id = $1::uuid FOR UPDATE OF m`, id), scanMission, "mission", id)
		if err != nil {
			return err
		}
		oldType := m.TypeID
		if err := fn(&m); err != nil {
			return err
		}
		if m.TypeID != oldType && m.TypeID != "" {
			if err := requireActive(ctx, tx, "mission_types", "mission_type", m.TypeID); err != nil {
				return err
			}
		}
		coords, err := encodeCoordinates(m.Address.Coordinates)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
UPDATE missions SET occurred_event = $2, status = $3, tags = $4, mission_type = $5::uuid,
    address_street = $6, address_house_number = $7, address_city = $8, address_district = $9,
    address_object_name = $10, address_coordinates = $11, callee = $12, callee_phone = $13
WHERE id = $1::uuid`,
			id, m.OccurredEvent, string(m.Status), m.Tags, nullIfEmpty(m.TypeID),
			m.Address.Street, m.Address.HouseNumber, m.Address.City, m.Address.District,
			m.Address.ObjectName, coords, m.Callee, m.CalleePhone,
		); err != nil {
			return mapWriteErr(err)
		}
		out, err = scanOne(tx.QueryRow(ctx, selectMissions+` AND m.id = $1::uuid`, id), scanMission, "mission", id)
		return err
	})
	return out, err
}

// Delete soft-deletes the active mission with the UUID id if check allows it.
func (r *MissionRepository) Delete(ctx context.Context, id string, check func(domain.Mission) error) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		m, err := scanOne(tx.QueryRow(ctx, selectMissions+` AND m.id = $1::uuid FOR UPDATE OF m`, id), scanMission, "mission", id)
		if err != nil {
			return err
		}
		if err := check(m); err != nil {
			return err
		}
		return softDelete(ctx, tx, "missions", id)
	})
}

// lockMission returns the active mission with the UUID id, locked against
// changes until the transaction ends, after guard approved it. A missing
// mission yields domain.ErrInvalidReference.
func lockMission(ctx context.Context, tx pgx.Tx, id string, guard usecase.MissionGuard) error {
	m, err := scanMission(tx.QueryRow(ctx, selectMissions+` AND m.id = $1::uuid FOR SHARE OF m`, id))
	if notFound(err) {
		return fmt.Errorf("%w: mission %q does not exist", domain.ErrInvalidReference, id)
	}
	if err != nil {
		return fmt.Errorf("locking mission %q: %w", id, err)
	}
	return guard(m)
}
