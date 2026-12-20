package usecase

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"nilswitt.dev/tmd-api/internal/domain"
)

// SketchWrite is one write to a scope's sketch, applied by the repository
// to the sketch's current state under its lock.
type SketchWrite struct {
	// Apply returns the sketch after the write.
	Apply func(domain.Sketch) (domain.Sketch, error)
	// Changeset marks a committed change group: a history entry of its
	// own and a sealed timeline point, even when it changed nothing.
	Changeset bool
	// Cleared marks clearing the sketch.
	Cleared     bool
	Description string
}

// SketchRepository persists the scopes' sketches with their drawing history
// and timeline. scopeID is empty for Global.
type SketchRepository interface {
	ListShapes(ctx context.Context, scopeID string, p domain.Page) ([]domain.SketchShape, error)
	ListGroups(ctx context.Context, scopeID string, p domain.Page) ([]domain.SketchGroup, error)
	// ListSubScopeShapes and ListSubScopeGroups list the items of several
	// scopes' sketches at once.
	ListSubScopeShapes(ctx context.Context, scopeIDs []string, p domain.Page) ([]domain.SketchShape, error)
	ListSubScopeGroups(ctx context.Context, scopeIDs []string, p domain.Page) ([]domain.SketchGroup, error)
	// Write applies w to the sketch of the scope and records it in the
	// history and the timeline, in one transaction; writes to one sketch
	// are serialised. It returns the sketch after the write.
	Write(ctx context.Context, scopeID string, w SketchWrite) (domain.Sketch, error)
	History(ctx context.Context, scopeID string, p domain.Page) ([]domain.SketchHistoryEntry, error)
	ClearHistory(ctx context.Context, scopeID string) error
	// Timeline returns points without their snapshots.
	Timeline(ctx context.Context, scopeID string, p domain.Page) ([]domain.SketchTimelinePoint, error)
	TimelinePoint(ctx context.Context, scopeID, id string) (domain.SketchTimelinePoint, error)
}

// SketchService manages the tactical sketch of the caller's session scope.
// Reading needs domain.PermissionSketchesView, drawing
// domain.PermissionSketchesEdit.
type SketchService struct {
	repo SketchRepository
}

// NewSketchService creates a SketchService.
func NewSketchService(repo SketchRepository) *SketchService {
	return &SketchService{repo: repo}
}

// sketchScope returns the session's scope after checking perm. Without a
// session there is no sketch to work on.
func sketchScope(ctx context.Context, perm string) (string, error) {
	if err := requirePermission(ctx, perm); err != nil {
		return "", err
	}

	scope, ok := domain.ScopeFrom(ctx)
	if !ok {
		return "", fmt.Errorf("%w: the sketch is the session scope's: %w", domain.ErrForbidden, domain.ErrSessionRequired)
	}

	return scope, nil
}

// listSketch returns a page of the session scope's items as list loads
// them, newest first, and the cursor of the next page.
func listSketch[T any](ctx context.Context, p domain.Page, list func(context.Context, string, domain.Page) ([]T, error),
	what string, id func(T) string,
) ([]T, string, error) {
	scope, err := sketchScope(ctx, domain.PermissionSketchesView)
	if err != nil {
		return nil, "", err
	}

	p, want, err := normalizePage(p)
	if err != nil {
		return nil, "", err
	}

	items, err := list(ctx, scope, p)
	if err != nil {
		return nil, "", fmt.Errorf("listing %s: %w", what, err)
	}

	items, next := pageOf(items, want, id)

	return items, next, nil
}

// ListShapes returns a page of the sketch's shapes, newest first, and the
// cursor of the next page.
func (s *SketchService) ListShapes(ctx context.Context, p domain.Page) ([]domain.SketchShape, string, error) {
	return listSketch(ctx, p, s.repo.ListShapes, "sketch shapes", func(x domain.SketchShape) string { return x.ID })
}

// ListGroups returns a page of the sketch's groups, newest first, and the
// cursor of the next page.
func (s *SketchService) ListGroups(ctx context.Context, p domain.Page) ([]domain.SketchGroup, string, error) {
	return listSketch(ctx, p, s.repo.ListGroups, "sketch groups", func(x domain.SketchGroup) string { return x.ID })
}

// listSubScopes returns a page of the items of the sketches of the session
// scope's sub scopes, which a session reads but does not draw in, newest
// first, and the cursor of the next page.
func listSubScopes[T any](ctx context.Context, p domain.Page, list func(context.Context, []string, domain.Page) ([]T, error),
	what string, id func(T) string,
) ([]T, string, error) {
	if _, err := sketchScope(ctx, domain.PermissionSketchesView); err != nil {
		return nil, "", err
	}

	p, want, err := normalizePage(p)
	if err != nil {
		return nil, "", err
	}

	sess, _ := domain.SessionFrom(ctx)
	if len(sess.SubScopeIDs) == 0 {
		return nil, "", nil
	}

	items, err := list(ctx, sess.SubScopeIDs, p)
	if err != nil {
		return nil, "", fmt.Errorf("listing the sub scopes' %s: %w", what, err)
	}

	items, next := pageOf(items, want, id)

	return items, next, nil
}

// ListSubScopeShapes returns a page of the shapes of the sub scopes'
// sketches, newest first, and the cursor of the next page.
func (s *SketchService) ListSubScopeShapes(ctx context.Context, p domain.Page) ([]domain.SketchShape, string, error) {
	return listSubScopes(ctx, p, s.repo.ListSubScopeShapes, "sketch shapes", func(x domain.SketchShape) string { return x.ID })
}

// ListSubScopeGroups returns a page of the groups of the sub scopes'
// sketches, newest first, and the cursor of the next page.
func (s *SketchService) ListSubScopeGroups(ctx context.Context, p domain.Page) ([]domain.SketchGroup, string, error) {
	return listSubScopes(ctx, p, s.repo.ListSubScopeGroups, "sketch groups", func(x domain.SketchGroup) string { return x.ID })
}

// PutShape creates or replaces the shape sh (its ID chosen by the client).
// created reports whether it is new.
func (s *SketchService) PutShape(ctx context.Context, sh domain.SketchShape) (out domain.SketchShape, created bool, err error) {
	return put(ctx, s, domain.SketchOp{Op: domain.SketchOpPutShape, Shape: sh}, findShape)
}

// DeleteShape deletes the shape with the UUID id.
func (s *SketchService) DeleteShape(ctx context.Context, id string) error {
	if err := requireID(id); err != nil {
		return err
	}

	_, _, err := s.write(ctx, SketchWrite{}, []domain.SketchOp{{Op: domain.SketchOpDeleteShape, ID: id}})

	return err
}

// PutGroup creates or replaces the group g (its ID chosen by the client).
// created reports whether it is new.
func (s *SketchService) PutGroup(ctx context.Context, g domain.SketchGroup) (out domain.SketchGroup, created bool, err error) {
	return put(ctx, s, domain.SketchOp{Op: domain.SketchOpPutGroup, Group: g}, findGroup)
}

// put applies the put op and returns what find finds under its ID after
// it, and whether that is new.
func put[T any](ctx context.Context, s *SketchService, op domain.SketchOp, find func(domain.Sketch, string) (T, bool)) (T, bool, error) {
	var zero T

	ops, err := normalizeSketchOps([]domain.SketchOp{op})
	if err != nil {
		return zero, false, err
	}

	after, before, err := s.write(ctx, SketchWrite{}, ops)
	if err != nil {
		return zero, false, err
	}

	id := ops[0].Shape.ID + ops[0].Group.ID
	out, _ := find(after, id)
	_, existed := find(before, id)

	return out, !existed, nil
}

// DeleteGroup deletes the group with the UUID id; its shapes and groups
// move into its parent.
func (s *SketchService) DeleteGroup(ctx context.Context, id string) error {
	if err := requireID(id); err != nil {
		return err
	}

	_, _, err := s.write(ctx, SketchWrite{}, []domain.SketchOp{{Op: domain.SketchOpDeleteGroup, ID: id}})

	return err
}

// Clear deletes every shape and group of the sketch.
func (s *SketchService) Clear(ctx context.Context) error {
	_, _, err := s.write(ctx, SketchWrite{Cleared: true}, nil)
	return err
}

// Commit applies a change group, ops in order, as one write with its own
// history entry and a sealed timeline point described by description.
func (s *SketchService) Commit(ctx context.Context, description string, ops []domain.SketchOp) (domain.Sketch, error) {
	description = strings.TrimSpace(description)
	if utf8.RuneCountInString(description) > domain.SketchDescriptionMaxLen {
		return domain.Sketch{}, fmt.Errorf("%w: description is longer than %d characters", domain.ErrInvalid, domain.SketchDescriptionMaxLen)
	}

	if len(ops) > domain.SketchChangesetMaxOps {
		return domain.Sketch{}, fmt.Errorf("%w: a change group has at most %d operations", domain.ErrInvalid, domain.SketchChangesetMaxOps)
	}

	ops, err := normalizeSketchOps(ops)
	if err != nil {
		return domain.Sketch{}, err
	}

	after, _, err := s.write(ctx, SketchWrite{Changeset: true, Description: description}, ops)

	return after, err
}

// write applies ops (or clears the sketch, w.Cleared) and returns the
// sketch before and after.
func (s *SketchService) write(ctx context.Context, w SketchWrite, ops []domain.SketchOp) (after, before domain.Sketch, err error) {
	scope, err := sketchScope(ctx, domain.PermissionSketchesEdit)
	if err != nil {
		return domain.Sketch{}, domain.Sketch{}, err
	}

	w.Apply = func(cur domain.Sketch) (domain.Sketch, error) {
		before = cur

		if w.Cleared {
			return domain.Sketch{}, nil
		}

		return domain.ApplySketchOps(cur, ops)
	}

	after, err = s.repo.Write(ctx, scope, w)
	if err != nil {
		return domain.Sketch{}, domain.Sketch{}, fmt.Errorf("writing sketch: %w", err)
	}

	return after, before, nil
}

func normalizeSketchOps(ops []domain.SketchOp) ([]domain.SketchOp, error) {
	out := make([]domain.SketchOp, 0, len(ops))

	for i, op := range ops {
		if err := normalizeSketchOp(&op); err != nil {
			if len(ops) > 1 {
				return nil, fmt.Errorf("operation %d: %w", i, err)
			}

			return nil, err
		}

		out = append(out, op)
	}

	return out, nil
}

func normalizeSketchOp(op *domain.SketchOp) error {
	switch op.Op {
	case domain.SketchOpPutShape:
		if err := requireRefs(op.Shape.ID, "group_id", op.Shape.GroupID); err != nil {
			return err
		}

		return op.Shape.Normalize()
	case domain.SketchOpPutGroup:
		if err := requireRefs(op.Group.ID, "parent_id", op.Group.ParentID); err != nil {
			return err
		}

		return op.Group.Normalize()
	case domain.SketchOpDeleteShape, domain.SketchOpDeleteGroup:
		return requireID(op.ID)
	default:
		return fmt.Errorf("%w: unknown op %q", domain.ErrInvalid, op.Op)
	}
}

// requireRefs checks the UUID id and the optional UUID reference ref.
func requireRefs(id, field, ref string) error {
	if !validID(id) {
		return fmt.Errorf("%w: id %q is not a UUID", domain.ErrInvalid, id)
	}

	if ref != "" && !validID(ref) {
		return fmt.Errorf("%w: %s is not a UUID", domain.ErrInvalidReference, field)
	}

	return nil
}

func findShape(s domain.Sketch, id string) (domain.SketchShape, bool) {
	i := slices.IndexFunc(s.Shapes, func(x domain.SketchShape) bool { return x.ID == id })
	if i < 0 {
		return domain.SketchShape{}, false
	}

	return s.Shapes[i], true
}

func findGroup(s domain.Sketch, id string) (domain.SketchGroup, bool) {
	i := slices.IndexFunc(s.Groups, func(x domain.SketchGroup) bool { return x.ID == id })
	if i < 0 {
		return domain.SketchGroup{}, false
	}

	return s.Groups[i], true
}

// History returns a page of the drawing history, newest first, and the
// cursor of the next page.
func (s *SketchService) History(ctx context.Context, p domain.Page) ([]domain.SketchHistoryEntry, string, error) {
	return listSketch(ctx, p, s.repo.History, "sketch history", func(x domain.SketchHistoryEntry) string { return x.ID })
}

// ClearHistory deletes the drawing history; the sketch and its timeline
// stay.
func (s *SketchService) ClearHistory(ctx context.Context) error {
	scope, err := sketchScope(ctx, domain.PermissionSketchesEdit)
	if err != nil {
		return err
	}

	if err := s.repo.ClearHistory(ctx, scope); err != nil {
		return fmt.Errorf("clearing sketch history: %w", err)
	}

	return nil
}

// Timeline returns a page of the timeline's points, newest first, without
// snapshots, and the cursor of the next page.
func (s *SketchService) Timeline(ctx context.Context, p domain.Page) ([]domain.SketchTimelinePoint, string, error) {
	return listSketch(ctx, p, s.repo.Timeline, "sketch timeline", func(x domain.SketchTimelinePoint) string { return x.ID })
}

// TimelinePoint returns the timeline point with the UUID id with its
// snapshot.
func (s *SketchService) TimelinePoint(ctx context.Context, id string) (domain.SketchTimelinePoint, error) {
	scope, err := sketchScope(ctx, domain.PermissionSketchesView)
	if err != nil {
		return domain.SketchTimelinePoint{}, err
	}

	if err := requireID(id); err != nil {
		return domain.SketchTimelinePoint{}, err
	}

	p, err := s.repo.TimelinePoint(ctx, scope, id)
	if err != nil {
		return domain.SketchTimelinePoint{}, fmt.Errorf("loading timeline point %q: %w", id, err)
	}

	return p, nil
}
