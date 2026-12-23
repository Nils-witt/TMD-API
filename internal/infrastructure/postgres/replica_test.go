package postgres_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-kit/replica"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres"
)

// marker is in every value that must not reach a cache.
const marker = "TOPSECRET"

// TestReplica runs the cloud and a cache of it: the cache gets the data, but
// nothing about patients and no secrets. SetupReplica itself fails for a
// table nobody decided about, so this test does too.
func TestReplica(t *testing.T) {
	t.Parallel()

	cloud, vehicle := newPool(t), newPool(t)

	store, err := postgres.SetupReplica(t.Context(), cloud, replica.RoleSource)
	if err != nil {
		t.Fatal(err)
	}

	if err := postgres.Verify(t.Context(), cloud); err != nil {
		t.Errorf("the integrity check refuses the change log: %v", err)
	}

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	src, err := replica.NewSource(store, replica.SourceOptions{Key: key})
	if err != nil {
		t.Fatal(err)
	}

	follower := followerOf(t, store, vehicle, key)

	// Some before the snapshot and some after, as both must leave them out.
	missions := postgres.NewMissionRepository(cloud)
	for _, name := range []string{"before", "after"} {
		m := must[domain.Mission](t)(missions.Create(asActor(t, userAlice), domain.Mission{OccurredEvent: name, Status: domain.MissionOpen, Tags: []string{}}))
		addSecrets(t, cloud, m.ID)

		if err := src.Sequence(t.Context()); err != nil {
			t.Fatal(err)
		}

		if err := src.Maintain(t.Context()); err != nil {
			t.Fatal(err)
		}

		if err := follower.Sync(t.Context(), 0); err != nil {
			t.Fatal(err)
		}
	}

	got := must[[]domain.Mission](t)(postgres.NewMissionRepository(vehicle).List(asActor(t, userAlice), domain.MissionFilter{Limit: 10}))
	if len(got) != 2 {
		t.Errorf("the cache has the missions %+v, want 2", got)
	}

	leaks := tablesWith(t, vehicle, marker)
	if len(leaks) > 0 {
		t.Errorf("the cache has secrets in %v", leaks)
	}

	// The check above must be able to find them.
	if found := tablesWith(t, cloud, marker); len(found) != 5 {
		t.Errorf("the cloud has the secrets in %v, want patients, workflows, 2 tables of secrets and the audit log", found)
	}

	// Without a role again nothing is recorded, and the schema is accepted.
	if err := postgres.DisableReplica(t.Context(), cloud); err != nil {
		t.Fatal(err)
	}

	addSecrets(t, cloud, got[0].ID)

	if err := postgres.Verify(t.Context(), cloud); err != nil {
		t.Error(err)
	}
}

func followerOf(t *testing.T, store *replica.Store, pool *pgxpool.Pool, key *rsa.PrivateKey) *replica.Follower {
	t.Helper()

	h, err := replica.NewHandler(store, replica.HandlerOptions{
		ID:        "cloud",
		PublicKey: func(context.Context, string) (*rsa.PublicKey, error) { return &key.PublicKey, nil },
	})
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	client, err := replica.NewClient(replica.ClientOptions{BaseURL: srv.URL, RemoteID: "cloud", ID: "vehicle", Key: key, AllowHTTP: true})
	if err != nil {
		t.Fatal(err)
	}

	own, err := postgres.SetupReplica(t.Context(), pool, replica.RoleCache)
	if err != nil {
		t.Fatal(err)
	}

	f, err := replica.NewFollower(own, replica.FollowerOptions{
		SourceKey: &key.PublicKey,
		Remotes:   func(context.Context) (replica.Remotes, error) { return replica.Remotes{Source: client}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}

	return f
}

// addSecrets writes rows holding marker to tables a cache must not get.
func addSecrets(t *testing.T, pool *pgxpool.Pool, mission string) {
	t.Helper()

	err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(t.Context(), `SELECT set_config('app.actor', 'system', true)`)
		if err != nil {
			return err
		}

		for _, sql := range []string{
			`WITH p AS (INSERT INTO patients (last_name) VALUES ('` + marker + `') RETURNING id)
			 INSERT INTO patient_missions (patient, mission) SELECT id, $1::uuid FROM p`,
			`INSERT INTO workflows (name, graph) SELECT gen_random_uuid()::text, '{"h": "` + marker + `"}' WHERE $1::uuid IS NOT NULL`,
			`WITH t AS (INSERT INTO tasks (mission, name) VALUES ($1::uuid, 'task') RETURNING id)
			 INSERT INTO task_action_secrets (task, secrets) SELECT id, '{"h": "` + marker + `"}' FROM t`,
			`WITH b AS (INSERT INTO backup_instances (name, url) SELECT gen_random_uuid()::text, 'https://b.example' WHERE $1::uuid IS NOT NULL RETURNING id)
			 INSERT INTO backup_instance_tokens (instance_id, token) SELECT id, '` + marker + `' FROM b`,
		} {
			if _, err := tx.Exec(t.Context(), sql, mission); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// tablesWith returns the service's tables with a row containing text.
func tablesWith(t *testing.T, pool *pgxpool.Pool, text string) []string {
	t.Helper()

	rows, err := pool.Query(t.Context(), `SELECT tablename::text FROM pg_tables WHERE schemaname = current_schema() ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}

	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}

	var out []string

	for _, name := range names {
		// The log holds the payloads as bytes; what is in them is what the
		// cache makes of them.
		if strings.HasPrefix(name, "replica_") {
			continue
		}

		var found bool
		if err := pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT FROM `+name+` t WHERE t::text LIKE '%' || $1 || '%')`, text).Scan(&found); err != nil {
			t.Fatal(err)
		}

		if found {
			out = append(out, name)
		}
	}

	return out
}
