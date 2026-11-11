package http_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	httpdelivery "github.com/nils-witt/universal-go-api/internal/delivery/http"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

type fakeBackupSource struct {
	jobs []domain.BackupJob
	err  error
}

func (f fakeBackupSource) Status(context.Context) ([]domain.BackupJob, error) { return f.jobs, f.err }

func newBackupEnv(t *testing.T, src usecase.BackupStatusSource, jobs ...string) testEnv {
	t.Helper()
	return newEnvWithAdminGroup(t, adminGroup, func(d *httpdelivery.Deps) {
		if src != nil {
			d.BackupStatus = usecase.NewBackupStatusService(src, jobs)
		}
	})
}

func TestBackupStatus_Disabled(t *testing.T) {
	t.Parallel()
	env := newBackupEnv(t, nil)
	if rec := getAs(env, "/api/v1/backup-status"); rec.Code != 200 ||
		rec.Body.String() != `{"enabled":false,"checked_at":null,"jobs":[]}` {
		t.Errorf("status = %d %s", rec.Code, rec.Body)
	}
}

func TestBackupStatus_FiltersJobs(t *testing.T) {
	t.Parallel()
	src := fakeBackupSource{jobs: []domain.BackupJob{
		{Name: "files", State: "ok", Targets: []domain.BackupTarget{{Server: "nas", Bucket: "f", Kind: "local", State: "ok"}}},
		{Name: "other", State: "failed"},
		{Name: "db", State: "failed", Targets: []domain.BackupTarget{{Server: "nas", Bucket: "d", Kind: "local", State: "failed", Error: "disk full"}}},
	}}
	env := newBackupEnv(t, src, "db", "files", "missing")
	rec := getAs(env, "/api/v1/backup-status")
	if rec.Code != 200 {
		t.Fatalf("status = %d %s", rec.Code, rec.Body)
	}
	var got struct {
		Enabled   bool    `json:"enabled"`
		CheckedAt *string `json:"checked_at"`
		Jobs      []struct {
			Name    string  `json:"name"`
			LastEnd *string `json:"last_end"`
			Targets []struct {
				State string `json:"state"`
				Error string `json:"error"`
			} `json:"targets"`
		} `json:"jobs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Enabled || got.CheckedAt == nil || len(got.Jobs) != 2 || got.Jobs[0].Name != "db" || got.Jobs[1].Name != "files" ||
		got.Jobs[0].LastEnd != nil || got.Jobs[0].Targets[0].Error != "disk full" {
		t.Errorf("status = %s", rec.Body)
	}
}

func TestBackupStatus_Unavailable(t *testing.T) {
	t.Parallel()
	env := newBackupEnv(t, fakeBackupSource{err: errors.New("dial tcp: refused")})
	rec := getAs(env, "/api/v1/backup-status")
	if rec.Code != 502 || strings.Contains(rec.Body.String(), "dial") {
		t.Errorf("status = %d %s, want 502 without the cause", rec.Code, rec.Body)
	}
}
