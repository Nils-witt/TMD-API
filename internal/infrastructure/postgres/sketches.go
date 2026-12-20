package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// SketchRepository implements usecase.SketchRepository.
type SketchRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.SketchRepository = (*SketchRepository)(nil)

// NewSketchRepository creates a SketchRepository.
func NewSketchRepository(pool *pgxpool.Pool) *SketchRepository {
	return &SketchRepository{pool: pool}
}

const (
	tableSketchShapes   = "sketch_shapes"
	tableSketchGroups   = "sketch_groups"
	tableSketchHistory  = "sketch_history"
	tableSketchTimeline = "sketch_timeline"
)

// scopeMatch compares a scope column with $1, an ID or NULL for Global;
// scopeIn with $1, a list of IDs.
const (
	scopeMatch = ` IS NOT DISTINCT FROM $1::uuid`
	scopeIn    = ` = ANY($1::uuid[])`
)

var sketchShapeColumns = `SELECT s.id::text, coalesce(s.scope::text, ''), coalesce(s.group_id::text, ''), s.name, s.kind,
       s.geometry, s.color, s.fill, s.fill_opacity, coalesce(s.radius, 0), s.sign, ` + metaColumns("s") + `
FROM sketch_shapes s WHERE s.deleted_at IS NULL AND s.scope`

var (
	selectSketchShapes   = sketchShapeColumns + scopeMatch
	selectSketchShapesIn = sketchShapeColumns + scopeIn
)

var sketchGroupColumns = `SELECT g.id::text, coalesce(g.scope::text, ''), coalesce(g.parent_id::text, ''), g.name, ` + metaColumns("g") + `
FROM sketch_groups g WHERE g.deleted_at IS NULL AND g.scope`

var (
	selectSketchGroups   = sketchGroupColumns + scopeMatch
	selectSketchGroupsIn = sketchGroupColumns + scopeIn
)

func scanSketchShape(row pgx.Row) (domain.SketchShape, error) {
	var (
		s        domain.SketchShape
		geometry []byte
		sign     []byte
	)

	if err := row.Scan(append([]any{&s.ID, &s.ScopeID, &s.GroupID, &s.Name, &s.Kind, &geometry, &s.Color, &s.Fill, &s.FillOpacity, &s.Radius, &sign},
		metaDest(&s.Meta)...)...); err != nil {
		return domain.SketchShape{}, fmt.Errorf("scanning sketch shape: %w", err)
	}

	s.Geometry = geometry

	if sign != nil {
		if err := json.Unmarshal(sign, &s.Sign); err != nil {
			return domain.SketchShape{}, fmt.Errorf("decoding sign of shape %q: %w", s.ID, err)
		}
	}

	// jsonb hands the geometry back reformatted: bring it into the form
	// writes compare it in, or every write would look like a move.
	if err := s.Normalize(); err != nil {
		return domain.SketchShape{}, fmt.Errorf("stored shape %q: %w", s.ID, err)
	}

	return s, nil
}

func scanSketchGroup(row pgx.Row) (domain.SketchGroup, error) {
	var g domain.SketchGroup
	if err := row.Scan(append([]any{&g.ID, &g.ScopeID, &g.ParentID, &g.Name}, metaDest(&g.Meta)...)...); err != nil {
		return domain.SketchGroup{}, fmt.Errorf("scanning sketch group: %w", err)
	}

	return g, nil
}

// ListShapes returns a page of the active shapes of the scope, newest first.
func (r *SketchRepository) ListShapes(ctx context.Context, scopeID string, p domain.Page) ([]domain.SketchShape, error) {
	rows, err := r.pool.Query(ctx, selectSketchShapes+`
  AND ($2::uuid IS NULL OR s.id < $2)
ORDER BY s.id DESC LIMIT $3`, nullIfEmpty(scopeID), nullIfEmpty(p.Before), p.Limit)

	return collect(rows, err, scanSketchShape, "sketch shapes")
}

// ListSubScopeShapes returns a page of the active shapes of the scopes,
// newest first.
func (r *SketchRepository) ListSubScopeShapes(ctx context.Context, scopeIDs []string, p domain.Page) ([]domain.SketchShape, error) {
	rows, err := r.pool.Query(ctx, selectSketchShapesIn+`
  AND ($2::uuid IS NULL OR s.id < $2)
ORDER BY s.id DESC LIMIT $3`, scopeIDs, nullIfEmpty(p.Before), p.Limit)

	return collect(rows, err, scanSketchShape, "sketch shapes")
}

// ListSubScopeGroups returns a page of the active groups of the scopes,
// newest first.
func (r *SketchRepository) ListSubScopeGroups(ctx context.Context, scopeIDs []string, p domain.Page) ([]domain.SketchGroup, error) {
	rows, err := r.pool.Query(ctx, selectSketchGroupsIn+`
  AND ($2::uuid IS NULL OR g.id < $2)
ORDER BY g.id DESC LIMIT $3`, scopeIDs, nullIfEmpty(p.Before), p.Limit)

	return collect(rows, err, scanSketchGroup, "sketch groups")
}

// ListGroups returns a page of the active groups of the scope, newest first.
func (r *SketchRepository) ListGroups(ctx context.Context, scopeID string, p domain.Page) ([]domain.SketchGroup, error) {
	rows, err := r.pool.Query(ctx, selectSketchGroups+`
  AND ($2::uuid IS NULL OR g.id < $2)
ORDER BY g.id DESC LIMIT $3`, nullIfEmpty(scopeID), nullIfEmpty(p.Before), p.Limit)

	return collect(rows, err, scanSketchGroup, "sketch groups")
}

// Write changes the sketch of the scope as w decides, in one transaction
// with its history entry and timeline point. Writes to one scope's sketch
// are serialised.
func (r *SketchRepository) Write(ctx context.Context, scopeID string, w usecase.SketchWrite) (domain.Sketch, error) {
	var out domain.Sketch

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('sketch:' || coalesce($1::text, 'global'), 0))`,
			nullIfEmpty(scopeID)); err != nil {
			return fmt.Errorf("locking sketch: %w", err)
		}

		before, err := loadSketch(ctx, tx, scopeID)
		if err != nil {
			return err
		}

		after, err := w.Apply(before)
		if err != nil {
			return err
		}

		changes := domain.DiffSketch(before, after)
		if err := storeSketch(ctx, tx, scopeID, before, after); err != nil {
			return err
		}

		if err := recordSketch(ctx, tx, scopeID, after, changes, w); err != nil {
			return err
		}

		out, err = loadSketch(ctx, tx, scopeID)

		return err
	})

	return out, err
}

func loadSketch(ctx context.Context, tx pgx.Tx, scopeID string) (domain.Sketch, error) {
	rows, err := tx.Query(ctx, selectSketchShapes+` ORDER BY s.id`, nullIfEmpty(scopeID))

	shapes, err := collect(rows, err, scanSketchShape, "sketch shapes")
	if err != nil {
		return domain.Sketch{}, err
	}

	rows, err = tx.Query(ctx, selectSketchGroups+` ORDER BY g.id`, nullIfEmpty(scopeID))

	groups, err := collect(rows, err, scanSketchGroup, "sketch groups")
	if err != nil {
		return domain.Sketch{}, err
	}

	return domain.Sketch{Shapes: shapes, Groups: groups}, nil
}

// storeSketch writes the difference of before and after: groups first, as
// shapes refer to them, and deleted groups last, once nothing is in them.
func storeSketch(ctx context.Context, tx pgx.Tx, scopeID string, before, after domain.Sketch) error {
	if err := storeSketchGroups(ctx, tx, scopeID, before.Groups, after.Groups); err != nil {
		return err
	}

	if err := storeSketchShapes(ctx, tx, scopeID, before.Shapes, after.Shapes); err != nil {
		return err
	}

	if err := deleteRemoved(ctx, tx, tableSketchShapes, before.Shapes, after.Shapes, func(x domain.SketchShape) string { return x.ID }); err != nil {
		return err
	}

	return deleteRemoved(ctx, tx, tableSketchGroups, before.Groups, after.Groups, func(x domain.SketchGroup) string { return x.ID })
}

func storeSketchGroups(ctx context.Context, tx pgx.Tx, scopeID string, before, after []domain.SketchGroup) error {
	old := make(map[string]domain.SketchGroup, len(before))
	for _, g := range before {
		old[g.ID] = g
	}

	// A group may name a parent created by the same write: insert every new
	// group without its parent, then set the parents.
	for _, g := range after {
		if _, existed := old[g.ID]; !existed {
			if err := insertSketchGroup(ctx, tx, scopeID, g); err != nil {
				return err
			}
		}
	}

	for _, g := range after {
		o, existed := old[g.ID]
		if existed && o.Name == g.Name && o.ParentID == g.ParentID || !existed && g.ParentID == "" {
			continue
		}

		if _, err := tx.Exec(ctx, `UPDATE sketch_groups SET name = $2, parent_id = $3::uuid WHERE id = $1::uuid`,
			g.ID, g.Name, nullIfEmpty(g.ParentID)); err != nil {
			return mapWriteErr(err)
		}
	}

	return nil
}

func storeSketchShapes(ctx context.Context, tx pgx.Tx, scopeID string, before, after []domain.SketchShape) error {
	old := make(map[string]domain.SketchShape, len(before))
	for _, s := range before {
		old[s.ID] = s
	}

	for _, s := range after {
		o, existed := old[s.ID]
		if existed && len(domain.DiffSketch(domain.Sketch{Shapes: []domain.SketchShape{o}}, domain.Sketch{Shapes: []domain.SketchShape{s}})) == 0 {
			continue
		}

		if err := upsertSketchShape(ctx, tx, scopeID, s); err != nil {
			return err
		}
	}

	return nil
}

// deleteRemoved soft-deletes the rows of table in before but not in after.
func deleteRemoved[T any](ctx context.Context, tx pgx.Tx, table string, before, after []T, id func(T) string) error {
	kept := make(map[string]bool, len(after))
	for _, x := range after {
		kept[id(x)] = true
	}

	for _, x := range before {
		if !kept[id(x)] {
			if err := softDelete(ctx, tx, table, id(x)); err != nil {
				return err
			}
		}
	}

	return nil
}

// insertSketchGroup inserts g, or brings back the deleted group with its ID
// in the scope. An ID taken in another scope is domain.ErrConflict.
func insertSketchGroup(ctx context.Context, tx pgx.Tx, scopeID string, g domain.SketchGroup) error {
	tag, err := tx.Exec(ctx, `
INSERT INTO sketch_groups (id, scope, name) VALUES ($1::uuid, $2::uuid, $3)
ON CONFLICT (id) DO UPDATE SET name = EXCLUDED.name, parent_id = NULL, deleted_at = NULL
WHERE sketch_groups.scope IS NOT DISTINCT FROM EXCLUDED.scope AND sketch_groups.deleted_at IS NOT NULL`,
		g.ID, nullIfEmpty(scopeID), g.Name)
	if err != nil {
		return mapWriteErr(err)
	}

	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: group id %q is taken", domain.ErrConflict, g.ID)
	}

	return nil
}

// upsertSketchShape stores s: a new one, a changed one, or one deleted
// before (its ID comes back). An ID taken in another scope is
// domain.ErrConflict.
func upsertSketchShape(ctx context.Context, tx pgx.Tx, scopeID string, s domain.SketchShape) error {
	var (
		radius *float64
		sign   []byte
	)

	if s.Kind == domain.SketchKindCircle {
		radius = &s.Radius
	}

	if s.Kind == domain.SketchKindSign {
		var err error
		if sign, err = json.Marshal(s.Sign); err != nil {
			return fmt.Errorf("encoding sign: %w", err)
		}
	}

	tag, err := tx.Exec(ctx, `
INSERT INTO sketch_shapes (id, scope, group_id, name, kind, geometry, color, fill, fill_opacity, radius, sign)
VALUES ($1::uuid, $2::uuid, $3::uuid, $4, $5, $6, $7, $8, $9, $10, $11)
ON CONFLICT (id) DO UPDATE SET group_id = EXCLUDED.group_id, name = EXCLUDED.name, kind = EXCLUDED.kind,
    geometry = EXCLUDED.geometry, color = EXCLUDED.color, fill = EXCLUDED.fill,
    fill_opacity = EXCLUDED.fill_opacity, radius = EXCLUDED.radius,
    sign = EXCLUDED.sign, deleted_at = NULL
WHERE sketch_shapes.scope IS NOT DISTINCT FROM EXCLUDED.scope`,
		s.ID, nullIfEmpty(scopeID), nullIfEmpty(s.GroupID), s.Name, s.Kind, []byte(s.Geometry), s.Color, s.Fill, s.FillOpacity, radius, sign)
	if err != nil {
		return mapWriteErr(err)
	}

	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: shape id %q is taken", domain.ErrConflict, s.ID)
	}

	return nil
}

// recordSketch adds the write to the history and the timeline, merging it
// into their latest entries where the rules say so, and trims both.
func recordSketch(ctx context.Context, tx pgx.Tx, scopeID string, after domain.Sketch, changes []domain.SketchChange, w usecase.SketchWrite) error {
	entry, ok := domain.HistoryEntryFor(changes, w.Changeset, w.Cleared, w.Description)
	if !ok {
		return nil
	}

	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&now); err != nil {
		return fmt.Errorf("reading time: %w", err)
	}

	actor, _ := domain.ActorFrom(ctx)

	if err := recordHistory(ctx, tx, scopeID, entry, actor, now); err != nil {
		return err
	}

	if err := recordTimeline(ctx, tx, scopeID, after, entry, w.Changeset, actor, now); err != nil {
		return err
	}

	// Neither table is audited, so announce them as the audit log does.
	if _, err := tx.Exec(ctx, `SELECT pg_notify($1, $2), pg_notify($1, $3)`,
		changesChannel, tableSketchHistory, tableSketchTimeline); err != nil {
		return fmt.Errorf("announcing sketch records: %w", err)
	}

	return nil
}

var selectSketchHistory = `SELECT h.id::text, coalesce(h.scope::text, ''), h.action, h.description, h.changes,
       h.created_at, h.created_by, h.updated_at
FROM sketch_history h WHERE h.scope` + scopeMatch

func scanSketchHistory(row pgx.Row) (domain.SketchHistoryEntry, error) {
	var (
		e       domain.SketchHistoryEntry
		changes []byte
	)

	if err := row.Scan(&e.ID, &e.ScopeID, &e.Action, &e.Description, &changes, &e.CreatedAt, &e.CreatedBy, &e.UpdatedAt); err != nil {
		return domain.SketchHistoryEntry{}, fmt.Errorf("scanning sketch history: %w", err)
	}

	if err := json.Unmarshal(changes, &e.Changes); err != nil {
		return domain.SketchHistoryEntry{}, fmt.Errorf("decoding sketch history changes: %w", err)
	}

	return e, nil
}

func recordHistory(ctx context.Context, tx pgx.Tx, scopeID string, e domain.SketchHistoryEntry, actor string, now time.Time) error {
	last, err := scanSketchHistory(tx.QueryRow(ctx, selectSketchHistory+` ORDER BY h.id DESC LIMIT 1`, nullIfEmpty(scopeID)))

	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return err
	case last.CreatedBy == actor && domain.MergesIntoHistory(last, e, now):
		changes, err := json.Marshal(e.Changes)
		if err != nil {
			return fmt.Errorf("encoding changes: %w", err)
		}

		if _, err := tx.Exec(ctx, `UPDATE sketch_history SET changes = $2, updated_at = $3 WHERE id = $1::uuid`,
			last.ID, changes, now); err != nil {
			return fmt.Errorf("merging sketch history: %w", err)
		}

		return nil
	}

	changes, err := json.Marshal(e.Changes)
	if err != nil {
		return fmt.Errorf("encoding changes: %w", err)
	}

	if _, err := tx.Exec(ctx, `
INSERT INTO sketch_history (scope, action, description, changes, created_at, updated_at, created_by)
VALUES ($1::uuid, $2, $3, $4, $5, $5, $6)`,
		nullIfEmpty(scopeID), e.Action, e.Description, changes, now, actor); err != nil {
		return fmt.Errorf("inserting sketch history: %w", err)
	}

	return trimSketchRecords(ctx, tx, tableSketchHistory, scopeID, domain.SketchHistoryKept)
}

var selectSketchTimeline = `SELECT t.id::text, coalesce(t.scope::text, ''), t.description, t.changes, t.sealed,
       t.shape_count, t.group_count, t.created_at, t.created_by, t.updated_at
FROM sketch_timeline t WHERE t.scope` + scopeMatch

func scanSketchTimeline(row pgx.Row) (domain.SketchTimelinePoint, error) {
	var (
		p       domain.SketchTimelinePoint
		changes []byte
	)

	if err := row.Scan(&p.ID, &p.ScopeID, &p.Description, &changes, &p.Sealed, &p.ShapeCount, &p.GroupCount,
		&p.CreatedAt, &p.CreatedBy, &p.UpdatedAt); err != nil {
		return domain.SketchTimelinePoint{}, fmt.Errorf("scanning sketch timeline: %w", err)
	}

	if err := json.Unmarshal(changes, &p.Changes); err != nil {
		return domain.SketchTimelinePoint{}, fmt.Errorf("decoding sketch timeline changes: %w", err)
	}

	return p, nil
}

func recordTimeline(ctx context.Context, tx pgx.Tx, scopeID string, after domain.Sketch, e domain.SketchHistoryEntry,
	changeset bool, actor string, now time.Time,
) error {
	snapshot, err := domain.SketchSnapshot(after)
	if err != nil {
		return err
	}

	last, lastSnap, hasLast, err := lastTimelinePoint(ctx, tx, scopeID)
	if err != nil {
		return err
	}

	// The stored snapshot comes back as normalised jsonb, so compare it in
	// the database.
	if hasLast && !changeset {
		var same bool
		if err := tx.QueryRow(ctx, `SELECT $1::jsonb = $2::jsonb`, lastSnap, []byte(snapshot)).Scan(&same); err != nil {
			return fmt.Errorf("comparing sketch snapshots: %w", err)
		}

		if same {
			return nil
		}
	}

	if hasLast && domain.MergesIntoTimeline(last, changeset, now) {
		changes, err := json.Marshal(domain.MergeChanges(last.Changes, e.Changes))
		if err != nil {
			return fmt.Errorf("encoding changes: %w", err)
		}

		if _, err := tx.Exec(ctx, `
UPDATE sketch_timeline SET changes = $2, snapshot = $3, shape_count = $4, group_count = $5, updated_at = $6
WHERE id = $1::uuid`, last.ID, changes, []byte(snapshot), len(after.Shapes), len(after.Groups), now); err != nil {
			return fmt.Errorf("merging sketch timeline: %w", err)
		}

		return nil
	}

	changes, err := json.Marshal(e.Changes)
	if err != nil {
		return fmt.Errorf("encoding changes: %w", err)
	}

	if _, err := tx.Exec(ctx, `
INSERT INTO sketch_timeline (scope, description, changes, sealed, shape_count, group_count, snapshot, created_at, updated_at, created_by)
VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $8, $9)`,
		nullIfEmpty(scopeID), e.Description, changes, changeset, len(after.Shapes), len(after.Groups), []byte(snapshot), now, actor); err != nil {
		return fmt.Errorf("inserting sketch timeline: %w", err)
	}

	return trimSketchRecords(ctx, tx, tableSketchTimeline, scopeID, domain.SketchTimelineKept)
}

// lastTimelinePoint returns the latest point of the scope's timeline with
// its snapshot; ok is false for an empty timeline.
func lastTimelinePoint(ctx context.Context, tx pgx.Tx, scopeID string) (p domain.SketchTimelinePoint, snapshot []byte, ok bool, err error) {
	var changes []byte

	err = tx.QueryRow(ctx, `SELECT t.id::text, t.sealed, t.created_at, t.changes, t.snapshot
FROM sketch_timeline t WHERE t.scope`+scopeMatch+` ORDER BY t.id DESC LIMIT 1`, nullIfEmpty(scopeID)).
		Scan(&p.ID, &p.Sealed, &p.CreatedAt, &changes, &snapshot)
	if errors.Is(err, pgx.ErrNoRows) {
		return p, nil, false, nil
	}

	if err != nil {
		return p, nil, false, fmt.Errorf("reading sketch timeline: %w", err)
	}

	if err := json.Unmarshal(changes, &p.Changes); err != nil {
		return p, nil, false, fmt.Errorf("decoding sketch timeline changes: %w", err)
	}

	return p, snapshot, true, nil
}

// trimSketchRecords keeps the latest kept rows of the scope in table, a
// constant.
func trimSketchRecords(ctx context.Context, tx pgx.Tx, table, scopeID string, kept int) error {
	if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE scope`+scopeMatch+` AND id < (
    SELECT id FROM `+table+` WHERE scope`+scopeMatch+` ORDER BY id DESC OFFSET $2 - 1 LIMIT 1)`,
		nullIfEmpty(scopeID), kept); err != nil {
		return fmt.Errorf("trimming %s: %w", table, err)
	}

	return nil
}

// History returns a page of the scope's drawing history, newest first.
func (r *SketchRepository) History(ctx context.Context, scopeID string, p domain.Page) ([]domain.SketchHistoryEntry, error) {
	rows, err := r.pool.Query(ctx, selectSketchHistory+`
  AND ($2::uuid IS NULL OR h.id < $2)
ORDER BY h.id DESC LIMIT $3`, nullIfEmpty(scopeID), nullIfEmpty(p.Before), p.Limit)

	return collect(rows, err, scanSketchHistory, "sketch history")
}

// ClearHistory deletes the scope's drawing history.
func (r *SketchRepository) ClearHistory(ctx context.Context, scopeID string) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM sketch_history WHERE scope`+scopeMatch, nullIfEmpty(scopeID)); err != nil {
			return fmt.Errorf("clearing sketch history: %w", err)
		}

		if _, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, changesChannel, tableSketchHistory); err != nil {
			return fmt.Errorf("announcing sketch history: %w", err)
		}

		return nil
	})
}

// Timeline returns a page of the scope's timeline, newest first, without
// snapshots.
func (r *SketchRepository) Timeline(ctx context.Context, scopeID string, p domain.Page) ([]domain.SketchTimelinePoint, error) {
	rows, err := r.pool.Query(ctx, selectSketchTimeline+`
  AND ($2::uuid IS NULL OR t.id < $2)
ORDER BY t.id DESC LIMIT $3`, nullIfEmpty(scopeID), nullIfEmpty(p.Before), p.Limit)

	return collect(rows, err, scanSketchTimeline, "sketch timeline")
}

// TimelinePoint returns the scope's timeline point with the UUID id, with
// its snapshot.
func (r *SketchRepository) TimelinePoint(ctx context.Context, scopeID, id string) (domain.SketchTimelinePoint, error) {
	return scanOne(r.pool.QueryRow(ctx, `SELECT t.id::text, coalesce(t.scope::text, ''), t.description, t.changes, t.sealed,
       t.shape_count, t.group_count, t.created_at, t.created_by, t.updated_at, t.snapshot
FROM sketch_timeline t WHERE t.scope`+scopeMatch+` AND t.id = $2::uuid`, nullIfEmpty(scopeID), id),
		func(row pgx.Row) (domain.SketchTimelinePoint, error) {
			var (
				p       domain.SketchTimelinePoint
				changes []byte
				snap    []byte
			)

			if err := row.Scan(&p.ID, &p.ScopeID, &p.Description, &changes, &p.Sealed, &p.ShapeCount, &p.GroupCount,
				&p.CreatedAt, &p.CreatedBy, &p.UpdatedAt, &snap); err != nil {
				return domain.SketchTimelinePoint{}, err //nolint:wrapcheck // scanOne wraps it.
			}

			if err := json.Unmarshal(changes, &p.Changes); err != nil {
				return domain.SketchTimelinePoint{}, fmt.Errorf("decoding sketch timeline changes: %w", err)
			}

			p.Snapshot = snap

			return p, nil
		}, "timeline point", id)
}
