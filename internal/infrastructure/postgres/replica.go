package postgres

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"nilswitt.dev/tmd-kit/replica"
	"nilswitt.dev/tmd-kit/tokens"

	"nilswitt.dev/tmd-api/internal/domain"
)

// auditLogTable is replicated without the entries of localTables.
const auditLogTable = "audit_log"

// localTables never leave this instance: they are not in the change log the
// caches follow, and neither are their audit entries, which repeat their
// values. Every other table of entityTables and plainTables is replicated,
// so a new table with secrets or patient data must be added here.
var localTables = []string{
	// Patient data. A mission's transport is replicated, not whose it is.
	tablePatients, tablePatientMissions, tablePatientUHS, "transport_requests",
	// Secrets. The graph of a workflow holds the secret headers of its
	// webhooks; a cache runs no workflows.
	"workflows", "backup_instance_tokens", "task_action_secrets",
	"api_tokens", "mcp_tokens", "mcp_token_scopes",
	// Every instance has its own.
	"sessions", "screens", "worker_inbox", "worker_inbox_runs", "disabled_user_events",
	"goose_db_version", tokens.VersionTable,
}

// replicaTables says for every table whether the caches get it.
func replicaTables() replica.Tables {
	out := replica.Tables{Local: localTables}

	for _, name := range slices.Concat(entityTables, plainTables) {
		switch {
		case slices.Contains(localTables, name):
		case name == auditLogTable:
			out.Replicated = append(out.Replicated, replica.Table{Name: name, OmitColumn: "entity_type", OmitValues: localTables})
		default:
			out.Replicated = append(out.Replicated, replica.Table{Name: name})
		}
	}

	return out
}

// SetupReplica prepares the migrated database for its role in the
// replication (tmd-kit replica).
func SetupReplica(ctx context.Context, pool *pgxpool.Pool, role replica.Role) (*replica.Store, error) {
	var version int64

	err := withProvider(pool, func(p *goose.Provider) error {
		var err error

		version, _, err = p.GetVersions(ctx)

		return err
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: reading the migration version: %w", err)
	}

	store, err := replica.Setup(ctx, pool, replica.SetupOptions{
		Service: domain.ServiceName, Role: role, Schema: strconv.FormatInt(version, 10), Tables: replicaTables(),
	})
	if err != nil {
		return nil, fmt.Errorf("postgres: %w", err)
	}

	return store, nil
}

// DisableReplica stops recording changes, in case the instance had a role
// before.
func DisableReplica(ctx context.Context, pool *pgxpool.Pool) error {
	if err := replica.Disable(ctx, pool); err != nil {
		return fmt.Errorf("postgres: %w", err)
	}

	return nil
}
