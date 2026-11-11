package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// BackupStatus provides the state of a go-backup-tool instance's jobs.
type BackupStatus interface {
	Status(ctx context.Context) ([]domain.BackupJob, error)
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

// BackupStatusResponse is GET /api/v1/backup-status: whether a backup server
// is configured, its shown jobs, and when they were read.
type BackupStatusResponse struct {
	Enabled   bool                `json:"enabled"`
	CheckedAt *string             `json:"checked_at"`
	Jobs      []BackupJobResponse `json:"jobs"`
}

// BackupStatusHandler serves GET /api/v1/backup-status, proxied from
// go-backup-tool so its token stays on the server. Without a backup server
// (nil status) it answers an empty, disabled status.
type BackupStatusHandler struct {
	status BackupStatus
	now    func() time.Time
}

// NewBackupStatusHandler creates a BackupStatusHandler; status may be nil.
func NewBackupStatusHandler(status BackupStatus) *BackupStatusHandler {
	return &BackupStatusHandler{status: status, now: time.Now}
}

// Get returns the state of the shown jobs.
func (h *BackupStatusHandler) Get(c *gin.Context) {
	if h.status == nil {
		c.JSON(http.StatusOK, BackupStatusResponse{Jobs: []BackupJobResponse{}})
		return
	}
	jobs, err := h.status.Status(c.Request.Context())
	if err != nil {
		writeBackupError(c, err)
		return
	}
	checked := formatTime(h.now())
	out := BackupStatusResponse{Enabled: true, CheckedAt: &checked, Jobs: make([]BackupJobResponse, len(jobs))}
	for i, j := range jobs {
		targets := make([]BackupTargetResponse, len(j.Targets))
		for k, t := range j.Targets {
			targets[k] = BackupTargetResponse{
				Server: t.Server, Bucket: t.Bucket, Kind: t.Kind, State: string(t.State), Error: t.Error,
			}
		}
		out.Jobs[i] = BackupJobResponse{
			Name: j.Name, Kind: j.Kind, State: string(j.State), Error: j.Error,
			Interval: j.Interval, Size: j.Size,
			LastStart: formatOptionalTime(j.LastStart), LastEnd: formatOptionalTime(j.LastEnd),
			NextRun: formatOptionalTime(j.NextRun), Targets: targets,
		}
	}
	c.JSON(http.StatusOK, out)
}

func formatOptionalTime(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := formatTime(*t)
	return &s
}

func writeBackupError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, usecase.ErrBackupUnavailable):
		// The cause, which may name the backup server, stays in the log.
		slog.WarnContext(c.Request.Context(), "backup status request failed", "error", err)
		problem.Write(c, http.StatusBadGateway, usecase.ErrBackupUnavailable.Error())
	case errors.Is(err, context.Canceled):
		c.Abort()
	default:
		internalError(c, err)
	}
}
