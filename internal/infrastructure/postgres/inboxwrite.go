package postgres

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// inboxPublishers holds the InboxPublisher of each pool (SetInboxPublisher).
var inboxPublishers sync.Map

// SetInboxPublisher makes the writes through pool hand the inbox rows they
// commit to p (nil for none). Without a publisher the rows wait for the
// workers' scan. It is meant for setup, before the pool is written to.
func SetInboxPublisher(pool *pgxpool.Pool, p usecase.InboxPublisher) {
	if p == nil {
		inboxPublishers.Delete(pool)
		return
	}

	inboxPublishers.Store(pool, p)
}

// inboxPublishTimeout bounds handing committed inbox rows to the workers.
const inboxPublishTimeout = 5 * time.Second

// publishInbox hands the committed inbox rows ids to the pool's publisher.
// A failure is logged, not returned: the change is committed, and the
// workers' scan finds the rows.
func publishInbox(ctx context.Context, pool *pgxpool.Pool, ids []string) {
	if len(ids) == 0 {
		return
	}

	v, ok := inboxPublishers.Load(pool)
	if !ok {
		return
	}

	p, _ := v.(usecase.InboxPublisher)

	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), inboxPublishTimeout)
	defer cancel()

	if err := p.Publish(ctx, ids...); err != nil {
		slog.WarnContext(ctx, "inbox: handing rows to the workers failed; their scan finds them", "rows", len(ids), "error", err)
	}
}

// workflowChangeTypes are the audit log's names of the entity types whose
// changes start workflows.
var workflowChangeTypes = entityTypeNames(domain.WorkflowChangeEntities)

// writeInboxEvents writes the inbox rows of the changes tx made that start
// workflows (domain.WorkflowInboxEvents), read from the audit entries tx
// wrote (audit_log.tx_id, in the order of tx_seq; migration 00046), and
// returns their ids. The rows
// carry actor and the workflow cascade depth in ctx.
func writeInboxEvents(ctx context.Context, tx pgx.Tx, actor string) ([]string, error) {
	rows, err := tx.Query(ctx, `
SELECT id::text, occurred_at, actor, entity_type, entity_id::text, action, changes
FROM audit_log
WHERE tx_id = pg_current_xact_id_if_assigned() AND entity_type = ANY($1)
ORDER BY tx_seq`, workflowChangeTypes)

	entries, err := collectAuditEntries(rows, err)
	if err != nil || len(entries) == 0 {
		return nil, err
	}

	facts, err := workflowChangeFacts(ctx, tx, entries)
	if err != nil {
		return nil, err
	}

	depth := domain.WorkflowDepthFrom(ctx)

	var ids []string

	for _, ev := range domain.WorkflowInboxEvents(entries, facts) {
		id, err := insertInboxEvent(ctx, tx, actor, depth, ev)
		if err != nil {
			return nil, err
		}

		if id != "" {
			ids = append(ids, id)
		}
	}

	return ids, nil
}

// collectAuditEntries reads the audit entries of rows: id, occurred_at,
// actor, entity_type, entity_id, action and changes.
func collectAuditEntries(rows pgx.Rows, err error) ([]domain.AuditEntry, error) {
	return collect(rows, err, func(row pgx.Row) (domain.AuditEntry, error) {
		var e domain.AuditEntry
		if err := row.Scan(&e.ID, &e.OccurredAt, &e.Actor, &e.EntityType, &e.EntityID, &e.Action, &e.Changes); err != nil {
			return domain.AuditEntry{}, fmt.Errorf("scanning audit entry: %w", err)
		}

		return e, nil
	}, "audit entries")
}

// workflowChangeFacts reads, in tx, what the events of entries need: the
// mission of each task, unit assignment and patient link changed, the
// patient of each link, and which of the missions of the assignments still
// have an active unit.
func workflowChangeFacts(ctx context.Context, tx pgx.Tx, entries []domain.AuditEntry) (domain.WorkflowChangeFacts, error) {
	ids := map[domain.EntityType][]string{}
	for _, e := range entries {
		ids[e.EntityType] = append(ids[e.EntityType], e.EntityID)
	}

	facts := domain.WorkflowChangeFacts{Missions: map[string]string{}, Patients: map[string]string{}, Staffed: map[string]bool{}}

	var id, mission, patient string

	for table, entity := range map[string]domain.EntityType{
		"tasks": domain.EntityTasks, "mission_units": domain.EntityMissionUnits,
	} {
		if len(ids[entity]) == 0 {
			continue
		}

		rows, err := tx.Query(ctx, `SELECT id::text, mission::text FROM `+table+` WHERE id = ANY($1::uuid[])`, ids[entity])
		if err != nil {
			return facts, fmt.Errorf("reading the missions of the changed %s: %w", table, err)
		}

		if _, err := pgx.ForEachRow(rows, []any{&id, &mission}, func() error {
			facts.Missions[id] = mission
			return nil
		}); err != nil {
			return facts, fmt.Errorf("reading the missions of the changed %s: %w", table, err)
		}
	}

	if links := ids[domain.EntityPatientMissions]; len(links) > 0 {
		rows, err := tx.Query(ctx, `SELECT id::text, mission::text, patient::text FROM patient_missions WHERE id = ANY($1::uuid[])`, links)
		if err != nil {
			return facts, fmt.Errorf("reading the changed patient links: %w", err)
		}

		if _, err := pgx.ForEachRow(rows, []any{&id, &mission, &patient}, func() error {
			facts.Missions[id], facts.Patients[id] = mission, patient
			return nil
		}); err != nil {
			return facts, fmt.Errorf("reading the changed patient links: %w", err)
		}
	}

	if units := ids[domain.EntityMissionUnits]; len(units) > 0 {
		rows, err := tx.Query(ctx, `
SELECT DISTINCT a.mission::text FROM mission_units a
WHERE a.released_at IS NULL
  AND a.mission IN (SELECT c.mission FROM mission_units c WHERE c.id = ANY($1::uuid[]))`, units)
		if err != nil {
			return facts, fmt.Errorf("reading the staffed missions: %w", err)
		}

		if _, err := pgx.ForEachRow(rows, []any{&mission}, func() error {
			facts.Staffed[mission] = true
			return nil
		}); err != nil {
			return facts, fmt.Errorf("reading the staffed missions: %w", err)
		}
	}

	return facts, nil
}

// entityTypeNames returns types as the strings the audit log stores.
func entityTypeNames(types []domain.EntityType) []string {
	names := make([]string, len(types))
	for i, t := range types {
		names[i] = string(t)
	}

	return names
}
