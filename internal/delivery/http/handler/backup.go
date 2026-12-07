package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// BackupStatus provides the state of the go-backup-tool instances' jobs.
type BackupStatus interface {
	Status(ctx context.Context) ([]usecase.BackupInstanceStatus, error)
}

// BackupTargetResponse is a target of a BackupJobResponse.
type BackupTargetResponse struct {
	Server string `json:"server"`
	Bucket string `json:"bucket"`
	Kind   string `json:"kind"`
	State  string `json:"state"`
	Error  string `json:"error,omitempty"`
}

// BackupJobResponse is a job of GET /api/v1/backup-status. Unset times are
// null.
type BackupJobResponse struct {
	Name      string                 `json:"name"`
	Kind      string                 `json:"kind"`
	State     string                 `json:"state"`
	Error     string                 `json:"error,omitempty"`
	Interval  string                 `json:"interval,omitempty"`
	Size      string                 `json:"size,omitempty"`
	LastStart *string                `json:"last_start"`
	LastEnd   *string                `json:"last_end"`
	NextRun   *string                `json:"next_run"`
	Targets   []BackupTargetResponse `json:"targets"`
}

// BackupInstanceStatusResponse is an instance of GET /api/v1/backup-status
// with its shown jobs, or an error when it could not be read.
type BackupInstanceStatusResponse struct {
	ID    string              `json:"id"`
	Name  string              `json:"name"`
	Error string              `json:"error,omitempty"`
	Jobs  []BackupJobResponse `json:"jobs"`
	// Version is go-backup-tool's release or short commit; null when unknown.
	Version *string `json:"version"`
}

// BackupStatusResponse is GET /api/v1/backup-status: whether an instance is
// configured, each one's shown jobs, and when they were read.
type BackupStatusResponse struct {
	Enabled   bool                           `json:"enabled"`
	CheckedAt *string                        `json:"checked_at"`
	Instances []BackupInstanceStatusResponse `json:"instances"`
}

// BackupStatusHandler serves GET /api/v1/backup-status, proxied from the
// go-backup-tool instances so their tokens stay on the server. Without any
// (nil status, or none configured) it answers an empty, disabled status.
type BackupStatusHandler struct {
	status BackupStatus
	now    func() time.Time
}

// NewBackupStatusHandler creates a BackupStatusHandler; status may be nil.
func NewBackupStatusHandler(status BackupStatus) *BackupStatusHandler {
	return &BackupStatusHandler{status: status, now: time.Now}
}

// Get returns the state of the shown jobs of every instance.
func (h *BackupStatusHandler) Get(c *gin.Context) {
	if h.status == nil {
		c.JSON(http.StatusOK, BackupStatusResponse{Instances: []BackupInstanceStatusResponse{}})
		return
	}

	statuses, err := h.status.Status(c.Request.Context())
	if err != nil {
		writeBackupError(c, err)
		return
	}

	checked := formatTime(h.now())

	out := BackupStatusResponse{
		Enabled: len(statuses) > 0, Instances: make([]BackupInstanceStatusResponse, len(statuses)),
	}
	if out.Enabled {
		out.CheckedAt = &checked
	}

	for i, st := range statuses {
		r := BackupInstanceStatusResponse{ID: st.Instance.ID, Name: st.Instance.Name, Jobs: toBackupJobResponses(st.Jobs)}
		if st.Version != "" {
			r.Version = &st.Version
		}

		if st.Err != nil {
			// The cause, which may name the backup server, stays in the log.
			slog.WarnContext(c.Request.Context(), "backup status request failed",
				"instance", st.Instance.Name, "error", st.Err)

			r.Error = usecase.ErrBackupUnavailable.Error()
		}

		out.Instances[i] = r
	}

	c.JSON(http.StatusOK, out)
}

func toBackupJobResponses(jobs []domain.BackupJob) []BackupJobResponse {
	out := make([]BackupJobResponse, len(jobs))
	for i, j := range jobs {
		targets := make([]BackupTargetResponse, len(j.Targets))
		for k, t := range j.Targets {
			targets[k] = BackupTargetResponse{
				Server: t.Server, Bucket: t.Bucket, Kind: t.Kind, State: string(t.State), Error: t.Error,
			}
		}

		out[i] = BackupJobResponse{
			Name: j.Name, Kind: j.Kind, State: string(j.State), Error: j.Error,
			Interval: j.Interval, Size: j.Size,
			LastStart: formatOptionalTime(j.LastStart), LastEnd: formatOptionalTime(j.LastEnd),
			NextRun: formatOptionalTime(j.NextRun), Targets: targets,
		}
	}

	return out
}

func formatOptionalTime(t *time.Time) *string {
	if t == nil {
		return nil
	}

	s := formatTime(*t)

	return &s
}

func writeBackupError(c *gin.Context, err error) {
	if errors.Is(err, context.Canceled) {
		c.Abort()
		return
	}

	internalError(c, err)
}
