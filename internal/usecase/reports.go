package usecase

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"nilswitt.dev/tmd-api/internal/domain"
)

// Signed report limits.
const (
	maxSignerName  = 255
	maxReportNote  = 4000
	maxSignatures  = 32
	signedAtLeeway = time.Minute
	maxShareUsers  = 64
	maxShareGroups = 32
)

// ErrNotPDF is returned for an uploaded signed report that is not a PDF
// document.
var ErrNotPDF = errors.New("signed report must be a PDF document")

// pdfMagic starts every PDF document.
var pdfMagic = []byte("%PDF-")

// ReportService makes mission reports, stores their PDFs and records their
// signed PDFs once.
type ReportService struct {
	repo     ReportRepository
	blobs    BlobStore
	exporter *MissionExportService
	users    UserRepository
	missions MissionRepository
	now      func() time.Time
}

// NewReportService creates a ReportService keeping the PDFs in blobs.
func NewReportService(repo ReportRepository, blobs BlobStore, exporter *MissionExportService,
	users UserRepository, missions MissionRepository,
) *ReportService {
	return &ReportService{repo: repo, blobs: blobs, exporter: exporter, users: users, missions: missions, now: time.Now}
}

// SignedReport is the upload signing a report.
type SignedReport struct {
	// Content is the signed PDF; it is read twice: for its signature fields,
	// then to store it.
	Content    io.ReadSeeker
	Signatures []domain.Signature
	Note       string
}

// ReportShares are the users (users.id) and groups (group names) a report is
// shared with.
type ReportShares struct {
	Users  []string
	Groups []string
}

// Viewer returns the report viewer of the caller of ctx: their username,
// their users.id if they have a synced user, their groups and whether they
// are an admin.
func (s *ReportService) Viewer(ctx context.Context) (domain.ReportViewer, error) {
	username, _ := domain.ActorFrom(ctx)
	caller := domain.CallerFrom(ctx)

	v := domain.ReportViewer{Username: username, Groups: caller.Groups, IsAdmin: caller.Admin}
	if username == "" {
		return v, nil
	}

	u, err := s.users.GetByUsername(ctx, username)
	switch {
	case errors.Is(err, domain.ErrUserNotFound):
	case err != nil:
		return v, fmt.Errorf("loading user %q: %w", username, err)
	default:
		v.UserID = u.ID
	}

	return v, nil
}

// List returns a page of the reports f selects that f.Viewer may see, newest
// first, and the cursor of the next page (empty on the last one).
func (s *ReportService) List(ctx context.Context, f domain.ReportFilter) ([]domain.Report, string, error) {
	page, want, err := normalizePage(f.Page)
	if err != nil {
		return nil, "", err
	}

	f.Page = page
	if f.MissionID != "" && !validID(f.MissionID) {
		return nil, "", fmt.Errorf("%w: mission is not a UUID", ErrInvalidFilter)
	}

	if err := requirePermission(ctx, domain.PermissionMissionsView); err != nil {
		return nil, "", err
	}

	if !f.Viewer.IsAdmin && f.Viewer.Username == "" && len(f.Viewer.Groups) == 0 {
		return []domain.Report{}, "", nil
	}

	list, err := s.repo.List(ctx, f)
	if err != nil {
		return nil, "", fmt.Errorf("listing reports: %w", err)
	}

	list, next := pageOf(list, want, func(r domain.Report) string { return r.ID })
	// Filtered after paging, so the cursor stays valid; a page may be short.
	out, err := s.withReadableMission(ctx, list)
	if err != nil {
		return nil, "", err
	}

	return out, next, nil
}

// withReadableMission keeps the reports of list whose mission the caller may
// read, in place.
func (s *ReportService) withReadableMission(ctx context.Context, list []domain.Report) ([]domain.Report, error) {
	readable := map[string]bool{}

	out := list[:0]
	for _, r := range list {
		ok, seen := readable[r.MissionID]
		if !seen {
			_, err := loadReadableMission(ctx, s.missions, r.MissionID)
			switch {
			case err == nil:
				ok = true
			case errors.Is(err, domain.ErrNotFound), errors.Is(err, domain.ErrForbidden):
			default:
				return nil, err
			}

			readable[r.MissionID] = ok
		}

		if ok {
			out = append(out, r)
		}
	}

	return out, nil
}

// Get returns the report with the UUID id; domain.ErrNotFound unless v may see
// it.
func (s *ReportService) Get(ctx context.Context, id string, v domain.ReportViewer) (domain.Report, error) {
	if err := requireID(id); err != nil {
		return domain.Report{}, err
	}

	r, err := s.repo.Get(ctx, id)
	if err != nil {
		return domain.Report{}, fmt.Errorf("loading report %q: %w", id, err)
	}

	if !v.CanSee(r) {
		return domain.Report{}, fmt.Errorf("%w: report %q", domain.ErrNotFound, id)
	}

	if _, err := loadReadableMission(ctx, s.missions, r.MissionID); err != nil {
		return domain.Report{}, err
	}

	return r, nil
}

// Create makes a report of the done or closed mission missionID with the
// export template templateID for the actor of ctx. A mission in another status
// fails with domain.ErrConflict; otherwise errors are those of
// MissionExportService.Export.
func (s *ReportService) Create(ctx context.Context, missionID, templateID string) (domain.Report, error) {
	if _, err := actorOf(ctx); err != nil {
		return domain.Report{}, err
	}

	if err := requireID(missionID); err != nil {
		return domain.Report{}, fmt.Errorf("%w: mission %q does not exist", domain.ErrInvalidReference, missionID)
	}

	m, err := s.missions.Get(ctx, missionID)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Report{}, fmt.Errorf("%w: mission %q does not exist", domain.ErrInvalidReference, missionID)
	}

	if err != nil {
		return domain.Report{}, fmt.Errorf("loading mission %q: %w", missionID, err)
	}

	if err := requireMissionAccess(ctx, m); err != nil {
		return domain.Report{}, err
	}

	if err := requirePermission(ctx, domain.PermissionMissionsEdit); err != nil {
		return domain.Report{}, err
	}

	if !domain.MissionFinished(m) {
		return domain.Report{}, fmt.Errorf("%w: reports are made only of done or closed missions", domain.ErrConflict)
	}

	pdf, report, err := s.exporter.ExportReport(ctx, missionID, templateID)
	if err != nil {
		return domain.Report{}, err
	}

	data, err := json.Marshal(report.DataContext())
	if err != nil {
		return domain.Report{}, fmt.Errorf("encoding report data: %w", err)
	}

	digest, size, err := s.blobs.Put(ctx, bytes.NewReader(pdf.Content))
	if err != nil {
		return domain.Report{}, fmt.Errorf("storing report PDF: %w", err)
	}

	fields := make([]domain.ReportSignatureField, len(pdf.SignatureFields))
	for i, f := range pdf.SignatureFields {
		fields[i] = domain.ReportSignatureField{SignatureField: f}
	}

	r, err := s.repo.Create(ctx, domain.Report{
		MissionID: missionID, TemplateID: templateID, PDFDigest: digest, PDFSize: size, Data: data,
		Embedded: pdf.Embedded, SignatureFields: fields,
	})
	if err != nil {
		return domain.Report{}, fmt.Errorf("creating report: %w", err)
	}

	return r, nil
}

// Sign records the signed PDF of the report with the UUID id, uploaded by v.
// A viewer who may not see the report gets domain.ErrNotFound. Only the
// report's creator or an admin may sign it (domain.ErrForbidden), and only
// once (domain.ErrConflict). The content must be a PDF (ErrNotPDF), and every
// signing user must be a known, enabled user (domain.ErrInvalidReference).
//
// A report with signature fields has the state of each read from the PDF:
// every required field must carry a signature (domain.ErrInvalid). The
// signatures are not verified cryptographically. Without signatures in up,
// they are taken from the signed fields.
func (s *ReportService) Sign(ctx context.Context, id string, up SignedReport, v domain.ReportViewer) (domain.Report, error) {
	r, err := s.Get(ctx, id, v)
	if err != nil {
		return domain.Report{}, err
	}

	if err := requirePermission(ctx, domain.PermissionMissionsEdit); err != nil {
		return domain.Report{}, err
	}

	if !v.IsAdmin && r.CreatedBy != v.Username {
		return domain.Report{}, fmt.Errorf("%w: only the report's creator or an admin may upload the signed report", domain.ErrForbidden)
	}

	if r.Signed != nil {
		return domain.Report{}, fmt.Errorf("%w: report is already signed", domain.ErrConflict)
	}

	fields, err := s.signedFields(r, up.Content)
	if err != nil {
		return domain.Report{}, err
	}

	if len(up.Signatures) == 0 {
		up.Signatures = s.fieldSignatures(r, fields)
	}

	sigs, note, err := s.validateSigning(ctx, r, up)
	if err != nil {
		return domain.Report{}, err
	}

	// Validated before the content is stored, so a rejected upload stores
	// nothing.
	digest, size, err := s.storePDF(ctx, up.Content)
	if err != nil {
		return domain.Report{}, err
	}

	signing := domain.ReportSigning{
		Digest: digest, Size: size, Signatures: sigs, Fields: fields, Note: note, UploadedBy: v.Username,
	}

	r, err = s.repo.Sign(ctx, id, signing, func(r domain.Report) error {
		if r.Signed != nil {
			return fmt.Errorf("%w: report is already signed", domain.ErrConflict)
		}

		return nil
	})
	if err != nil {
		return domain.Report{}, fmt.Errorf("signing report %q: %w", id, err)
	}

	return r, nil
}

// Share replaces the users and groups the report with the UUID id is shared
// with. A viewer who may not see the report gets domain.ErrNotFound; only its
// creator or an admin may share it (domain.ErrForbidden). Every user added
// must be a known, enabled user (domain.ErrInvalidReference); users shared
// with already are kept even if disabled since.
func (s *ReportService) Share(ctx context.Context, id string, sh ReportShares, v domain.ReportViewer) (domain.Report, error) {
	r, err := s.Get(ctx, id, v)
	if err != nil {
		return domain.Report{}, err
	}

	if err := requirePermission(ctx, domain.PermissionMissionsEdit); err != nil {
		return domain.Report{}, err
	}

	if !v.CanShare(r) {
		return domain.Report{}, fmt.Errorf("%w: only the report's creator or an admin may share it", domain.ErrForbidden)
	}

	users, err := s.validateShareUsers(ctx, r, sh.Users)
	if err != nil {
		return domain.Report{}, err
	}

	groups, err := validateShareGroups(sh.Groups)
	if err != nil {
		return domain.Report{}, err
	}

	r, err = s.repo.Share(ctx, id, users, groups)
	if err != nil {
		return domain.Report{}, fmt.Errorf("sharing report %q: %w", id, err)
	}

	return r, nil
}

// validateShareUsers returns the user IDs of ids, sorted and deduplicated, or
// the problem with them.
func (s *ReportService) validateShareUsers(ctx context.Context, r domain.Report, ids []string) ([]string, error) {
	users := make([]string, 0, len(ids))
	for _, id := range ids {
		users = append(users, strings.ToLower(strings.TrimSpace(id)))
	}

	slices.Sort(users)

	users = slices.Compact(users)
	if len(users) > maxShareUsers {
		return nil, fmt.Errorf("%w: users has more than %d entries", domain.ErrInvalid, maxShareUsers)
	}

	for _, id := range users {
		if slices.Contains(r.SharedUsers, id) {
			continue
		}

		if err := s.checkSigner(ctx, id); err != nil {
			return nil, err
		}
	}

	return users, nil
}

// validateShareGroups returns the group names of groups, trimmed, sorted and
// deduplicated, or the problem with them.
func validateShareGroups(groups []string) ([]string, error) {
	groups = normalizeGroups(groups)
	if len(groups) > maxShareGroups {
		return nil, fmt.Errorf("%w: groups has more than %d entries", domain.ErrInvalid, maxShareGroups)
	}

	for _, g := range groups {
		if err := checkNotBlank("group name", g); err != nil {
			return nil, err
		}

		if err := checkMaxLen("group name", g, maxGroupName); err != nil {
			return nil, err
		}
	}

	return groups, nil
}

// validateSigning returns the signatures (names trimmed, times in UTC to the
// millisecond) and note of up, or the problem with them.
func (s *ReportService) validateSigning(ctx context.Context, r domain.Report, up SignedReport) ([]domain.Signature, string, error) {
	switch {
	case len(up.Signatures) == 0:
		return nil, "", fmt.Errorf("%w: a signed report needs at least one signature", domain.ErrInvalid)
	case len(up.Signatures) > maxSignatures:
		return nil, "", fmt.Errorf("%w: at most %d signatures", domain.ErrInvalid, maxSignatures)
	}

	note := strings.TrimSpace(up.Note)
	if utf8.RuneCountInString(note) > maxReportNote {
		return nil, "", fmt.Errorf("%w: note is longer than %d characters", domain.ErrInvalid, maxReportNote)
	}

	now := s.now()

	sigs := make([]domain.Signature, len(up.Signatures))
	for i, sig := range up.Signatures {
		sig.Name = strings.TrimSpace(sig.Name)
		if (sig.UserID == "") == (sig.Name == "") || utf8.RuneCountInString(sig.Name) > maxSignerName {
			return nil, "", fmt.Errorf("%w: signature %d names either a user or an external signer", domain.ErrInvalid, i+1)
		}
		// A little leeway for the client's clock.
		if sig.SignedAt.Before(r.CreatedAt.Truncate(time.Minute)) || sig.SignedAt.After(now.Add(signedAtLeeway)) {
			return nil, "", fmt.Errorf("%w: signature %d: signing time must be between the report's creation and now", domain.ErrInvalid, i+1)
		}

		if sig.UserID != "" {
			if err := s.checkSigner(ctx, sig.UserID); err != nil {
				return nil, "", fmt.Errorf("signature %d: %w", i+1, err)
			}
		}

		sig.SignedAt = sig.SignedAt.UTC().Truncate(time.Millisecond)
		sigs[i] = sig
	}

	return sigs, note, nil
}

// signedFields returns the states of r's signature fields in the PDF read
// from content, rewound afterwards; nil if r has none. A required field
// without a signature fails with domain.ErrInvalid.
func (s *ReportService) signedFields(r domain.Report, content io.ReadSeeker) (map[string]domain.SignatureFieldState, error) {
	if len(r.SignatureFields) == 0 {
		return nil, nil
	}

	if s.exporter == nil || s.exporter.forms == nil {
		return nil, errors.New("reading signature fields: no PDF form reader configured")
	}

	magic := make([]byte, len(pdfMagic))
	if _, err := io.ReadFull(content, magic); err != nil || !bytes.Equal(magic, pdfMagic) {
		return nil, ErrNotPDF
	}

	if _, err := content.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("rewinding signed report: %w", err)
	}

	found, err := s.exporter.forms.SignatureFields(content)
	if err != nil {
		return nil, fmt.Errorf("reading signature fields: %w", err)
	}

	if _, err := content.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("rewinding signed report: %w", err)
	}

	states := make(map[string]domain.SignatureFieldState, len(r.SignatureFields))

	for _, f := range r.SignatureFields {
		state := found[f.Name]
		state.SignerName = truncateRunes(state.SignerName, maxSignerName)

		if f.Required && !state.Signed {
			return nil, fmt.Errorf("%w: signature field %q (%s) is not signed", domain.ErrInvalid, f.Name, f.Label)
		}

		states[f.Name] = state
	}

	return states, nil
}

// fieldSignatures returns a signature for each signed field of r, in field
// order: by the field's user, else by the name the signature gives, else by
// the field's label. A signing time outside the report's lifetime is clamped
// into it, as it comes from the signer's clock; a field without one counts as
// signed at upload.
func (s *ReportService) fieldSignatures(r domain.Report, states map[string]domain.SignatureFieldState) []domain.Signature {
	var sigs []domain.Signature

	now := s.now()

	for _, f := range r.SignatureFields {
		state := states[f.Name]
		if !state.Signed {
			continue
		}

		sig := domain.Signature{UserID: f.UserID}
		if sig.UserID == "" {
			sig.Name = truncateRunes(cmp.Or(state.SignerName, f.Label), maxSignerName)
		}

		sig.SignedAt = now
		if state.SignedAt != nil {
			sig.SignedAt = *state.SignedAt
			if sig.SignedAt.Before(r.CreatedAt) {
				sig.SignedAt = r.CreatedAt
			}

			if sig.SignedAt.After(now) {
				sig.SignedAt = now
			}
		}

		sigs = append(sigs, sig)
	}

	return sigs
}

// truncateRunes returns s cut to at most n runes.
func truncateRunes(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i]
		}

		n--
	}

	return s
}

// checkSigner fails with domain.ErrInvalidReference unless id is a known,
// enabled user.
func (s *ReportService) checkSigner(ctx context.Context, id string) error {
	if !validID(id) {
		return fmt.Errorf("%w: user %q does not exist", domain.ErrInvalidReference, id)
	}

	u, err := s.users.GetByID(ctx, id)
	if errors.Is(err, domain.ErrUserNotFound) || (err == nil && u.Disabled) {
		return fmt.Errorf("%w: user %q does not exist", domain.ErrInvalidReference, id)
	}

	if err != nil {
		return fmt.Errorf("loading user %q: %w", id, err)
	}

	return nil
}

// storePDF stores the PDF document read from r and returns its digest and
// size.
func (s *ReportService) storePDF(ctx context.Context, r io.Reader) (string, int64, error) {
	content := bufio.NewReader(r)
	if magic, err := content.Peek(len(pdfMagic)); err != nil || !bytes.Equal(magic, pdfMagic) {
		return "", 0, ErrNotPDF
	}

	digest, size, err := s.blobs.Put(ctx, content)
	if err != nil {
		return "", 0, fmt.Errorf("storing signed report: %w", err)
	}

	return digest, size, nil
}

// OpenPDF returns the report with the UUID id and its generated PDF, which v
// must see. The caller closes the content.
func (s *ReportService) OpenPDF(ctx context.Context, id string, v domain.ReportViewer) (domain.Report, io.ReadSeekCloser, error) {
	r, err := s.Get(ctx, id, v)
	if err != nil {
		return domain.Report{}, nil, err
	}

	return s.openBlob(ctx, r, r.PDFDigest)
}

// OpenSignedPDF returns the report with the UUID id and its signed PDF, which
// v must see; an unsigned report has none (domain.ErrNotFound). The caller
// closes the content.
func (s *ReportService) OpenSignedPDF(ctx context.Context, id string, v domain.ReportViewer) (domain.Report, io.ReadSeekCloser, error) {
	r, err := s.Get(ctx, id, v)
	if err != nil {
		return domain.Report{}, nil, err
	}

	if r.Signed == nil {
		return domain.Report{}, nil, fmt.Errorf("%w: report %q is not signed", domain.ErrNotFound, id)
	}

	return s.openBlob(ctx, r, r.Signed.Digest)
}

func (s *ReportService) openBlob(ctx context.Context, r domain.Report, digest string) (domain.Report, io.ReadSeekCloser, error) {
	content, err := s.blobs.Open(ctx, digest)
	if err != nil {
		return domain.Report{}, nil, fmt.Errorf("opening PDF of report %q: %w", r.ID, err)
	}

	return r, content, nil
}
