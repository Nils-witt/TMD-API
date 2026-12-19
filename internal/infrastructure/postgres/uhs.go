package postgres

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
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
	var (
		u      domain.UHS
		coords []byte
	)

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
  AND ($1::text IS NULL OR ($1 = '`+domain.MissionScopeGlobal+`' AND u.scope IS NULL) OR u.scope::text IN (SELECT scope_subtree($1)))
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

// Statistics counts the patients of the UHS matching f (and only uhsID if
// set): those in them now, and their stays and transport requests in
// [since, until). Stays of deleted patients and removed stays (released
// with a reason: assigned in error or never came) do not count. Read in one
// snapshot so the figures agree.
func (r *UHSRepository) Statistics(ctx context.Context, f domain.UHSFilter, uhsID string, since, until time.Time) ([]domain.UHSStatistics, error) {
	var out []domain.UHSStatistics

	err := pgx.BeginTxFunc(ctx, r.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, selectUHS+`
  AND ($1::text IS NULL OR ($1 = '`+domain.MissionScopeGlobal+`' AND u.scope IS NULL) OR u.scope::text IN (SELECT scope_subtree($1)))
  AND ($2::uuid IS NULL OR u.id = $2::uuid)
ORDER BY lower(u.name), u.id`, nullIfEmpty(f.Scope), nullIfEmpty(uhsID))

		list, err := collect(rows, err, scanUHS, "UHS")
		if err != nil {
			return err
		}

		out = make([]domain.UHSStatistics, len(list))
		byID := make(map[string]*domain.UHSStatistics, len(list))

		ids := make([]string, len(list))
		for i, u := range list {
			out[i] = domain.UHSStatistics{
				UHSID: u.ID, Name: u.Name, Active: u.Active,
				Critical:        map[domain.PatientCriticalCategory]int{},
				Medical:         []domain.UHSCategoryCount{},
				ArrivalsPerHour: hourBuckets(since, until),
			}
			byID[u.ID] = &out[i]
			ids[i] = u.ID
		}

		if len(ids) == 0 {
			return nil
		}

		q := statsQuery{ids: ids, byID: byID, since: since, until: until}
		for _, step := range []func(context.Context, pgx.Tx, statsQuery) error{
			currentStatistics, stayStatistics, arrivalStatistics, transportStatistics,
		} {
			if err := step(ctx, tx, q); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("counting the UHS statistics: %w", err)
	}

	return out, nil
}

// statsQuery is what the statistics steps count: the UHS ids, their
// statistics by id, which the steps fill in, and the window [since, until).
type statsQuery struct {
	ids          []string
	byID         map[string]*domain.UHSStatistics
	since, until time.Time
}

// hourBuckets returns a zero count for every hour from the one since falls
// in up to until.
func hourBuckets(since, until time.Time) []domain.UHSHourCount {
	var out []domain.UHSHourCount
	for h := since.UTC().Truncate(time.Hour); h.Before(until); h = h.Add(time.Hour) {
		out = append(out, domain.UHSHourCount{Hour: h})
	}

	return out
}

// currentStatistics counts the patients in the UHS now.
func currentStatistics(ctx context.Context, tx pgx.Tx, q statsQuery) error {
	rows, err := tx.Query(ctx, `
SELECT s.uhs::text, s.arrived_at IS NULL, p.critical_category, coalesce(p.medical_category::text, ''), count(*)
FROM patient_uhs s JOIN patients p ON p.id = s.patient AND p.deleted_at IS NULL
WHERE s.uhs = ANY($1::uuid[]) AND s.released_at IS NULL AND s.deleted_at IS NULL
GROUP BY 1, 2, 3, 4`, q.ids)
	if err != nil {
		return fmt.Errorf("counting the current patients: %w", err)
	}
	defer rows.Close()

	medical := map[string]map[string]int{}

	for rows.Next() {
		var (
			id, category, medicalID string
			inbound                 bool
			n                       int
		)
		if err := rows.Scan(&id, &inbound, &category, &medicalID, &n); err != nil {
			return fmt.Errorf("scanning the current patients: %w", err)
		}

		st := q.byID[id]
		if inbound {
			st.Inbound += n
		} else {
			st.Arrived += n
		}

		st.Critical[domain.PatientCriticalCategory(category)] += n

		if medical[id] == nil {
			medical[id] = map[string]int{}
		}

		medical[id][medicalID] += n
	}

	if err := rows.Err(); err != nil {
		return fmt.Errorf("reading the current patients: %w", err)
	}

	for id, counts := range medical {
		st := q.byID[id]
		for c, n := range counts {
			st.Medical = append(st.Medical, domain.UHSCategoryCount{CategoryID: c, Count: n})
		}

		slices.SortFunc(st.Medical, func(a, b domain.UHSCategoryCount) int {
			if a.Count != b.Count {
				return b.Count - a.Count
			}

			return strings.Compare(a.CategoryID, b.CategoryID)
		})
	}

	return nil
}

// stayStatistics counts the stays that began or ended in the window. A
// move ends a stay and begins the next in one transaction, so the next
// stay of the patient begins when it ended.
func stayStatistics(ctx context.Context, tx pgx.Tx, q statsQuery) error {
	rows, err := tx.Query(ctx, `
WITH stays AS (
    SELECT s.uhs, s.assigned_at, s.arrived_at, s.released_at, s.checked_out_by,
           s.released_at >= $2 AND s.released_at < $3 AS ended,
           EXISTS (SELECT 1 FROM patient_uhs n
                   WHERE n.patient = s.patient AND n.id <> s.id AND n.deleted_at IS NULL
                     AND n.assigned_at = s.released_at) AS moved
    FROM patient_uhs s JOIN patients p ON p.id = s.patient AND p.deleted_at IS NULL
    WHERE s.uhs = ANY($1::uuid[]) AND s.deleted_at IS NULL AND s.release_reason IS NULL
      AND ((s.assigned_at >= $2 AND s.assigned_at < $3) OR (s.released_at >= $2 AND s.released_at < $3))
)
SELECT uhs::text,
       count(*) FILTER (WHERE assigned_at >= $2 AND assigned_at < $3),
       count(*) FILTER (WHERE ended AND checked_out_by IS NOT NULL),
       count(*) FILTER (WHERE ended AND checked_out_by IS NULL AND moved),
       avg(extract(epoch FROM released_at - arrived_at)) FILTER (WHERE ended AND checked_out_by IS NOT NULL)
FROM stays
GROUP BY 1`, q.ids, q.since, q.until)
	if err != nil {
		return fmt.Errorf("counting the stays: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var (
			id                          string
			admitted, checkedOut, moved int
			avgSeconds                  *float64
		)
		if err := rows.Scan(&id, &admitted, &checkedOut, &moved, &avgSeconds); err != nil {
			return fmt.Errorf("scanning the stays: %w", err)
		}

		st := q.byID[id]
		st.Admitted, st.CheckedOut, st.MovedOut = admitted, checkedOut, moved

		if avgSeconds != nil {
			d := time.Duration(*avgSeconds * float64(time.Second))
			st.AvgStay = &d
		}
	}

	if err := rows.Err(); err != nil {
		return fmt.Errorf("reading the stays: %w", err)
	}

	return nil
}

// arrivalStatistics counts the arrivals per hour of the window.
func arrivalStatistics(ctx context.Context, tx pgx.Tx, q statsQuery) error {
	rows, err := tx.Query(ctx, `
SELECT s.uhs::text, date_trunc('hour', s.arrived_at AT TIME ZONE 'UTC'), count(*)
FROM patient_uhs s JOIN patients p ON p.id = s.patient AND p.deleted_at IS NULL
WHERE s.uhs = ANY($1::uuid[]) AND s.deleted_at IS NULL AND s.release_reason IS NULL AND s.arrived_at >= $2 AND s.arrived_at < $3
GROUP BY 1, 2`, q.ids, q.since, q.until)
	if err != nil {
		return fmt.Errorf("counting the arrivals: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var (
			id   string
			hour time.Time
			n    int
		)
		if err := rows.Scan(&id, &hour, &n); err != nil {
			return fmt.Errorf("scanning the arrivals: %w", err)
		}

		buckets := q.byID[id].ArrivalsPerHour

		hour = time.Date(hour.Year(), hour.Month(), hour.Day(), hour.Hour(), 0, 0, 0, time.UTC)
		if i := int(hour.Sub(buckets[0].Hour) / time.Hour); i >= 0 && i < len(buckets) {
			buckets[i].Count += n
		}
	}

	if err := rows.Err(); err != nil {
		return fmt.Errorf("reading the arrivals: %w", err)
	}

	return nil
}

// transportStatistics counts the transport requests made in the window.
func transportStatistics(ctx context.Context, tx pgx.Tx, q statsQuery) error {
	rows, err := tx.Query(ctx, `
SELECT t.uhs::text, count(*)
FROM transport_requests t JOIN patients p ON p.id = t.patient AND p.deleted_at IS NULL
WHERE t.uhs = ANY($1::uuid[]) AND t.deleted_at IS NULL AND t.created_at >= $2 AND t.created_at < $3
GROUP BY 1`, q.ids, q.since, q.until)
	if err != nil {
		return fmt.Errorf("counting the transport requests: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var (
			id string
			n  int
		)
		if err := rows.Scan(&id, &n); err != nil {
			return fmt.Errorf("scanning the transport requests: %w", err)
		}

		q.byID[id].Transports = n
	}

	if err := rows.Err(); err != nil {
		return fmt.Errorf("reading the transport requests: %w", err)
	}

	return nil
}
