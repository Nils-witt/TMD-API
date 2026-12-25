package postgres

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"nilswitt.dev/tmd-kit/replica"
	"nilswitt.dev/tmd-kit/tokens"
)

// Names the expected schema below refers to more than once.
const (
	typeText             = "text"
	typeTrigger          = "trigger"
	typeUUID             = "uuid"
	fnAuditRowChange     = "audit_row_change"
	fnActorUserIDs       = "actor_user_ids"
	fnPatientHasPlace    = "patient_has_place"
	fnPatientNoDelete    = "patient_no_delete"
	tablePatients        = "patients"
	tablePatientMissions = "patient_missions"
	tablePatientUHS      = "patient_uhs"
	tableTasks           = "tasks"
	tableMsgReceivers    = "message_receivers"
)

// Expected schema, kept in sync with the migrations. Every table in the
// schema must be listed in entityTables or plainTables, so a new table cannot
// silently skip the entity convention (see CLAUDE.md).
var (
	// entityTables follow the entity convention: UUIDv7 id, created_* /
	// updated_* maintained by entity_meta() and changes recorded by
	// audit_row_change().
	entityTables = []string{
		"users", "groups",
		"mission_type_groups", "mission_types", "logbook_types", "file_types", "scopes", "transmission_ways",
		"missions", "log_entries", "log_files", tableTasks, "map_styles",
		"dashboard_layouts", "user_preferences", "export_templates", "reports",
		"group_permissions", "map_settings", "service_urls", "workflows", "backup_instances",
		"mission_units", "unit_scopes",
		tablePatients, tablePatientMissions, "uhs", tablePatientUHS, "transport_requests", "medical_categories", "text_blocks",
		"user_functions", "user_function_permissions", "user_function_groups", "user_permissions",
		"message_settings", "message_tags", "messages",
		"unit_types", "aao_rules", "aao_rule_items", "aao_substitutions", "aao_settings",
		"sketch_groups", "sketch_shapes", "scope_map_settings", "mission_settings",
		"instances", "wmts_layers",
	}
	// plainTables are allowed without the entity convention. The static
	// token tables and their goose table belong to tmd-kit (tokens.Migrate),
	// which defines them the same in every TMD service.
	plainTables = []string{
		"audit_log", "backup_instance_tokens", "goose_db_version", "message_files",
		tableMsgReceivers, "message_tag_links", "provider_logouts",
		"report_shared_users", "report_signatures", "report_signature_fields",
		"export_template_file_types", "export_template_signature_fields", "disabled_user_events", "sessions", "screens", "task_action_secrets", "user_groups",
		"sketch_history", "sketch_timeline",
		"worker_inbox", "worker_inbox_runs",
		"api_tokens", "mcp_tokens", "mcp_token_scopes", tokens.VersionTable,
	}

	// functions lists each required function with its result type and the SHA-256 of its body (see functionHash). When a
	// migration changes a function, update its hash; the integrity test
	// prints the new value.
	functions = map[string]function{
		"gen_uuid_v7":            {Result: typeUUID, Hash: "b36d41d58118a319ad37b0a76f47b4dcb04a1384637b83839e0adf93824c3e00"},
		"audit_actor":            {Result: typeText, Hash: "0f063ac304170c6c1c24462250371d3fc73fe8d5889f96cf16fde1a78696866d"},
		"entity_meta":            {Result: typeTrigger, Hash: "8efadf796c8b562650443cfff22f8979e922ed1bfb87f70fc2a3cf6d8dd15317"},
		fnAuditRowChange:         {Result: typeTrigger, Hash: "46cf33a445a871f12234acc883da8792a056f1fcc08386883a58a37cf727fa06"},
		"log_immutable":          {Result: typeTrigger, Hash: "12dac679a7c55415acebc8ab1472661d9c06736c32ae5446a29ee9473814fd4e"},
		"audit_notify":           {Result: typeTrigger, Hash: "4dcfd85a6cc4c737fb1be0d182cb1ad9879de18cc2837bd469de77cea605742e"},
		"release_mission_units":  {Result: typeTrigger, Hash: "40b1091c976f6fb9e940902b52a544719a6d09e7c94dca8f33bd499644f50f5d"},
		fnPatientHasPlace:        {Result: typeTrigger, Hash: "af7cab929af20ffbbfdca29329d432a200e2d038bbbee2210d4bd567d996ac5c"},
		"uhs_guard":              {Result: typeTrigger, Hash: "3834b4c842c177257409089cc94a68f193b60c59820bd10fdf89d50fe021ccbc"},
		"patient_uhs_guard":      {Result: typeTrigger, Hash: "01a2bdf8f80ca170a0a222fbc92c73000c98cd9a0e9f9acc7fcb2bd9910cb93b"},
		"patient_mission_frozen": {Result: typeTrigger, Hash: "53d93e87d52e7796b2376a99f28bd5f81b9ba5f438004e0e03ef6097155d3094"},
		fnPatientNoDelete:        {Result: typeTrigger, Hash: "3dff88882c3dcf91c7273eede1a2bf8cb6d97988893d845f1247f3c5edaf06a8"},
		"message_immutable":      {Result: typeTrigger, Hash: "568c4097976faba6b94a5b08802e3e7cb1022884adc98aca74d3da48f4782c0f"},
		"message_receiver_guard": {Result: typeTrigger, Hash: "98d7b2464b72eacf62377d2bc794a782a9e8c91c4af4325e413f84adf2517400"},
		fnActorUserIDs:           {Result: typeTrigger, Hash: "74d787aecbaf7287d63b0f39ff98e6646203c6934cdfb2313bb9536dbe7b0b66"},
		"task_action_final":      {Result: typeTrigger, Hash: "6868208a3549522d23c12dc2586d5660060454457ba0a3f294be840812c16d24"},
		// Migration 00057.
		"scope_subtree(root text)": {Result: "SETOF text", Hash: "01c683e39830125873fc596c628db42de201bbd81d67fe8461f54b6df61dc02b"},
	}

	// extraTriggers are required in addition to the per-entity triggers.
	extraTriggers = []trigger{
		{Name: "user_groups_audit", Table: "user_groups", Function: fnAuditRowChange, Type: afterAllRow, Args: []string{"user_id"}},
		{Name: "log_entries_immutable", Table: "log_entries", Function: "log_immutable", Type: beforeUpdateRow},
		{Name: "log_files_immutable", Table: "log_files", Function: "log_immutable", Type: beforeUpdateRow},
		{Name: "audit_log_notify", Table: "audit_log", Function: "audit_notify", Type: afterInsertRow},
		{Name: "missions_release_units", Table: "missions", Function: "release_mission_units", Type: afterUpdateRow},
		{Name: "patients_has_place", Table: "patients", Function: fnPatientHasPlace, Type: afterAllRow},
		{Name: "patient_missions_has_place", Table: tablePatientMissions, Function: fnPatientHasPlace, Type: afterAllRow},
		{Name: "patient_uhs_has_place", Table: tablePatientUHS, Function: fnPatientHasPlace, Type: afterAllRow},
		{Name: "patient_uhs_guard", Table: tablePatientUHS, Function: "patient_uhs_guard", Type: beforeInsertUpdateRow},
		{Name: "uhs_guard", Table: "uhs", Function: "uhs_guard", Type: beforeUpdateRow},
		{Name: "patient_missions_frozen", Table: tablePatientMissions, Function: "patient_mission_frozen", Type: beforeInsertUpdateRow},
		{Name: "patients_no_delete", Table: "patients", Function: fnPatientNoDelete, Type: beforeDeleteRow},
		{Name: "patient_missions_no_delete", Table: tablePatientMissions, Function: fnPatientNoDelete, Type: beforeDeleteRow},
		{Name: "patient_uhs_no_delete", Table: tablePatientUHS, Function: fnPatientNoDelete, Type: beforeDeleteRow},
		{Name: "messages_immutable", Table: "messages", Function: "message_immutable", Type: beforeUpdateRow},
		{Name: "message_receivers_audit", Table: tableMsgReceivers, Function: fnAuditRowChange, Type: afterAllRow, Args: []string{"message"}},
		{Name: "message_receivers_guard", Table: tableMsgReceivers, Function: "message_receiver_guard", Type: beforeUpdateDeleteRow},
		{Name: "message_tag_links_audit", Table: "message_tag_links", Function: fnAuditRowChange, Type: afterAllRow, Args: []string{"message"}},
		{Name: "report_shared_users_audit", Table: "report_shared_users", Function: fnAuditRowChange, Type: afterAllRow, Args: []string{"report"}},
		{Name: "report_signatures_audit", Table: "report_signatures", Function: fnAuditRowChange, Type: afterAllRow, Args: []string{"report"}},
		// Migration 00060.
		{Name: "report_signature_fields_audit", Table: "report_signature_fields", Function: fnAuditRowChange, Type: afterAllRow, Args: []string{"report"}},
		{Name: "export_template_file_types_audit", Table: "export_template_file_types", Function: fnAuditRowChange, Type: afterAllRow, Args: []string{"template"}},
		{Name: "export_template_signature_fields_audit", Table: "export_template_signature_fields", Function: fnAuditRowChange, Type: afterAllRow, Args: []string{"template"}},
		// Migration 00052: the user IDs of the actor columns.
		{Name: "log_entries_actor_ids", Table: "log_entries", Function: fnActorUserIDs, Type: beforeInsertUpdateRow, Args: []string{"revoked_by"}},
		{Name: "log_files_actor_ids", Table: "log_files", Function: fnActorUserIDs, Type: beforeInsertUpdateRow, Args: []string{"revoked_by", "pinned_by"}},
		{Name: "message_receivers_actor_ids", Table: tableMsgReceivers, Function: fnActorUserIDs, Type: beforeInsertUpdateRow, Args: []string{"acknowledged_by"}},
		{Name: "mission_units_actor_ids", Table: "mission_units", Function: fnActorUserIDs, Type: beforeInsertUpdateRow, Args: []string{"released_by"}},
		{Name: "patient_uhs_actor_ids", Table: tablePatientUHS, Function: fnActorUserIDs, Type: beforeInsertUpdateRow, Args: []string{"arrived_by", "checked_out_by"}},
		{Name: "reports_actor_ids", Table: "reports", Function: fnActorUserIDs, Type: beforeInsertUpdateRow, Args: []string{"signed_by"}},
		{Name: "tasks_actor_ids", Table: tableTasks, Function: fnActorUserIDs, Type: beforeInsertUpdateRow, Args: []string{"done_by", "archived_by"}},
		{Name: "tasks_action_final", Table: tableTasks, Function: "task_action_final", Type: beforeUpdateRow},
		// Migration 00055.
		{Name: "sketch_history_actor_ids", Table: "sketch_history", Function: fnActorUserIDs, Type: beforeInsertUpdateRow, Args: []string{"created_by"}},
		{Name: "sketch_timeline_actor_ids", Table: "sketch_timeline", Function: fnActorUserIDs, Type: beforeInsertUpdateRow, Args: []string{"created_by"}},
	}
)

// pg_trigger.tgtype bits.
const (
	tgRow    = 1 << 0
	tgBefore = 1 << 1
	tgInsert = 1 << 2
	tgDelete = 1 << 3
	tgUpdate = 1 << 4

	beforeInsertUpdateRow = tgRow | tgBefore | tgInsert | tgUpdate
	afterAllRow           = tgRow | tgInsert | tgDelete | tgUpdate
	beforeUpdateRow       = tgRow | tgBefore | tgUpdate
	beforeDeleteRow       = tgRow | tgBefore | tgDelete
	beforeUpdateDeleteRow = tgRow | tgBefore | tgUpdate | tgDelete
	afterInsertRow        = tgRow | tgInsert
	afterUpdateRow        = tgRow | tgUpdate
)

type function struct {
	Result string
	Hash   string
}

type trigger struct {
	Name     string
	Table    string
	Function string
	Type     int16
	Args     []string
}

// column describes the expected shape of an entity convention column.
type column struct {
	Name     string
	Type     string
	Nullable bool
	Default  string // substring the column default must contain, if set
}

var entityColumns = []column{
	{Name: "id", Type: typeUUID, Default: "gen_uuid_v7()"},
	{Name: "created_by", Type: typeText},
	{Name: "updated_by", Type: typeText},
	// The users behind created_by and updated_by; NULL for a service actor
	// (migration 00052).
	{Name: "created_by_id", Type: typeUUID, Nullable: true},
	{Name: "updated_by_id", Type: typeUUID, Nullable: true},
	{Name: "created_at", Type: "timestamp with time zone"},
	{Name: "updated_at", Type: "timestamp with time zone"},
	{Name: "deleted_at", Type: "timestamp with time zone", Nullable: true},
	// The session's function and scope of the change (migration 00027); the
	// IDs are NULL where they are no row (migration 00052).
	{Name: "created_function_id", Type: typeUUID, Nullable: true},
	{Name: "created_function", Type: typeText},
	{Name: "created_scope_id", Type: typeUUID, Nullable: true},
	{Name: "created_scope", Type: typeText},
	{Name: "updated_function_id", Type: typeUUID, Nullable: true},
	{Name: "updated_function", Type: typeText},
	{Name: "updated_scope_id", Type: typeUUID, Nullable: true},
	{Name: "updated_scope", Type: typeText},
}

// Verify checks that the database schema matches what this binary expects:
// every embedded migration is applied and none unknown to it, the required
// functions exist, entity tables carry the convention columns, and all
// metadata, audit and immutability triggers are installed and enabled. It
// reports every problem found, not only the first.
func Verify(ctx context.Context, pool *pgxpool.Pool) error {
	var problems []error

	add := func(format string, args ...any) { problems = append(problems, fmt.Errorf(format, args...)) }

	if err := verifyMigrations(ctx, pool, add); err != nil {
		return fmt.Errorf("postgres: verifying schema: %w", err)
	}

	if err := verifyTables(ctx, pool, add); err != nil {
		return fmt.Errorf("postgres: verifying schema: %w", err)
	}

	if err := verifyFunctions(ctx, pool, add); err != nil {
		return fmt.Errorf("postgres: verifying schema: %w", err)
	}

	if err := verifyTriggers(ctx, pool, add); err != nil {
		return fmt.Errorf("postgres: verifying schema: %w", err)
	}

	if len(problems) > 0 {
		return fmt.Errorf("postgres: schema integrity check failed:\n%w", errors.Join(problems...))
	}

	return nil
}

func verifyMigrations(ctx context.Context, pool *pgxpool.Pool, add func(string, ...any)) error {
	return withProvider(pool, func(p *goose.Provider) error {
		statuses, err := p.Status(ctx)
		if err != nil {
			return fmt.Errorf("reading migration status: %w", err)
		}

		for _, s := range statuses {
			if s.State != goose.StateApplied {
				add("migration %d (%s) is %s", s.Source.Version, s.Source.Path, s.State)
			}
		}

		current, target, err := p.GetVersions(ctx)
		if err != nil {
			return fmt.Errorf("reading migration versions: %w", err)
		}

		if current > target {
			add("database is at migration %d, newer than the latest known migration %d", current, target)
		}

		return nil
	})
}

func verifyTables(ctx context.Context, pool *pgxpool.Pool, add func(string, ...any)) error {
	tables, err := loadColumns(ctx, pool)
	if err != nil {
		return err
	}

	// Tables of tmd-kit replica are there once the instance had a role
	// (INSTANCE_ROLE); replica.Setup maintains them.
	replicaOwn := replica.OwnTables()

	for name := range tables {
		if !slices.Contains(entityTables, name) && !slices.Contains(plainTables, name) && !slices.Contains(replicaOwn, name) {
			add("table %s is unknown to the integrity check (entity convention not verified)", name)
		}
	}

	for _, name := range slices.Concat(entityTables, plainTables) {
		if tables[name] == nil {
			add("table %s is missing", name)
		}
	}

	for _, name := range entityTables {
		if cols := tables[name]; cols != nil {
			verifyEntityColumns(name, cols, add)
		}
	}

	return nil
}

// loadColumns returns the columns of every table of the schema by table and
// column name.
func loadColumns(ctx context.Context, pool *pgxpool.Pool) (map[string]map[string]column, error) {
	rows, err := pool.Query(ctx, `
SELECT c.table_name, c.column_name, c.data_type, c.is_nullable = 'YES', coalesce(c.column_default, '')
FROM information_schema.tables t
JOIN information_schema.columns c USING (table_schema, table_name)
WHERE t.table_schema = current_schema() AND t.table_type = 'BASE TABLE'`)
	if err != nil {
		return nil, fmt.Errorf("listing tables: %w", err)
	}

	tables := map[string]map[string]column{}

	var (
		table string
		col   column
	)

	_, err = pgx.ForEachRow(rows, []any{&table, &col.Name, &col.Type, &col.Nullable, &col.Default}, func() error {
		if tables[table] == nil {
			tables[table] = map[string]column{}
		}

		tables[table][col.Name] = col

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("listing tables: %w", err)
	}

	return tables, nil
}

// verifyEntityColumns checks that the entity table name has the columns of
// the entity convention.
func verifyEntityColumns(name string, cols map[string]column, add func(string, ...any)) {
	for _, want := range entityColumns {
		got, ok := cols[want.Name]
		switch {
		case !ok:
			add("table %s: column %s is missing", name, want.Name)
		case got.Type != want.Type:
			add("table %s: column %s has type %s, want %s", name, want.Name, got.Type, want.Type)
		case got.Nullable != want.Nullable:
			add("table %s: column %s nullable = %t, want %t", name, want.Name, got.Nullable, want.Nullable)
		case !strings.Contains(got.Default, want.Default):
			add("table %s: column %s default %q, want %s", name, want.Name, got.Default, want.Default)
		}
	}
}

func verifyFunctions(ctx context.Context, pool *pgxpool.Pool, add func(string, ...any)) error {
	rows, err := pool.Query(ctx, `
SELECT CASE WHEN p.pronargs = 0 THEN p.proname
            ELSE p.proname || '(' || pg_get_function_identity_arguments(p.oid) || ')' END,
       pg_get_function_result(p.oid), p.prosrc
FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
WHERE n.nspname = current_schema()`)
	if err != nil {
		return fmt.Errorf("listing functions: %w", err)
	}

	found := map[string]function{}

	var name, result, src string
	if _, err := pgx.ForEachRow(rows, []any{&name, &result, &src}, func() error {
		found[name] = function{Result: result, Hash: functionHash(src)}
		return nil
	}); err != nil {
		return fmt.Errorf("listing functions: %w", err)
	}

	for name, want := range functions {
		got, ok := found[name]
		// A function without arguments is listed by its bare name.
		if !strings.Contains(name, "(") {
			name += "()"
		}

		switch {
		case !ok:
			add("function %s is missing", name)
		case got.Result != want.Result:
			add("function %s returns %s, want %s", name, got.Result, want.Result)
		case got.Hash != want.Hash:
			add("function %s body hash is %s, want %s (changed outside the migrations, or its expected hash is outdated)", name, got.Hash, want.Hash)
		}
	}

	return nil
}

// functionHash returns the hex SHA-256 of a function body (pg_proc.prosrc,
// the text between the dollar quotes of CREATE FUNCTION). Line endings are
// normalised so that a CRLF checkout of the migrations hashes the same.
func functionHash(src string) string {
	sum := sha256.Sum256([]byte(strings.ReplaceAll(src, "\r\n", "\n")))
	return hex.EncodeToString(sum[:])
}

func verifyTriggers(ctx context.Context, pool *pgxpool.Pool, add func(string, ...any)) error {
	found, err := loadTriggers(ctx, pool)
	if err != nil {
		return err
	}

	for _, w := range expectedTriggers() {
		got, ok := found[triggerKey{w.Table, w.Name}]
		switch {
		case !ok:
			add("trigger %s on %s is missing", w.Name, w.Table)
		case got.disabled:
			add("trigger %s on %s is disabled", w.Name, w.Table)
		case got.Function != w.Function:
			add("trigger %s on %s executes %s(), want %s()", w.Name, w.Table, got.Function, w.Function)
		case got.Type != w.Type:
			add("trigger %s on %s has timing/events %s, want %s", w.Name, w.Table, describeTriggerType(got.Type), describeTriggerType(w.Type))
		case !slices.Equal(got.Args, w.Args):
			add("trigger %s on %s has arguments %q, want %q", w.Name, w.Table, got.Args, w.Args)
		}
	}

	return nil
}

type triggerKey struct{ table, name string }

// foundTrigger is a trigger of the schema and whether it is disabled.
type foundTrigger struct {
	trigger
	disabled bool
}

// expectedTriggers returns the triggers the schema must have: the meta and
// audit triggers of every entity table and the extra ones.
func expectedTriggers() []trigger {
	want := slices.Clone(extraTriggers)
	for _, table := range entityTables {
		want = append(want,
			trigger{Name: table + "_meta", Table: table, Function: "entity_meta", Type: beforeInsertUpdateRow},
			trigger{Name: table + "_audit", Table: table, Function: fnAuditRowChange, Type: afterAllRow},
		)
	}

	return want
}

// loadTriggers returns the triggers of the schema by table and name.
func loadTriggers(ctx context.Context, pool *pgxpool.Pool) (map[triggerKey]foundTrigger, error) {
	rows, err := pool.Query(ctx, `
SELECT t.tgname, c.relname, p.proname, t.tgtype, t.tgenabled, t.tgargs
FROM pg_trigger t
JOIN pg_class c ON c.oid = t.tgrelid
JOIN pg_namespace n ON n.oid = c.relnamespace
JOIN pg_proc p ON p.oid = t.tgfoid
WHERE NOT t.tgisinternal AND n.nspname = current_schema()`)
	if err != nil {
		return nil, fmt.Errorf("listing triggers: %w", err)
	}

	found := map[triggerKey]foundTrigger{}

	var (
		tg      trigger
		enabled string
		args    []byte
	)
	if _, err := pgx.ForEachRow(rows, []any{&tg.Name, &tg.Table, &tg.Function, &tg.Type, &enabled, &args}, func() error {
		tg.Args = splitTriggerArgs(args)
		// 'O' fires in origin and local mode, 'A' always; 'D' is disabled
		// and 'R' fires only on replicas.
		found[triggerKey{tg.Table, tg.Name}] = foundTrigger{trigger: tg, disabled: enabled != "O" && enabled != "A"}

		return nil
	}); err != nil {
		return nil, fmt.Errorf("listing triggers: %w", err)
	}

	return found, nil
}

// splitTriggerArgs decodes pg_trigger.tgargs: each argument is terminated by
// a NUL byte.
func splitTriggerArgs(b []byte) []string {
	if len(b) == 0 {
		return nil
	}

	parts := bytes.Split(bytes.TrimSuffix(b, []byte{0}), []byte{0})

	args := make([]string, len(parts))
	for i, p := range parts {
		args[i] = string(p)
	}

	return args
}

func describeTriggerType(t int16) string {
	var b strings.Builder
	if t&tgBefore != 0 {
		b.WriteString("BEFORE")
	} else {
		b.WriteString("AFTER")
	}

	var events []string

	for _, e := range []struct {
		bit  int16
		name string
	}{{tgInsert, "INSERT"}, {tgUpdate, "UPDATE"}, {tgDelete, "DELETE"}} {
		if t&e.bit != 0 {
			events = append(events, e.name)
		}
	}

	b.WriteString(" " + strings.Join(events, " OR "))

	if t&tgRow != 0 {
		b.WriteString(" FOR EACH ROW")
	} else {
		b.WriteString(" FOR EACH STATEMENT")
	}

	return b.String()
}
