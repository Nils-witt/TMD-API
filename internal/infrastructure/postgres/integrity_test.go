package postgres_test

import (
	"strings"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
)

func TestVerifyMigratedSchema(t *testing.T) {
	t.Parallel()

	pool := newPool(t)
	if err := postgres.Verify(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyPendingMigration(t *testing.T) {
	t.Parallel()

	pool := newEmptyPool(t)
	if err := postgres.MigrateTo(t.Context(), pool, 3); err != nil {
		t.Fatal(err)
	}

	err := postgres.Verify(t.Context(), pool)
	for _, want := range []string{"migration 4 (00004_missions.sql) is pending", "table missions is missing", "function log_immutable() is missing"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Verify() = %v, want it to report %q", err, want)
		}
	}
}

func TestVerifyDetectsDrift(t *testing.T) {
	t.Parallel()
	pool := newPool(t)

	ctx := t.Context()
	if _, err := pool.Exec(ctx, `
DROP TRIGGER missions_audit ON missions;
ALTER TABLE tasks DISABLE TRIGGER tasks_meta;
DROP TRIGGER user_groups_audit ON user_groups;
CREATE TRIGGER user_groups_audit AFTER INSERT OR UPDATE OR DELETE ON user_groups
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();
DROP TRIGGER groups_meta ON groups;
CREATE TRIGGER groups_meta BEFORE INSERT ON groups FOR EACH ROW EXECUTE FUNCTION entity_meta();
ALTER TABLE file_types ALTER COLUMN deleted_at SET NOT NULL;
ALTER TABLE logbook_types DROP COLUMN updated_by;
CREATE TABLE scratch (id int);
INSERT INTO goose_db_version (version_id, is_applied) VALUES (99999, true);`); err != nil {
		t.Fatal(err)
	}

	err := postgres.Verify(ctx, pool)
	if err == nil {
		t.Fatal("Verify() = nil, want drift reported")
	}

	for _, want := range []string{
		"trigger missions_audit on missions is missing",
		"trigger tasks_meta on tasks is disabled",
		`trigger user_groups_audit on user_groups has arguments [], want ["user_id"]`,
		"trigger groups_meta on groups has timing/events BEFORE INSERT FOR EACH ROW, want BEFORE INSERT OR UPDATE FOR EACH ROW",
		"table file_types: column deleted_at nullable = false, want true",
		"table logbook_types: column updated_by is missing",
		"table scratch is unknown",
		"database is at migration 99999, newer than the latest known migration 47",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Verify() error lacks %q:\n%v", want, err)
		}
	}
}

func TestVerifyDetectsChangedFunction(t *testing.T) {
	t.Parallel()
	pool := newPool(t)

	ctx := t.Context()
	if _, err := pool.Exec(ctx, `
DROP FUNCTION audit_actor() CASCADE;
CREATE FUNCTION audit_actor() RETURNS integer LANGUAGE sql AS 'SELECT 1';`); err != nil {
		t.Fatal(err)
	}

	err := postgres.Verify(ctx, pool)
	if want := "function audit_actor() returns integer, want text"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Verify() = %v, want it to report %q", err, want)
	}
}

func TestVerifyDetectsChangedFunctionBody(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	ctx := t.Context()
	// Same signature, but writes no longer need an actor.
	if _, err := pool.Exec(ctx, `
CREATE OR REPLACE FUNCTION audit_actor() RETURNS text LANGUAGE sql STABLE AS $$ SELECT 'anonymous' $$;`); err != nil {
		t.Fatal(err)
	}

	err := postgres.Verify(ctx, pool)
	if want := "function audit_actor() body hash is "; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Verify() = %v, want it to report %q", err, want)
	}
}
