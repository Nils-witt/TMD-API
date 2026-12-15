package postgres_test

import (
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres"
)

// TestMigrateForeignKeys checks that migration 00052 carries the ID lists and
// usernames it replaces over to their tables and user IDs, drops what refers
// to nothing, and rolls back to the same data.
func TestMigrateForeignKeys(t *testing.T) {
	t.Parallel()
	pool := newEmptyPool(t)

	ctx := t.Context()
	if err := postgres.MigrateTo(ctx, pool, 51); err != nil {
		t.Fatal(err)
	}

	aliceID := must[string](t)(postgres.NewUserRepository(pool).Upsert(domain.WithActor(ctx, domain.SystemActor),
		domain.User{DirectoryID: dirAlice, Username: userAlice}))

	const ghost = missingID

	var tag, fn, sent, report, ghostLayout string

	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('app.actor', 'alice', true),
       set_config('app.function_id', $1, true), set_config('app.function', 'Ghost', true)`, ghost); err != nil {
			return err
		}

		return tx.QueryRow(ctx, `
WITH t AS (INSERT INTO message_tags (name, color, global) VALUES ('Weather', '#00ff00', true) RETURNING id),
     f AS (INSERT INTO user_functions (name) VALUES ('Lead') RETURNING id),
     m AS (INSERT INTO messages (sender_function_id, sender_function_name, priority, text, tags, origin)
           SELECT f.id::text, 'Lead', 2, 'Need water', ARRAY[$1::uuid, t.id, t.id], 'web' FROM t, f RETURNING id),
     a AS (INSERT INTO messages (sender_function_id, sender_function_name, priority, text, origin)
           VALUES ('all', 'All permissions', 2, 'Hello', 'web')),
     mi AS (INSERT INTO missions (occurred_event) VALUES ('Fire') RETURNING id),
     et AS (INSERT INTO export_templates (name, source) VALUES ('Report', 'x') RETURNING id),
     r AS (INSERT INTO reports (mission, template, pdf_digest, pdf_size, data, shared_users,
                                signed_digest, signed_size, signatures, signed_note, signed_by, signed_at)
           SELECT mi.id, et.id, repeat('a', 64), 1, '{}', ARRAY[$2::uuid, $1::uuid],
                  repeat('b', 64), 1,
                  jsonb_build_array(jsonb_build_object('user_id', $2::text, 'name', 'Alice', 'signed_at', now()),
                                    jsonb_build_object('user_id', NULL, 'name', 'Guest', 'signed_at', now())),
                  'n', 'alice', now()
           FROM mi, et RETURNING id),
     s AS (INSERT INTO sessions (username, function_name, scope_name, user_agent, subject, oidc_sid, uhs)
           VALUES ('alice', 'All', 'Global', '', 'sub', '', $1::uuid), ('ghost', 'All', 'Global', '', 'sub', '', NULL)),
     l AS (INSERT INTO dashboard_layouts (name, scope, owner, monitors, channels)
           VALUES ('Mine', 'user', 'alice', '[{}]', '[]'), ('Theirs', 'user', 'ghost', '[{}]', '[]')
           RETURNING id, owner),
     p AS (INSERT INTO user_preferences (username, default_layout_id)
           SELECT 'alice', l.id FROM l WHERE l.owner = 'ghost')
SELECT t.id::text, f.id::text, m.id::text, r.id::text, (SELECT l.id::text FROM l WHERE l.owner = 'ghost')
FROM t, f, m, r`, ghost, aliceID).Scan(&tag, &fn, &sent, &report, &ghostLayout)
	}); err != nil {
		t.Fatal(err)
	}

	if err := postgres.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}

	messages := postgres.NewMessageRepository(pool)

	m := must[domain.Message](t)(messages.Get(ctx, sent))
	if !slices.Equal(m.TagIDs, []string{tag}) || m.SenderFunctionID != fn {
		t.Errorf("message after migration: tags %v, sender %q", m.TagIDs, m.SenderFunctionID)
	}

	all := must[[]domain.Message](t)(messages.List(ctx, domain.MessageFilter{
		Scope: domain.MissionScopeGlobal, Box: domain.MessageSent, FunctionID: domain.AllPermissionsFunctionID, Limit: 10,
	}))
	if len(all) != 1 || all[0].Text != "Hello" {
		t.Errorf("messages sent with all permissions %+v", all)
	}

	var byID, functionID *string
	if err := pool.QueryRow(ctx, `SELECT created_by_id::text, created_function_id::text FROM messages WHERE id = $1`, sent).
		Scan(&byID, &functionID); err != nil || byID == nil || *byID != aliceID || functionID != nil {
		t.Errorf("message meta by %v, function %v (%v); want alice and none", byID, functionID, err)
	}

	r := must[domain.Report](t)(postgres.NewReportRepository(pool).Get(ctx, report))
	if !slices.Equal(r.SharedUsers, []string{aliceID}) || r.Signed == nil || len(r.Signed.Signatures) != 2 ||
		r.Signed.Signatures[0].UserID != aliceID || r.Signed.Signatures[1].UserID != "" || r.Signed.Signatures[1].Name != "Guest" {
		t.Errorf("report after migration %+v %+v", r.SharedUsers, r.Signed)
	}

	sessions := must[[]domain.Session](t)(postgres.NewSessionRepository(pool).ListActive(ctx, ""))
	if len(sessions) != 1 || sessions[0].Username != userAlice || sessions[0].UHSID != "" {
		t.Errorf("sessions after migration %+v", sessions)
	}

	var layouts int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM dashboard_layouts WHERE owner_id = $1`, aliceID).Scan(&layouts); err != nil || layouts != 1 {
		t.Errorf("alice's layouts after migration: %d, %v", layouts, err)
	}

	p := must[domain.Preferences](t)(postgres.NewLayoutRepository(pool).Preferences(ctx, domain.Viewer{Username: userAlice}))
	if p.DefaultLayoutID != "" {
		t.Errorf("default layout %q of a dropped layout", p.DefaultLayoutID)
	}

	if err := postgres.MigrateDownTo(ctx, pool, 51); err != nil {
		t.Fatal(err)
	}

	var (
		tags, shared []string
		sender       string
		username     string
	)
	if err := pool.QueryRow(ctx, `
SELECT m.tags::text[], m.sender_function_id, r.shared_users::text[], s.username
FROM messages m, reports r, sessions s WHERE m.id = $1 AND r.id = $2`, sent, report).
		Scan(&tags, &sender, &shared, &username); err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(tags, []string{tag}) || sender != fn || !slices.Equal(shared, []string{aliceID}) || username != userAlice {
		t.Errorf("after rolling back: tags %v, sender %q, shared %v, session of %q", tags, sender, shared, username)
	}
}
