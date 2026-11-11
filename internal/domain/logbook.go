package domain

import "time"

// Revocation records why, when and by whom a log entry or file was revoked.
// A revoked entry or file counts as deleted.
type Revocation struct {
	At     time.Time
	Reason string
	By     string
}

// LogEntry is an immutable entry in a mission's logbook. It can only be
// revoked.
type LogEntry struct {
	ID        string
	MissionID string
	// TypeID is the LogbookType, empty for a free-text type.
	TypeID string
	Text   string
	// Sender and Receiver are optional, e.g. the parties to a radio message.
	Sender   string
	Receiver string
	// Revoked is nil while the entry is active.
	Revoked *Revocation
	Meta
}

// LogFile is an immutable file attached to a log entry. Its content is a blob
// addressed by Digest. It can only be revoked.
type LogFile struct {
	ID        string
	MissionID string
	EntryID   string
	// Name is the file name without a directory.
	Name string
	// ContentText is an optional text rendering, e.g. a transcript.
	ContentText string
	// TypeID is the FileType.
	TypeID    string
	MediaType string
	Size      int64
	// Digest is the lowercase hex SHA-256 of the content.
	Digest string
	// Revoked is nil while the file is active.
	Revoked *Revocation
	// Pinned is nil unless the file is pinned to its mission.
	Pinned *Pin
	Meta
}

// Pin records when and by whom a log file was pinned to its mission.
type Pin struct {
	At time.Time
	By string
}

// LogFilter selects log entries or files of a mission.
type LogFilter struct {
	// MissionID is required.
	MissionID string
	// EntryID, if set, selects the files of this entry (files only).
	EntryID string
	// IncludeRevoked also returns revoked entries or files.
	IncludeRevoked bool
	Page
}
