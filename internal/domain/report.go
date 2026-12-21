package domain

import (
	"encoding/json"
	"slices"
	"time"
)

// ExportTemplate is a template the admin group writes to export a mission as a
// printable report (see MissionReport). Its source is in the pongo2
// (Jinja-like) template language and renders the body of an HTML page.
type ExportTemplate struct {
	ID string
	// Name is how users pick the template; never blank.
	Name string
	// Source is the template source; it may be empty.
	Source string
	// Embeds are what the PDF attaches besides the rendered page.
	Embeds ReportEmbeds
	// SignatureFields are the digital signature fields of the PDF, in the
	// order they are listed.
	SignatureFields []SignatureField
	Meta
}

// Report is a mission report stored as made: the PDF an export template
// rendered of a done or closed mission and the data it was rendered from. It is
// signed once, by uploading the signed PDF with the signatures on it. Reports
// are never deleted. Meta.CreatedBy is the username of its creator.
type Report struct {
	ID         string
	MissionID  string
	TemplateID string
	// PDFDigest and PDFSize are the blob digest and size of the generated PDF.
	PDFDigest string
	PDFSize   int64
	// Data is the JSON of the template variables the PDF was rendered from,
	// without image content (see MissionReport.DataContext).
	Data json.RawMessage
	// Embedded are the files attached to the generated PDF.
	Embedded []EmbeddedFile
	// SignatureFields are the template's signature fields when the report
	// was made, and their state in the signed PDF.
	SignatureFields []ReportSignatureField
	// Signed is the signed report, nil until uploaded.
	Signed *ReportSigning
	// SharedUsers (users.id) and SharedGroups (group names as in
	// Principal.Groups) may read the report too.
	SharedUsers  []string
	SharedGroups []string
	Meta
}

// ReportSigning is the signed PDF of a report and its signatures.
type ReportSigning struct {
	// Digest and Size are the blob digest and size of the signed PDF.
	Digest     string
	Size       int64
	Signatures []Signature
	// Fields are the states of the report's signature fields in the signed
	// PDF, by field name; written to Report.SignatureFields when stored.
	Fields map[string]SignatureFieldState
	// Note is an optional comment on the upload.
	Note string
	// UploadedBy is the username of the uploader.
	UploadedBy string
	UploadedAt time.Time
}

// Signature is one signature on a signed report: a user (by users.id), or an
// external signer by name, and when they signed.
type Signature struct {
	// UserID is the signing user, empty for an external signer.
	UserID string
	// Name is the external signer's name, empty for a user.
	Name     string
	SignedAt time.Time
}

// MissionFinished reports whether reports may be made of m: it is done or
// closed.
func MissionFinished(m Mission) bool {
	return m.Status == MissionDone || m.Status == MissionClosed
}

// ReportViewer is the caller reading reports: the admin group sees every
// report, anyone else only those VisibleTo them.
type ReportViewer struct {
	// Username is the normalised username, empty if unknown.
	Username string
	// UserID is the caller's users.id, empty if they have no synced user.
	UserID string
	// Groups are the caller's group names, matched against
	// Report.SharedGroups.
	Groups  []string
	IsAdmin bool
}

// CanSee reports whether v may see r: an admin, its creator, a user signing
// it, or a user or member of a group it is shared with.
func (v ReportViewer) CanSee(r Report) bool {
	if v.IsAdmin {
		return true
	}

	if v.Username != "" && r.CreatedBy == v.Username {
		return true
	}

	if slices.ContainsFunc(v.Groups, func(g string) bool { return slices.Contains(r.SharedGroups, g) }) {
		return true
	}

	if v.UserID == "" {
		return false
	}

	if slices.Contains(r.SharedUsers, v.UserID) {
		return true
	}

	if r.Signed == nil {
		return false
	}

	for _, s := range r.Signed.Signatures {
		if s.UserID == v.UserID {
			return true
		}
	}

	return false
}

// CanShare reports whether v may change who r is shared with: its creator or
// an admin.
func (v ReportViewer) CanShare(r Report) bool {
	return v.IsAdmin || (v.Username != "" && r.CreatedBy == v.Username)
}

// ReportFilter selects reports; zero fields select all.
type ReportFilter struct {
	MissionID string
	// Signed selects the signed (true) or unsigned (false) reports.
	Signed *bool
	// Viewer limits the reports to those it may see (see ReportViewer.CanSee).
	Viewer ReportViewer
	Page
}
