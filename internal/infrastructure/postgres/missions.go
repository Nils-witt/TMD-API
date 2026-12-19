package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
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
SELECT ` + missionColumns + `
FROM missions m LEFT JOIN mission_types mt ON mt.id = m.mission_type
WHERE m.deleted_at IS NULL`

// missionColumns are the columns scanMission reads, of missions m and their
// mission type mt.
const missionColumns = `m.id::text, m.occurred_event, m.status, m.tags,
       coalesce(m.mission_type::text, ''), coalesce(mt.group_id::text, ''),
       m.address_street, m.address_house_number, m.address_city, m.address_district,
       m.address_object_name, m.address_coordinates, m.callee, m.callee_phone,
       coalesce(m.scope::text, ''),
       m.destination_street, m.destination_house_number, m.destination_city, m.destination_district,
       m.destination_object_name, m.destination_coordinates,
       m.created_at, m.created_by, m.updated_at, m.updated_by`

// coordinatesJSON is the stored form of domain.Coordinates.
type coordinatesJSON struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

func scanMission(row pgx.Row) (domain.Mission, error) {
	var (
		m                 domain.Mission
		status            string
		coords, dstCoords []byte
	)

	dest := []any{
		&m.ID, &m.OccurredEvent, &status, &m.Tags, &m.TypeID, &m.TypeGroupID,
		&m.Address.Street, &m.Address.HouseNumber, &m.Address.City, &m.Address.District,
		&m.Address.ObjectName, &coords, &m.Callee, &m.CalleePhone, &m.ScopeID,
		&m.Destination.Street, &m.Destination.HouseNumber, &m.Destination.City, &m.Destination.District,
		&m.Destination.ObjectName, &dstCoords,
	}
	if err := row.Scan(append(dest, metaDest(&m.Meta)...)...); err != nil {
		return domain.Mission{}, fmt.Errorf("scanning mission: %w", err)
	}

	m.Status = domain.MissionStatus(status)

	var err error
	if m.Address.Coordinates, err = decodeCoordinates(coords); err != nil {
		return domain.Mission{}, fmt.Errorf("address of mission %q: %w", m.ID, err)
	}

	if m.Destination.Coordinates, err = decodeCoordinates(dstCoords); err != nil {
		return domain.Mission{}, fmt.Errorf("destination of mission %q: %w", m.ID, err)
	}

	return m, nil
}

func decodeCoordinates(b []byte) (*domain.Coordinates, error) {
	if b == nil {
		return nil, nil
	}

	var c coordinatesJSON
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("decoding coordinates: %w", err)
	}

	return &domain.Coordinates{Lat: c.Lat, Lon: c.Lon}, nil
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
  AND ($6::text IS NULL OR ($6 = '`+domain.MissionScopeGlobal+`' AND m.scope IS NULL) OR m.scope::text IN (SELECT scope_subtree($6)))
ORDER BY m.id DESC LIMIT $4`, nullIfEmpty(string(f.Status)), tags, nullIfEmpty(f.Before), f.Limit, closedSince,
		nullIfEmpty(strings.ToLower(f.Scope)))

	return collect(rows, err, scanMission, "missions")
}

// missionTypeName is the "Group / Type" name of m's type, NULL without one.
const missionTypeName = `coalesce((SELECT g.name FROM mission_type_groups g WHERE g.id = mt.group_id) || ' / ' || mt.name, mt.name)`

// detailsVisible holds for the rows whose details the MissionSearch filters
// and sort keys may use: all unless DetailsSince ($17) is set, then not those
// of missions closed before it.
const detailsVisible = `($17::timestamptz IS NULL OR m.status <> 'closed' OR m.updated_at >= $17)`

// searchConditions are the MissionSearch filters on selectMissions' rows,
// with the arguments of searchArgs.
const searchConditions = `
  AND ($1::text IS NULL OR m.status = $1)
  AND ($2::uuid IS NULL OR m.mission_type = $2)
  AND ($3::uuid IS NULL OR mt.group_id = $3)
  AND ($4::text IS NULL OR m.occurred_event ILIKE $4)
  AND ($5::text IS NULL OR (m.address_street ILIKE $5 AND ` + detailsVisible + `))
  AND ($6::text IS NULL OR (m.address_city ILIKE $6 AND ` + detailsVisible + `))
  AND ($7::text IS NULL OR (m.address_district ILIKE $7 AND ` + detailsVisible + `))
  AND ($8::text IS NULL OR (m.address_object_name ILIKE $8 AND ` + detailsVisible + `))
  AND ($9::text IS NULL OR ((m.callee ILIKE $9 OR m.callee_phone ILIKE $9) AND ` + detailsVisible + `))
  AND ($10::text IS NULL OR EXISTS (SELECT 1 FROM unnest(m.tags) t WHERE t ILIKE $10))
  AND ($11::timestamptz IS NULL OR m.created_at >= $11)
  AND ($12::timestamptz IS NULL OR m.created_at < $12)
  AND ($13::text IS NULL OR concat_ws(E'\n', m.id::text, m.occurred_event, ` + missionTypeName + `,
        CASE WHEN ` + detailsVisible + ` THEN concat_ws(E'\n', m.address_street, m.address_house_number,
          m.address_city, m.address_district, m.address_object_name, m.callee, m.callee_phone,
          m.destination_street, m.destination_house_number, m.destination_city, m.destination_district,
          m.destination_object_name) END,
        array_to_string(m.tags, E'\n')) ILIKE $13)
  AND ($14::timestamptz IS NULL OR m.status <> 'closed' OR m.updated_at >= $14)
  AND ($15::text IS NULL OR (` + detailsVisible + ` AND EXISTS (SELECT 1 FROM mission_units mu
        WHERE mu.mission = m.id AND mu.deleted_at IS NULL
          AND (mu.unit_name ILIKE $15 OR mu.unit_call_sign ILIKE $15 OR mu.unit_id ILIKE $15))))
  AND ($16::text IS NULL OR ($16 = '` + domain.MissionScopeGlobal + `' AND m.scope IS NULL) OR m.scope::text IN (SELECT scope_subtree($16)))`

func searchArgs(s domain.MissionSearch) []any {
	var from, to *time.Time
	if !s.CreatedFrom.IsZero() {
		from = &s.CreatedFrom
	}

	if !s.CreatedTo.IsZero() {
		to = &s.CreatedTo
	}

	return []any{
		nullIfEmpty(string(s.Status)), nullIfEmpty(s.TypeID), nullIfEmpty(s.TypeGroupID),
		containsPattern(s.OccurredEvent), containsPattern(s.Street), containsPattern(s.City),
		containsPattern(s.District), containsPattern(s.ObjectName), containsPattern(s.Callee),
		containsPattern(s.Tag), from, to, containsPattern(s.Text), nullIfZero(s.ClosedSince), containsPattern(s.Unit),
		nullIfEmpty(strings.ToLower(s.Scope)), nullIfZero(s.DetailsSince),
	}
}

// nullIfZero returns nil for the zero time, else &t.
func nullIfZero(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}

	return &t
}

// missionSortKeys are the ORDER BY expressions of the sort keys. Those on
// details are NULL where the details are not visible (see detailsVisible).
var missionSortKeys = map[domain.MissionSort]string{
	domain.MissionSortCreated: "m.created_at",
	domain.MissionSortEvent:   "lower(m.occurred_event)",
	domain.MissionSortType:    "lower(coalesce(" + missionTypeName + ", ''))",
	domain.MissionSortLocation: `CASE WHEN ` + detailsVisible + ` THEN lower(concat_ws(', ', nullif(m.address_object_name, ''),
    nullif(btrim(m.address_street || ' ' || m.address_house_number), ''))) END`,
	domain.MissionSortCity:   "CASE WHEN " + detailsVisible + " THEN lower(m.address_city) END",
	domain.MissionSortStatus: "array_position(ARRAY['draft', 'open', 'in-progress', 'done', 'closed'], m.status)",
}

// Search returns the page s.Page of the active missions matching s and the
// number of all matches, both from one snapshot. Text filters are
// case-insensitive substring matches (ILIKE), served by the pg_trgm indexes of
// migration 00023 where one exists for the column.
func (r *MissionRepository) Search(ctx context.Context, s domain.MissionSearch) ([]domain.Mission, int, error) {
	key, ok := missionSortKeys[s.Sort]
	if !ok {
		return nil, 0, fmt.Errorf("unknown mission sort %q", s.Sort)
	}

	dir := "ASC"
	if s.Order == domain.SortDescending {
		dir = "DESC"
	}

	args := searchArgs(s)

	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, 0, fmt.Errorf("searching missions: %w", err)
	}
	// Read-only: rolling back merely ends the snapshot.
	defer func() { _ = tx.Rollback(ctx) }()

	var total int
	if err := tx.QueryRow(ctx, `
SELECT count(*) FROM missions m LEFT JOIN mission_types mt ON mt.id = m.mission_type
WHERE m.deleted_at IS NULL`+searchConditions, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("counting missions: %w", err)
	}

	if total == 0 {
		return nil, 0, nil
	}
	// Newest first among equal keys, so pages do not overlap.
	rows, err := tx.Query(ctx, selectMissions+searchConditions+`
ORDER BY `+key+` `+dir+`, m.id DESC LIMIT $18 OFFSET $19`,
		append(args, s.PageSize, (s.Page-1)*s.PageSize)...)

	missions, err := collect(rows, err, scanMission, "missions")
	if err != nil {
		return nil, 0, err
	}

	return missions, total, nil
}

// containsPattern returns an ILIKE pattern matching values that contain s
// literally, or nil for an empty s.
func containsPattern(s string) *string {
	if s == "" {
		return nil
	}

	p := "%" + likeEscaper.Replace(s) + "%"

	return &p
}

// likeEscaper escapes the LIKE wildcards with LIKE's default escape character.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// Get returns the active mission with the UUID id.
func (r *MissionRepository) Get(ctx context.Context, id string) (domain.Mission, error) {
	return scanOne(r.pool.QueryRow(ctx, selectMissions+` AND m.id = $1::uuid`, id), scanMission, "mission", id)
}

// Create inserts m. Its mission type and scope, if any, must be active.
func (r *MissionRepository) Create(ctx context.Context, m domain.Mission) (domain.Mission, error) {
	var out domain.Mission

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		id, err := insertMission(ctx, tx, m)
		if err != nil {
			return err
		}

		out, err = scanOne(tx.QueryRow(ctx, selectMissions+` AND m.id = $1::uuid`, id), scanMission, "mission", id)

		return err
	})

	return out, err
}

// insertMission inserts m and returns its ID. Its mission type and scope,
// if any, must be active.
func insertMission(ctx context.Context, tx pgx.Tx, m domain.Mission) (string, error) {
	coords, err := encodeCoordinates(m.Address.Coordinates)
	if err != nil {
		return "", err
	}

	dstCoords, err := encodeCoordinates(m.Destination.Coordinates)
	if err != nil {
		return "", err
	}

	if m.TypeID != "" {
		if err := requireActive(ctx, tx, "mission_types", "mission_type", m.TypeID); err != nil {
			return "", err
		}
	}

	if m.ScopeID != "" {
		if err := requireActive(ctx, tx, "scopes", "scope", m.ScopeID); err != nil {
			return "", err
		}
	}

	var id string
	if err := tx.QueryRow(ctx, `
INSERT INTO missions (occurred_event, status, tags, mission_type,
    address_street, address_house_number, address_city, address_district,
    address_object_name, address_coordinates, callee, callee_phone, scope,
    destination_street, destination_house_number, destination_city, destination_district,
    destination_object_name, destination_coordinates)
VALUES ($1, $2, $3, $4::uuid, $5, $6, $7, $8, $9, $10, $11, $12, $13::uuid, $14, $15, $16, $17, $18, $19)
RETURNING id::text`,
		m.OccurredEvent, string(m.Status), m.Tags, nullIfEmpty(m.TypeID),
		m.Address.Street, m.Address.HouseNumber, m.Address.City, m.Address.District,
		m.Address.ObjectName, coords, m.Callee, m.CalleePhone, nullIfEmpty(m.ScopeID),
		m.Destination.Street, m.Destination.HouseNumber, m.Destination.City, m.Destination.District,
		m.Destination.ObjectName, dstCoords,
	).Scan(&id); err != nil {
		return "", mapWriteErr(err)
	}

	return id, nil
}

// Update changes the active mission with the UUID id as fn decides. A new
// mission type or scope must be active.
func (r *MissionRepository) Update(ctx context.Context, id string, fn func(*domain.Mission) error) (domain.Mission, error) {
	var out domain.Mission

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		m, err := scanOne(tx.QueryRow(ctx, selectMissions+` AND m.id = $1::uuid FOR UPDATE OF m`, id), scanMission, "mission", id)
		if err != nil {
			return err
		}

		oldType, oldScope := m.TypeID, m.ScopeID
		if err := fn(&m); err != nil {
			return err
		}

		if m.TypeID != oldType && m.TypeID != "" {
			if err := requireActive(ctx, tx, "mission_types", "mission_type", m.TypeID); err != nil {
				return err
			}
		}

		if m.ScopeID != oldScope && m.ScopeID != "" {
			if err := requireActive(ctx, tx, "scopes", "scope", m.ScopeID); err != nil {
				return err
			}
		}

		coords, err := encodeCoordinates(m.Address.Coordinates)
		if err != nil {
			return err
		}

		dstCoords, err := encodeCoordinates(m.Destination.Coordinates)
		if err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
UPDATE missions SET occurred_event = $2, status = $3, tags = $4, mission_type = $5::uuid,
    address_street = $6, address_house_number = $7, address_city = $8, address_district = $9,
    address_object_name = $10, address_coordinates = $11, callee = $12, callee_phone = $13,
    scope = $14::uuid, destination_street = $15, destination_house_number = $16,
    destination_city = $17, destination_district = $18, destination_object_name = $19,
    destination_coordinates = $20
WHERE id = $1::uuid`,
			id, m.OccurredEvent, string(m.Status), m.Tags, nullIfEmpty(m.TypeID),
			m.Address.Street, m.Address.HouseNumber, m.Address.City, m.Address.District,
			m.Address.ObjectName, coords, m.Callee, m.CalleePhone, nullIfEmpty(m.ScopeID),
			m.Destination.Street, m.Destination.HouseNumber, m.Destination.City, m.Destination.District,
			m.Destination.ObjectName, dstCoords,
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
