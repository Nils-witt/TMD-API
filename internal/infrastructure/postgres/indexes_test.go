package postgres_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres/pgtest"
)

// errRollback ends a transaction whose writes are only for the test.
var errRollback = errors.New("rollback")

// TestMissionIndexesUsable checks that the mission queries use the indexes
// of migration 00023 on a table with realistic statistics, seeded and
// analyzed in a transaction that is rolled back.
func TestMissionIndexesUsable(t *testing.T) {
	t.Parallel()
	pool := pgtest.NewPool(t)
	ctx := t.Context()

	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		// Like in production, most missions are closed and few open.
		// created_at is set by entity_meta to now(), so all seeded rows share
		// it; the created_at query below matches none of them.
		if _, err := tx.Exec(ctx, `
SELECT set_config('app.actor', 'test', true);
INSERT INTO missions (occurred_event, address_city, status)
SELECT 'event ' || g, 'city ' || g, CASE WHEN g % 200 = 0 THEN 'open' ELSE 'closed' END
FROM generate_series(1, 20000) g;
ANALYZE missions;`); err != nil {
			return err
		}

		for query, index := range map[string]string{
			`SELECT id FROM missions WHERE deleted_at IS NULL AND occurred_event ILIKE '%event 1234%'`:       "missions_occurred_event_trgm_idx",
			`SELECT id FROM missions WHERE deleted_at IS NULL AND address_city ILIKE '%city 777%'`:           "missions_address_city_trgm_idx",
			`SELECT id FROM missions WHERE deleted_at IS NULL AND status = 'open' ORDER BY id DESC LIMIT 51`: "missions_status_idx",
			`SELECT id FROM missions WHERE deleted_at IS NULL AND created_at < now() - interval '1 day'`:     "missions_created_at_idx",
		} {
			rows, err := tx.Query(ctx, `EXPLAIN `+query)
			if err != nil {
				return err
			}

			lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				return err
			}

			if plan := strings.Join(lines, "\n"); !strings.Contains(plan, index) {
				t.Errorf("%s\ndoes not use %s:\n%s", query, index, plan)
			}
		}

		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatal(err)
	}
}
