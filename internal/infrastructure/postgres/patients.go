package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// PatientRepository implements usecase.PatientRepository. Empty text fields
// are stored as NULL.
type PatientRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.PatientRepository = (*PatientRepository)(nil)

// NewPatientRepository creates a PatientRepository.
func NewPatientRepository(pool *pgxpool.Pool) *PatientRepository {
	return &PatientRepository{pool: pool}
}

// selectPatients selects the active patients with their active links to
// active missions (l), and when the last of those missions closed, NULL while
// one is open.
const selectPatients = `
SELECT p.id::text, coalesce(p.first_name, ''), coalesce(p.last_name, ''), p.birth_date, coalesce(p.event, ''),
       coalesce(l.link_ids, '{}'), coalesce(l.mission_ids, '{}'), coalesce(l.linked_at, '{}'),
       coalesce(l.mission_scopes, '{}'), coalesce(l.mission_names, '{}'), l.closed_at,
       p.created_at, p.created_by, p.updated_at, p.updated_by
FROM patients p
LEFT JOIN LATERAL (
    SELECT array_agg(pm.id::text ORDER BY pm.id) AS link_ids,
           array_agg(pm.mission::text ORDER BY pm.id) AS mission_ids,
           array_agg(pm.created_at ORDER BY pm.id) AS linked_at,
           array_agg(coalesce(m.scope::text, '') ORDER BY pm.id) AS mission_scopes,
           array_agg(m.occurred_event ORDER BY pm.id) AS mission_names,
           CASE WHEN bool_and(m.status = 'closed') THEN max(m.updated_at) END AS closed_at
    FROM patient_missions pm JOIN missions m ON m.id = pm.mission AND m.deleted_at IS NULL
    WHERE pm.patient = p.id AND pm.deleted_at IS NULL
) l ON true
WHERE p.deleted_at IS NULL`

func scanPatient(row pgx.Row) (domain.Patient, error) {
	var p domain.Patient
	var linkIDs, missionIDs, scopes, names []string
	var linkedAt []time.Time
	dest := []any{
		&p.ID, &p.FirstName, &p.LastName, &p.BirthDate, &p.Event, &linkIDs, &missionIDs, &linkedAt,
		&scopes, &names, &p.ClosedAt,
	}
	if err := row.Scan(append(dest, metaDest(&p.Meta)...)...); err != nil {
		return domain.Patient{}, fmt.Errorf("scanning patient: %w", err)
	}
	if len(linkIDs) != len(missionIDs) || len(linkIDs) != len(linkedAt) || len(linkIDs) != len(scopes) || len(linkIDs) != len(names) {
		return domain.Patient{}, fmt.Errorf("scanning patient %q: mismatched links", p.ID)
	}
	p.Missions = make([]domain.PatientMission, len(linkIDs))
	for i := range linkIDs {
		p.Missions[i] = domain.PatientMission{
			ID: linkIDs[i], PatientID: p.ID, MissionID: missionIDs[i], CreatedAt: linkedAt[i],
			MissionScopeID: scopes[i], MissionName: names[i],
		}
	}
	return p, nil
}

// List returns a page of the patients matching f, newest first.
func (r *PatientRepository) List(ctx context.Context, f domain.PatientFilter) ([]domain.Patient, error) {
	var words []string
	for _, w := range f.Words {
		words = append(words, *containsPattern(w))
	}
	rows, err := r.pool.Query(ctx, selectPatients+`
  AND ($1::uuid IS NULL OR EXISTS (SELECT 1 FROM patient_missions pm
        WHERE pm.patient = p.id AND pm.mission = $1 AND pm.deleted_at IS NULL))
  AND ($2::text IS NULL OR EXISTS (SELECT 1 FROM patient_missions pm
        JOIN missions m ON m.id = pm.mission AND m.deleted_at IS NULL
        WHERE pm.patient = p.id AND pm.deleted_at IS NULL
          AND (($2 = '`+domain.MissionScopeGlobal+`' AND m.scope IS NULL) OR m.scope::text = $2)))
  AND ($3::text[] IS NULL OR NOT EXISTS (SELECT 1 FROM unnest($3::text[]) w
        WHERE NOT coalesce(p.first_name ILIKE w OR p.last_name ILIKE w, false)))
  AND ($4::text IS NULL OR p.event ILIKE $4)
  AND ($5::boolean OR l.closed_at IS NULL)
  AND ($6::timestamptz IS NULL OR l.closed_at IS NULL OR l.closed_at >= $6)
  AND ($7::uuid IS NULL OR p.id < $7)
ORDER BY p.id DESC LIMIT $8`,
		nullIfEmpty(f.MissionID), nullIfEmpty(f.Scope), words, containsPattern(f.Event), f.IncludeClosed,
		nullIfZero(f.VisibleSince), nullIfEmpty(f.Before), f.Limit)
	return collect(rows, err, scanPatient, "patients")
}

// Get returns the active patient with the UUID id.
func (r *PatientRepository) Get(ctx context.Context, id string) (domain.Patient, error) {
	return scanOne(r.pool.QueryRow(ctx, selectPatients+` AND p.id = $1::uuid`, id), scanPatient, "patient", id)
}

// Link returns the link with the UUID id, removed ones included.
func (r *PatientRepository) Link(ctx context.Context, id string) (domain.PatientMission, error) {
	return scanOne(r.pool.QueryRow(ctx, `
SELECT id::text, patient::text, mission::text, created_at, deleted_at FROM patient_missions WHERE id = $1::uuid`, id),
		func(row pgx.Row) (domain.PatientMission, error) {
			var l domain.PatientMission
			if err := row.Scan(&l.ID, &l.PatientID, &l.MissionID, &l.CreatedAt, &l.DeletedAt); err != nil {
				return domain.PatientMission{}, fmt.Errorf("scanning patient link: %w", err)
			}
			return l, nil
		}, "patient link", id)
}

// Create inserts p linked to the missions missionIDs, after guard approved
// each of them.
func (r *PatientRepository) Create(ctx context.Context, p domain.Patient, missionIDs []string, guard usecase.MissionGuard) (domain.Patient, error) {
	var out domain.Patient
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		for _, m := range missionIDs {
			if err := lockMission(ctx, tx, m, guard); err != nil {
				return err
			}
		}
		var id string
		if err := tx.QueryRow(ctx, `
INSERT INTO patients (first_name, last_name, birth_date, event) VALUES ($1, $2, $3, $4) RETURNING id::text`,
			nullIfEmpty(p.FirstName), nullIfEmpty(p.LastName), p.BirthDate, nullIfEmpty(p.Event)).Scan(&id); err != nil {
			return mapWriteErr(err)
		}
		for _, m := range missionIDs {
			if _, err := tx.Exec(ctx, `INSERT INTO patient_missions (patient, mission) VALUES ($1::uuid, $2::uuid)`, id, m); err != nil {
				return mapWriteErr(err)
			}
		}
		var err error
		out, err = r.get(ctx, tx, id)
		return err
	})
	return out, err
}

// Update changes the patient with the UUID id as fn decides, after check
// approved it.
func (r *PatientRepository) Update(ctx context.Context, id string, fn func(*domain.Patient) error, check usecase.PatientCheck) (domain.Patient, error) {
	var out domain.Patient
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		p, err := r.lock(ctx, tx, id, check)
		if err != nil {
			return err
		}
		if err := fn(&p); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
UPDATE patients SET first_name = $2, last_name = $3, birth_date = $4, event = $5 WHERE id = $1::uuid`,
			id, nullIfEmpty(p.FirstName), nullIfEmpty(p.LastName), p.BirthDate, nullIfEmpty(p.Event)); err != nil {
			return mapWriteErr(err)
		}
		out, err = r.get(ctx, tx, id)
		return err
	})
	return out, err
}

// Delete soft-deletes the patient with the UUID id and its links, after
// check approved it.
func (r *PatientRepository) Delete(ctx context.Context, id string, check usecase.PatientCheck) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if _, err := r.lock(ctx, tx, id, check); err != nil {
			return err
		}
		// The patient first: its links to closed missions may then go too.
		if err := softDelete(ctx, tx, "patients", id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE patient_missions SET deleted_at = now() WHERE patient = $1::uuid AND deleted_at IS NULL`, id); err != nil {
			return fmt.Errorf("deleting the links of patient %q: %w", id, err)
		}
		return nil
	})
}

// AddMission links the patient with the UUID id to the mission missionID,
// after check approved the patient and guard the mission.
func (r *PatientRepository) AddMission(ctx context.Context, id, missionID string, check usecase.PatientCheck, guard usecase.MissionGuard) (domain.Patient, error) {
	var out domain.Patient
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if _, err := r.lock(ctx, tx, id, check); err != nil {
			return err
		}
		if err := lockMission(ctx, tx, missionID, guard); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO patient_missions (patient, mission) VALUES ($1::uuid, $2::uuid)`, id, missionID); err != nil {
			return mapWriteErr(err)
		}
		var err error
		out, err = r.get(ctx, tx, id)
		return err
	})
	return out, err
}

// RemoveMission removes the link of the patient with the UUID id to the
// mission missionID, after check approved the patient and guard the mission.
func (r *PatientRepository) RemoveMission(ctx context.Context, id, missionID string, check usecase.PatientCheck, guard usecase.MissionGuard) (domain.Patient, error) {
	var out domain.Patient
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		p, err := r.lock(ctx, tx, id, check)
		if err != nil {
			return err
		}
		link, ok := p.Link(missionID)
		if !ok {
			return fmt.Errorf("%w: patient %q is not linked to mission %q", domain.ErrNotFound, id, missionID)
		}
		if err := lockMission(ctx, tx, missionID, guard); err != nil {
			return err
		}
		if err := softDelete(ctx, tx, "patient_missions", link.ID); err != nil {
			return err
		}
		out, err = r.get(ctx, tx, id)
		return err
	})
	return out, err
}

// lock locks the active patient with the UUID id against changes until the
// transaction ends and returns it after check approved it.
func (r *PatientRepository) lock(ctx context.Context, tx pgx.Tx, id string, check usecase.PatientCheck) (domain.Patient, error) {
	var one int
	err := tx.QueryRow(ctx, `SELECT 1 FROM patients WHERE id = $1::uuid AND deleted_at IS NULL FOR UPDATE`, id).Scan(&one)
	if notFound(err) {
		return domain.Patient{}, fmt.Errorf("%w: patient %q", domain.ErrNotFound, id)
	}
	if err != nil {
		return domain.Patient{}, fmt.Errorf("locking patient %q: %w", id, err)
	}
	p, err := r.get(ctx, tx, id)
	if err != nil {
		return domain.Patient{}, err
	}
	if err := check(p); err != nil {
		return domain.Patient{}, err
	}
	return p, nil
}

func (r *PatientRepository) get(ctx context.Context, tx pgx.Tx, id string) (domain.Patient, error) {
	return scanOne(tx.QueryRow(ctx, selectPatients+` AND p.id = $1::uuid`, id), scanPatient, "patient", id)
}
