package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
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
// active missions (l), their current (or else last) UHS stay (s), and when
// they closed (c): NULL while in an UHS or while one of their missions is
// open, else when the last mission closed or the last stay ended, whichever
// is later.
const selectPatients = `
SELECT p.id::text, coalesce(p.first_name, ''), coalesce(p.last_name, ''), p.birth_date, coalesce(p.event, ''), p.critical_category,
       coalesce(p.medical_category::text, ''),
       coalesce(l.link_ids, '{}'), coalesce(l.mission_ids, '{}'), coalesce(l.linked_at, '{}'),
       coalesce(l.mission_scopes, '{}'), coalesce(l.mission_names, '{}'), c.closed_at,
       s.stay_id, s.uhs_id, s.uhs_name, s.uhs_active, s.uhs_scope, s.assigned_at, s.released_at, s.arrived_at,
       coalesce(s.arrived_by, ''), s.created_by,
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
LEFT JOIN LATERAL (
    SELECT st.id::text AS stay_id, st.uhs::text AS uhs_id, u.name AS uhs_name, u.active AND u.deleted_at IS NULL AS uhs_active,
           coalesce(u.scope::text, '') AS uhs_scope, st.assigned_at, st.released_at, st.arrived_at, st.arrived_by,
           st.created_by
    FROM patient_uhs st JOIN uhs u ON u.id = st.uhs
    WHERE st.patient = p.id AND st.deleted_at IS NULL
    ORDER BY st.released_at IS NULL DESC, st.assigned_at DESC, st.id DESC
    LIMIT 1
) s ON true
LEFT JOIN LATERAL (
    SELECT CASE WHEN s.stay_id IS NOT NULL AND s.released_at IS NULL THEN NULL
                WHEN l.link_ids IS NULL THEN s.released_at
                WHEN l.closed_at IS NULL THEN NULL
                ELSE greatest(l.closed_at, s.released_at) END AS closed_at
) c ON true
WHERE p.deleted_at IS NULL`

func scanPatient(row pgx.Row) (domain.Patient, error) {
	var (
		p                                        domain.Patient
		linkIDs, missionIDs, scopes, names       []string
		linkedAt                                 []time.Time
		stayID, uhsID, uhsName, uhsScope, stayBy *string
		uhsActive                                *bool
		assignedAt                               *time.Time
		releasedAt, arrivedAt                    *time.Time
		arrivedBy                                string
	)

	dest := []any{
		&p.ID, &p.FirstName, &p.LastName, &p.BirthDate, &p.Event, &p.CriticalCategory, &p.MedicalCategoryID, &linkIDs, &missionIDs, &linkedAt,
		&scopes, &names, &p.ClosedAt,
		&stayID, &uhsID, &uhsName, &uhsActive, &uhsScope, &assignedAt, &releasedAt, &arrivedAt,
		&arrivedBy, &stayBy,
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

	if stayID != nil {
		p.Stay = &domain.PatientStay{
			ID: *stayID, PatientID: p.ID, UHSID: *uhsID, UHSName: *uhsName, UHSActive: *uhsActive,
			UHSScopeID: *uhsScope, AssignedAt: *assignedAt, ReleasedAt: releasedAt, ArrivedAt: arrivedAt, ArrivedBy: arrivedBy,
			CreatedBy: *stayBy,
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
          AND (($2 = '`+domain.MissionScopeGlobal+`' AND m.scope IS NULL) OR m.scope::text IN (SELECT scope_subtree($2))))
        OR (s.stay_id IS NOT NULL AND (($2 = '`+domain.MissionScopeGlobal+`' AND s.uhs_scope = '') OR s.uhs_scope IN (SELECT scope_subtree($2)))))
  AND ($3::text[] IS NULL OR NOT EXISTS (SELECT 1 FROM unnest($3::text[]) w
        WHERE NOT coalesce(p.first_name ILIKE w OR p.last_name ILIKE w, false)))
  AND ($4::text IS NULL OR p.event ILIKE $4)
  AND ($5::boolean OR c.closed_at IS NULL)
  AND ($6::timestamptz IS NULL OR c.closed_at IS NULL OR c.closed_at >= $6)
  AND ($7::uuid IS NULL OR p.id < $7)
  AND ($9::text IS NULL OR (s.uhs_id = $9 AND s.released_at IS NULL))
ORDER BY p.id DESC LIMIT $8`,
		nullIfEmpty(f.MissionID), nullIfEmpty(f.Scope), words, containsPattern(f.Event), f.IncludeClosed,
		nullIfZero(f.VisibleSince), nullIfEmpty(f.Before), f.Limit, nullIfEmpty(f.UHSID))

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

// Create inserts np.Patient linked to the missions np.MissionIDs, after
// guard approved each of them, and with its first stay in the UHS np.UHSID
// if set, after uhsGuard approved it.
func (r *PatientRepository) Create(ctx context.Context, np usecase.NewPatient,
	guard usecase.MissionGuard, uhsGuard usecase.UHSGuard,
) (domain.Patient, error) {
	p, missionIDs, uhsID := np.Patient, np.MissionIDs, np.UHSID

	var out domain.Patient

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		for _, m := range missionIDs {
			if err := lockMission(ctx, tx, m, guard); err != nil {
				return err
			}
		}

		if uhsID != "" {
			if err := lockUHS(ctx, tx, uhsID, uhsGuard); err != nil {
				return err
			}
		}

		if p.MedicalCategoryID != "" {
			if err := requireActive(ctx, tx, "medical_categories", "medical_category", p.MedicalCategoryID); err != nil {
				return err
			}
		}

		var id string
		if err := tx.QueryRow(ctx, `
INSERT INTO patients (first_name, last_name, birth_date, event, critical_category, medical_category)
VALUES ($1, $2, $3, $4, $5, $6::uuid) RETURNING id::text`,
			nullIfEmpty(p.FirstName), nullIfEmpty(p.LastName), p.BirthDate, nullIfEmpty(p.Event), string(p.CriticalCategory),
			nullIfEmpty(p.MedicalCategoryID)).Scan(&id); err != nil {
			return mapWriteErr(err)
		}

		for _, m := range missionIDs {
			if _, err := tx.Exec(ctx, `INSERT INTO patient_missions (patient, mission) VALUES ($1::uuid, $2::uuid)`, id, m); err != nil {
				return mapWriteErr(err)
			}
		}

		if uhsID != "" {
			// A walk-in is already there.
			if _, err := tx.Exec(ctx, `INSERT INTO patient_uhs (patient, uhs, arrived_at, arrived_by)
VALUES ($1::uuid, $2::uuid, now(), audit_actor())`, id, uhsID); err != nil {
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

		oldCategory := p.MedicalCategoryID
		if err := fn(&p); err != nil {
			return err
		}
		// A category deleted since it was given stays until it is changed.
		if p.MedicalCategoryID != oldCategory && p.MedicalCategoryID != "" {
			if err := requireActive(ctx, tx, "medical_categories", "medical_category", p.MedicalCategoryID); err != nil {
				return err
			}
		}

		if _, err := tx.Exec(ctx, `
UPDATE patients SET first_name = $2, last_name = $3, birth_date = $4, event = $5, critical_category = $6,
    medical_category = $7::uuid
WHERE id = $1::uuid`,
			id, nullIfEmpty(p.FirstName), nullIfEmpty(p.LastName), p.BirthDate, nullIfEmpty(p.Event), string(p.CriticalCategory),
			nullIfEmpty(p.MedicalCategoryID)); err != nil {
			return mapWriteErr(err)
		}

		out, err = r.get(ctx, tx, id)

		return err
	})

	return out, err
}

// Delete soft-deletes the patient with the UUID id and its links and ends
// its stay, all with reason, after check approved it.
func (r *PatientRepository) Delete(ctx context.Context, id, reason string, check usecase.PatientCheck) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if _, err := r.lock(ctx, tx, id, check); err != nil {
			return err
		}
		// The patient first: its links to closed missions may then go too.
		if err := softDeleteWithReason(ctx, tx, "patients", id, reason); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `UPDATE patient_missions SET deleted_at = now(), deleted_reason = $2
WHERE patient = $1::uuid AND deleted_at IS NULL`, id, reason); err != nil {
			return fmt.Errorf("deleting the links of patient %q: %w", id, err)
		}

		if _, err := tx.Exec(ctx, `UPDATE patient_uhs SET released_at = now(), release_reason = $2
WHERE patient = $1::uuid AND released_at IS NULL AND deleted_at IS NULL`, id, reason); err != nil {
			return fmt.Errorf("ending the stay of patient %q: %w", id, mapWriteErr(err))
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

// RemoveMission soft-deletes the link of the patient with the UUID id to the
// mission missionID with reason, after check approved the patient and guard
// the mission.
func (r *PatientRepository) RemoveMission(ctx context.Context, id, missionID, reason string, check usecase.PatientCheck, guard usecase.MissionGuard) (domain.Patient, error) {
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

		if err := softDeleteWithReason(ctx, tx, "patient_missions", link.ID, reason); err != nil {
			return err
		}

		out, err = r.get(ctx, tx, id)

		return err
	})

	return out, err
}

// AssignUHS ends the current stay of the patient with the UUID id and
// starts one in the UHS uhsID, after check approved the patient and guard
// the UHS. A patient already in that UHS stays as it is.
func (r *PatientRepository) AssignUHS(ctx context.Context, id, uhsID string, check usecase.PatientCheck, guard usecase.UHSGuard) (domain.Patient, error) {
	var out domain.Patient

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		p, err := r.lock(ctx, tx, id, check)
		if err != nil {
			return err
		}

		if cur := p.CurrentStay(); cur != nil && cur.UHSID == uhsID {
			out = p
			return nil
		}

		if err := lockUHS(ctx, tx, uhsID, guard); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `UPDATE patient_uhs SET released_at = now()
WHERE patient = $1::uuid AND released_at IS NULL AND deleted_at IS NULL`, id); err != nil {
			return mapWriteErr(err)
		}

		if _, err := tx.Exec(ctx, `INSERT INTO patient_uhs (patient, uhs) VALUES ($1::uuid, $2::uuid)`, id, uhsID); err != nil {
			return mapWriteErr(err)
		}

		out, err = r.get(ctx, tx, id)

		return err
	})

	return out, err
}

// ArriveUHS marks the patient with the UUID id as arrived in its current
// UHS, after check approved it. An arrived patient stays as it is.
func (r *PatientRepository) ArriveUHS(ctx context.Context, id string, check usecase.PatientCheck) (domain.Patient, error) {
	var out domain.Patient

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		p, err := r.lock(ctx, tx, id, check)
		if err != nil {
			return err
		}

		cur := p.CurrentStay()
		if cur == nil {
			return fmt.Errorf("%w: patient %q is in no UHS", domain.ErrNotFound, id)
		}

		if !cur.Inbound() {
			out = p
			return nil
		}

		if _, err := tx.Exec(ctx, `UPDATE patient_uhs SET arrived_at = now(), arrived_by = audit_actor() WHERE id = $1::uuid`,
			cur.ID); err != nil {
			return mapWriteErr(err)
		}

		out, err = r.get(ctx, tx, id)

		return err
	})

	return out, err
}

// ReleaseUHS ends the current stay of the patient with the UUID id with
// reason, after check approved it.
func (r *PatientRepository) ReleaseUHS(ctx context.Context, id, reason string, check usecase.PatientCheck) (domain.Patient, error) {
	var out domain.Patient

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		p, err := r.lock(ctx, tx, id, check)
		if err != nil {
			return err
		}

		cur := p.CurrentStay()
		if cur == nil {
			return fmt.Errorf("%w: patient %q is in no UHS", domain.ErrNotFound, id)
		}

		if _, err := tx.Exec(ctx, `UPDATE patient_uhs SET released_at = now(), release_reason = $2 WHERE id = $1::uuid`,
			cur.ID, reason); err != nil {
			return mapWriteErr(err)
		}

		out, err = r.get(ctx, tx, id)

		return err
	})

	return out, err
}

// CheckoutUHS ends the current stay of the patient with the UUID id as a
// checkout, after check approved it. An inbound patient never arrived, so it
// is removed instead.
func (r *PatientRepository) CheckoutUHS(ctx context.Context, id string, check usecase.PatientCheck) (domain.Patient, error) {
	var out domain.Patient

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		p, err := r.lock(ctx, tx, id, check)
		if err != nil {
			return err
		}

		cur := p.CurrentStay()
		if cur == nil {
			return fmt.Errorf("%w: patient %q is in no UHS", domain.ErrNotFound, id)
		}

		if cur.Inbound() {
			return fmt.Errorf("%w: patient %q has not arrived in its UHS", domain.ErrConflict, id)
		}

		if _, err := tx.Exec(ctx, `UPDATE patient_uhs SET released_at = now(), checked_out_by = audit_actor() WHERE id = $1::uuid`,
			cur.ID); err != nil {
			return mapWriteErr(err)
		}

		out, err = r.get(ctx, tx, id)

		return err
	})

	return out, err
}

// Stays returns the stays of the patient with the UUID id, newest first.
func (r *PatientRepository) Stays(ctx context.Context, id string) ([]domain.PatientStay, error) {
	rows, err := r.pool.Query(ctx, `
SELECT s.id::text, s.patient::text, s.uhs::text, u.name, u.active AND u.deleted_at IS NULL, coalesce(u.scope::text, ''),
       s.assigned_at, s.released_at, coalesce(s.release_reason, ''), s.arrived_at, coalesce(s.arrived_by, ''),
       coalesce(s.checked_out_by, ''), s.created_by
FROM patient_uhs s JOIN uhs u ON u.id = s.uhs
WHERE s.patient = $1::uuid AND s.deleted_at IS NULL
ORDER BY s.assigned_at DESC, s.id DESC`, id)

	return collect(rows, err, func(row pgx.Row) (domain.PatientStay, error) {
		var s domain.PatientStay
		if err := row.Scan(&s.ID, &s.PatientID, &s.UHSID, &s.UHSName, &s.UHSActive, &s.UHSScopeID,
			&s.AssignedAt, &s.ReleasedAt, &s.ReleaseReason, &s.ArrivedAt, &s.ArrivedBy, &s.CheckedOutBy, &s.CreatedBy); err != nil {
			return domain.PatientStay{}, fmt.Errorf("scanning stay: %w", err)
		}

		return s, nil
	}, "stays")
}

// lockUHS locks the active UHS id against changes until the transaction
// ends, after guard approved it. An unknown one is
// domain.ErrInvalidReference.
func lockUHS(ctx context.Context, tx pgx.Tx, id string, guard usecase.UHSGuard) error {
	var one int

	err := tx.QueryRow(ctx, `SELECT 1 FROM uhs WHERE id = $1::uuid AND deleted_at IS NULL FOR SHARE`, id).Scan(&one)
	if notFound(err) {
		return fmt.Errorf("%w: UHS %q does not exist", domain.ErrInvalidReference, id)
	}

	if err != nil {
		return fmt.Errorf("locking UHS %q: %w", id, err)
	}

	u, err := scanOne(tx.QueryRow(ctx, selectUHS+` AND u.id = $1::uuid`, id), scanUHS, "UHS", id)
	if err != nil {
		return err
	}

	return guard(u)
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

// softDeleteWithReason is softDelete for the tables that keep why a row was
// deleted (deleted_reason).
func softDeleteWithReason(ctx context.Context, tx pgx.Tx, table, id, reason string) error {
	tag, err := tx.Exec(ctx, `UPDATE `+table+` SET deleted_at = now(), deleted_reason = $2
WHERE id = $1::uuid AND deleted_at IS NULL`, id, reason)
	if notFound(err) || (err == nil && tag.RowsAffected() == 0) {
		return fmt.Errorf("%w: %q", domain.ErrNotFound, id)
	}

	if err != nil {
		return fmt.Errorf("deleting %q from %s: %w", id, table, mapWriteErr(err))
	}

	return nil
}

func (r *PatientRepository) get(ctx context.Context, tx pgx.Tx, id string) (domain.Patient, error) {
	return scanOne(tx.QueryRow(ctx, selectPatients+` AND p.id = $1::uuid`, id), scanPatient, "patient", id)
}
