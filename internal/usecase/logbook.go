package usecase

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// LogbookService manages the immutable log entries of missions and the files
// attached to them.
//
// Missions closed long ago and everything belonging to them need
// domain.PermissionMissionsHistoryView (else domain.ErrForbidden).
type LogbookService struct {
	repo     LogbookRepository
	missions MissionRepository
	blobs    BlobStore
}

// NewLogbookService creates a LogbookService.
func NewLogbookService(repo LogbookRepository, missions MissionRepository, blobs BlobStore) *LogbookService {
	return &LogbookService{repo: repo, missions: missions, blobs: blobs}
}

// FileUpload is a file to attach to a new log entry.
type FileUpload struct {
	// Name is the client's file name; any directory part is dropped.
	Name string
	// TypeID is the FileType.
	TypeID      string
	ContentText string
	// MediaType is the declared MIME type; empty means it is detected from
	// the content.
	MediaType string
	Content   io.Reader
}

// CreateEntry adds a log entry with its files to an open (not closed)
// mission.
func (s *LogbookService) CreateEntry(ctx context.Context, e domain.LogEntry, uploads []FileUpload) (domain.LogEntry, []domain.LogFile, error) {
	e = domain.LogEntry{MissionID: e.MissionID, TypeID: e.TypeID, Text: e.Text, Sender: e.Sender, Receiver: e.Receiver}
	if err := validateLogEntry(e); err != nil {
		return domain.LogEntry{}, nil, err
	}

	names := make([]string, len(uploads))
	for i, u := range uploads {
		names[i] = baseName(u.Name)
		if err := checkNotBlank("file name", names[i]); err != nil {
			return domain.LogEntry{}, nil, err
		}

		if err := checkRequiredRef("file type", u.TypeID); err != nil {
			return domain.LogEntry{}, nil, err
		}
	}

	// Blobs are stored first; a failed entry leaves at most unreferenced
	// content-addressed blobs behind.
	files := make([]domain.LogFile, 0, len(uploads))
	for i, u := range uploads {
		content, mediaType, err := detectMediaType(u.Content, u.MediaType)
		if err != nil {
			return domain.LogEntry{}, nil, fmt.Errorf("reading file %q: %w", names[i], err)
		}

		digest, size, err := s.blobs.Put(ctx, content)
		if err != nil {
			return domain.LogEntry{}, nil, fmt.Errorf("storing file %q: %w", names[i], err)
		}

		files = append(files, domain.LogFile{
			Name: names[i], ContentText: u.ContentText, TypeID: u.TypeID,
			MediaType: mediaType, Size: size, Digest: digest,
		})
	}

	e, files, err := s.repo.CreateEntry(ctx, e, files, openAndAccessible(ctx))
	if err != nil {
		return domain.LogEntry{}, nil, fmt.Errorf("creating log entry: %w", err)
	}

	return e, files, nil
}

// GetEntry returns the active log entry with the UUID id.
func (s *LogbookService) GetEntry(ctx context.Context, id string) (domain.LogEntry, error) {
	if err := requireID(id); err != nil {
		return domain.LogEntry{}, err
	}

	e, err := s.repo.GetEntry(ctx, id)
	if err != nil {
		return domain.LogEntry{}, fmt.Errorf("loading log entry %q: %w", id, err)
	}

	if err := loadAccessibleMission(ctx, s.missions, e.MissionID); err != nil {
		return domain.LogEntry{}, err
	}

	return e, nil
}

// ListEntries returns a page of a mission's log entries, newest first, and the
// cursor of the next page (empty on the last one).
func (s *LogbookService) ListEntries(ctx context.Context, f domain.LogFilter) ([]domain.LogEntry, string, error) {
	f, want, err := normalizeLogFilter(f)
	if err != nil {
		return nil, "", err
	}

	if f.EntryID != "" {
		return nil, "", fmt.Errorf("%w: entry filters files only", ErrInvalidFilter)
	}

	if err := loadAccessibleMission(ctx, s.missions, f.MissionID); err != nil {
		return nil, "", err
	}

	entries, err := s.repo.ListEntries(ctx, f)
	if err != nil {
		return nil, "", fmt.Errorf("listing log entries: %w", err)
	}

	entries, next := pageOf(entries, want, func(e domain.LogEntry) string { return e.ID })

	return entries, next, nil
}

// RevokeEntry revokes the log entry with the UUID id and all its files.
func (s *LogbookService) RevokeEntry(ctx context.Context, id, reason string) (domain.LogEntry, error) {
	r, err := revocation(ctx, id, reason)
	if err != nil {
		return domain.LogEntry{}, err
	}

	e, err := s.repo.RevokeEntry(ctx, id, r, openAndWritable(ctx, domain.PermissionMissionsManage))
	if err != nil {
		return domain.LogEntry{}, fmt.Errorf("revoking log entry %q: %w", id, err)
	}

	return e, nil
}

// GetFile returns the active log file with the UUID id.
func (s *LogbookService) GetFile(ctx context.Context, id string) (domain.LogFile, error) {
	if err := requireID(id); err != nil {
		return domain.LogFile{}, err
	}

	f, err := s.repo.GetFile(ctx, id)
	if err != nil {
		return domain.LogFile{}, fmt.Errorf("loading log file %q: %w", id, err)
	}

	if err := loadAccessibleMission(ctx, s.missions, f.MissionID); err != nil {
		return domain.LogFile{}, err
	}

	return f, nil
}

// OpenFile returns the active log file with the UUID id and its content. The
// caller must close the content.
func (s *LogbookService) OpenFile(ctx context.Context, id string) (domain.LogFile, io.ReadSeekCloser, error) {
	f, err := s.GetFile(ctx, id)
	if err != nil {
		return domain.LogFile{}, nil, err
	}

	content, err := s.blobs.Open(ctx, f.Digest)
	if err != nil {
		return domain.LogFile{}, nil, fmt.Errorf("opening content of log file %q: %w", id, err)
	}

	return f, content, nil
}

// ListFiles returns a page of a mission's log files (optionally of one entry),
// newest first, and the cursor of the next page (empty on the last one).
func (s *LogbookService) ListFiles(ctx context.Context, f domain.LogFilter) ([]domain.LogFile, string, error) {
	f, want, err := normalizeLogFilter(f)
	if err != nil {
		return nil, "", err
	}

	if f.EntryID != "" && !validID(f.EntryID) {
		return nil, "", fmt.Errorf("%w: entry is not a UUID", ErrInvalidFilter)
	}

	if err := loadAccessibleMission(ctx, s.missions, f.MissionID); err != nil {
		return nil, "", err
	}

	files, err := s.repo.ListFiles(ctx, f)
	if err != nil {
		return nil, "", fmt.Errorf("listing log files: %w", err)
	}

	files, next := pageOf(files, want, func(f domain.LogFile) string { return f.ID })

	return files, next, nil
}

// RevokeFile revokes the log file with the UUID id.
func (s *LogbookService) RevokeFile(ctx context.Context, id, reason string) (domain.LogFile, error) {
	r, err := revocation(ctx, id, reason)
	if err != nil {
		return domain.LogFile{}, err
	}

	f, err := s.repo.RevokeFile(ctx, id, r, openAndWritable(ctx, domain.PermissionMissionsManage))
	if err != nil {
		return domain.LogFile{}, fmt.Errorf("revoking log file %q: %w", id, err)
	}

	return f, nil
}

// PinFile pins the log file with the UUID id to its mission for every user.
func (s *LogbookService) PinFile(ctx context.Context, id string) (domain.LogFile, error) {
	if err := requireID(id); err != nil {
		return domain.LogFile{}, err
	}

	actor, err := actorOf(ctx)
	if err != nil {
		return domain.LogFile{}, err
	}

	return s.setPin(ctx, id, actor)
}

// UnpinFile unpins the log file with the UUID id from its mission.
func (s *LogbookService) UnpinFile(ctx context.Context, id string) (domain.LogFile, error) {
	if err := requireID(id); err != nil {
		return domain.LogFile{}, err
	}

	return s.setPin(ctx, id, "")
}

// setPin records the log file id as pinned by the user by, or unpinned for
// an empty by.
func (s *LogbookService) setPin(ctx context.Context, id, by string) (domain.LogFile, error) {
	f, err := s.repo.PinFile(ctx, id, by, openAndAccessible(ctx))
	if err != nil {
		return domain.LogFile{}, fmt.Errorf("pinning log file %q: %w", id, err)
	}

	return f, nil
}

func validateLogEntry(e domain.LogEntry) error {
	if err := checkRequiredRef("mission", e.MissionID); err != nil {
		return err
	}

	if err := checkRef("type_id", e.TypeID); err != nil {
		return err
	}

	return checkNotBlank("text", e.Text)
}

func normalizeLogFilter(f domain.LogFilter) (domain.LogFilter, int, error) {
	page, want, err := normalizePage(f.Page)
	if err != nil {
		return f, 0, err
	}

	f.Page = page
	if f.MissionID == "" {
		return f, 0, fmt.Errorf("%w: mission is required", ErrInvalidFilter)
	}

	if !validID(f.MissionID) {
		return f, 0, fmt.Errorf("%w: mission is not a UUID", ErrInvalidFilter)
	}

	return f, want, nil
}

func revocation(ctx context.Context, id, reason string) (domain.Revocation, error) {
	if err := requireID(id); err != nil {
		return domain.Revocation{}, err
	}

	if err := checkNotBlank("reason", reason); err != nil {
		return domain.Revocation{}, err
	}

	actor, err := actorOf(ctx)
	if err != nil {
		return domain.Revocation{}, err
	}

	return domain.Revocation{Reason: reason, By: actor}, nil
}

// baseName returns the last element of a (slash or backslash separated) client
// file name, or "" if there is none.
func baseName(name string) string {
	name = path.Base(strings.ReplaceAll(name, `\`, "/"))
	if name == "." || name == "/" || name == ".." {
		return ""
	}

	return name
}

// detectMediaType returns declared, or the type sniffed from the start of r
// if declared is empty, together with a reader of the full content.
func detectMediaType(r io.Reader, declared string) (io.Reader, string, error) {
	if declared != "" {
		return r, declared, nil
	}

	br := bufio.NewReaderSize(r, 512)

	head, err := br.Peek(512)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, bufio.ErrBufferFull) {
		return nil, "", fmt.Errorf("sniffing media type: %w", err)
	}

	return br, http.DetectContentType(head), nil
}
