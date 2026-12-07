package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// TransportRepository implements usecase.TransportRepository.
type TransportRepository struct {
	pool     *pgxpool.Pool
	patients *PatientRepository
}

var _ usecase.TransportRepository = (*TransportRepository)(nil)

// NewTransportRepository creates a TransportRepository.
func NewTransportRepository(pool *pgxpool.Pool) *TransportRepository {
	return &TransportRepository{pool: pool, patients: NewPatientRepository(pool)}
}

// selectTransports selects the active requests r whose mission m is active,
// with their UHS u (deleted ones too).
const selectTransports = `
SELECT r.id::text, r.patient::text, r.uhs::text, u.name, r.created_at, r.created_by, r.updated_at, r.updated_by,
       ` + missionColumns + `
FROM transport_requests r
JOIN uhs u ON u.id = r.uhs
JOIN missions m ON m.id = r.mission AND m.deleted_at IS NULL
LEFT JOIN mission_types mt ON mt.id = m.mission_type
WHERE r.deleted_at IS NULL`

// prefixedRow scans the columns before scanMission's into pre.
type prefixedRow struct {
	row pgx.Row
	pre []any
}

func (p prefixedRow) Scan(dest ...any) error {
	if err := p.row.Scan(append(p.pre, dest...)...); err != nil {
		return fmt.Errorf("scanning row: %w", err)
	}

	return nil
}

func scanTransport(row pgx.Row) (domain.TransportRequest, error) {
	var r domain.TransportRequest

	pre := append([]any{&r.ID, &r.PatientID, &r.UHSID, &r.UHSName}, metaDest(&r.Meta)...)

	m, err := scanMission(prefixedRow{row: row, pre: pre})
	if err != nil {
		return domain.TransportRequest{}, fmt.Errorf("scanning transport request: %w", err)
	}

	r.Mission = m

	return r, nil
}

// Request creates the mission, link, log entry and request of a transport
// request in one transaction (see usecase.TransportRepository).
func (r *TransportRepository) Request(ctx context.Context, patientID, typeID string, check usecase.PatientCheck,
	plan usecase.TransportPlan,
) (domain.TransportRequest, error) {
	var out domain.TransportRequest

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		in, err := r.loadTransportInput(ctx, tx, patientID, typeID, check)
		if err != nil {
			return err
		}

		m, text, err := plan(in.patient, in.uhs, in.missionType, in.open)
		if err != nil {
			return err
		}

		id, err := insertTransport(ctx, tx, patientID, in.uhs.ID, m, text)
		if err != nil {
			return err
		}

		out, err = scanOne(tx.QueryRow(ctx, selectTransports+` AND r.id = $1::uuid`, id), scanTransport, "transport request", id)

		return err
	})

	return out, err
}

// transportInput is what a transport request is planned from: the locked
// patient, the UHS it is in, the mission type asked for and whether the
// patient has an open transport request already.
type transportInput struct {
	patient     domain.Patient
	uhs         domain.UHS
	missionType domain.MissionType
	open        bool
}

func (r *TransportRepository) loadTransportInput(ctx context.Context, tx pgx.Tx, patientID, typeID string,
	check usecase.PatientCheck,
) (transportInput, error) {
	var (
		in  transportInput
		err error
	)
	if in.patient, err = r.patients.lock(ctx, tx, patientID, check); err != nil {
		return in, err
	}

	stay := in.patient.CurrentStay()
	if stay == nil {
		return in, fmt.Errorf("%w: patient %q is in no UHS", domain.ErrConflict, patientID)
	}

	if in.uhs, err = scanOne(tx.QueryRow(ctx, selectUHS+` AND u.id = $1::uuid`, stay.UHSID), scanUHS, "UHS", stay.UHSID); err != nil {
		return in, err
	}

	in.missionType, err = scanMissionType(tx.QueryRow(ctx, selectMissionTypes+` AND t.id = $1::uuid FOR SHARE OF t`, typeID))
	if notFound(err) {
		return in, fmt.Errorf("%w: mission_type %q does not exist", domain.ErrInvalidReference, typeID)
	}

	if err != nil {
		return in, fmt.Errorf("loading mission type %q: %w", typeID, err)
	}

	if err := tx.QueryRow(ctx, `
SELECT EXISTS (SELECT 1 FROM transport_requests r JOIN missions m ON m.id = r.mission AND m.deleted_at IS NULL
               WHERE r.patient = $1::uuid AND r.deleted_at IS NULL AND m.status NOT IN ('done', 'closed'))`,
		patientID).Scan(&in.open); err != nil {
		return in, fmt.Errorf("checking the open transport requests of patient %q: %w", patientID, err)
	}

	return in, nil
}

// insertTransport inserts the transport mission m, links the patient to it,
// logs text in it and records the request from the UHS uhsID. It returns the
// request's id.
func insertTransport(ctx context.Context, tx pgx.Tx, patientID, uhsID string, m domain.Mission, text string) (string, error) {
	missionID, err := insertMission(ctx, tx, m)
	if err != nil {
		return "", err
	}

	if _, err := tx.Exec(ctx, `INSERT INTO patient_missions (patient, mission) VALUES ($1::uuid, $2::uuid)`,
		patientID, missionID); err != nil {
		return "", mapWriteErr(err)
	}

	if _, err := tx.Exec(ctx, `INSERT INTO log_entries (mission, text, sender, receiver) VALUES ($1::uuid, $2, '', '')`,
		missionID, text); err != nil {
		return "", mapWriteErr(err)
	}

	var id string
	if err := tx.QueryRow(ctx, `
INSERT INTO transport_requests (patient, mission, uhs) VALUES ($1::uuid, $2::uuid, $3::uuid) RETURNING id::text`,
		patientID, missionID, uhsID).Scan(&id); err != nil {
		return "", mapWriteErr(err)
	}

	return id, nil
}

// Latest returns the patient's newest request, of the UHS uhsID if set.
func (r *TransportRepository) Latest(ctx context.Context, patientID, uhsID string) (domain.TransportRequest, error) {
	return scanOne(r.pool.QueryRow(ctx, selectTransports+`
  AND r.patient = $1::uuid AND ($2::uuid IS NULL OR r.uhs = $2)
ORDER BY r.id DESC LIMIT 1`, patientID, nullIfEmpty(uhsID)), scanTransport, "transport request of patient", patientID)
}

// UpdateDestination writes the destination fn leaves to the request's
// mission missionID. The patient is locked before the mission, as when
// linking.
func (r *TransportRepository) UpdateDestination(ctx context.Context, missionID string,
	fn func(domain.TransportRequest, domain.Patient, *domain.Address) error,
) (domain.TransportRequest, error) {
	var out domain.TransportRequest

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		req, err := r.byMission(ctx, tx, missionID, "")
		if err != nil {
			return err
		}

		p, err := r.patients.lock(ctx, tx, req.PatientID, func(domain.Patient) error { return nil })
		if err != nil {
			return err
		}

		if req, err = r.byMission(ctx, tx, missionID, " FOR UPDATE OF m"); err != nil {
			return err
		}

		dst := req.Mission.Destination
		if err := fn(req, p, &dst); err != nil {
			return err
		}

		coords, err := encodeCoordinates(dst.Coordinates)
		if err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `
UPDATE missions SET destination_street = $2, destination_house_number = $3, destination_city = $4,
    destination_district = $5, destination_object_name = $6, destination_coordinates = $7
WHERE id = $1::uuid`,
			missionID, dst.Street, dst.HouseNumber, dst.City, dst.District, dst.ObjectName, coords); err != nil {
			return mapWriteErr(err)
		}

		out, err = r.byMission(ctx, tx, missionID, "")

		return err
	})

	return out, err
}

func (r *TransportRepository) byMission(ctx context.Context, tx pgx.Tx, missionID, lock string) (domain.TransportRequest, error) {
	return scanOne(tx.QueryRow(ctx, selectTransports+` AND r.mission = $1::uuid`+lock, missionID),
		scanTransport, "transport request of mission", missionID)
}
