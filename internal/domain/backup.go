package domain

import "time"

// BackupState is the state of a go-backup-tool job or target, as
// go-backup-tool reports it: idle (never run), running, ok, incomplete (a job
// that reached some targets, not all) or failed.
type BackupState string

// BackupJob is a backup job of a go-backup-tool instance with the state of
// its last run on each of its targets. The times are nil when unset (never
// run, not scheduled).
type BackupJob struct {
	Name      string
	Kind      string
	State     BackupState
	Error     string
	Interval  string
	Size      string
	LastStart *time.Time
	LastEnd   *time.Time
	NextRun   *time.Time
	Targets   []BackupTarget
}

// BackupTarget is where a job uploads to: a server's bucket.
type BackupTarget struct {
	Server string
	Bucket string
	Kind   string
	State  BackupState
	Error  string
}

// BackupInstance is a go-backup-tool instance the SPA's menu bar shows: its
// API at URL (https, or http on a loopback host), the shown Jobs in order
// (none = every job). Names are unique case-insensitively among the active
// instances. The API token is kept apart and never leaves the server;
// HasToken tells whether one is stored.
type BackupInstance struct {
	ID       string
	Name     string
	URL      string
	Jobs     []string
	HasToken bool
	Meta
}
