package handler

import (
	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/slicesx"
)

// EmbedsJSON is what an export template attaches to the PDFs of its reports.
type EmbedsJSON struct {
	Logbook bool `json:"logbook"`
	Tasks   bool `json:"tasks"`
	Files   bool `json:"files"`
	// FileTypes (file type IDs) and MediaTypes (patterns such as image/*)
	// narrow the files; empty takes all of them.
	FileTypes    []string `json:"file_types"`
	MediaTypes   []string `json:"media_types"`
	RevokedFiles bool     `json:"revoked_files"`
}

// SignatureFieldJSON is a signature field of an export template.
type SignatureFieldJSON struct {
	Name     string  `json:"name"`
	Label    string  `json:"label"`
	UserID   *string `json:"user_id"`
	Required bool    `json:"required"`
}

// ReportSignatureFieldResponse is a signature field of a report's PDF and
// whether its signed PDF fills it.
type ReportSignatureFieldResponse struct {
	SignatureFieldJSON
	Signed     bool    `json:"signed"`
	SignerName string  `json:"signer_name"`
	SignedAt   *string `json:"signed_at"`
}

// EmbeddedFileResponse is a file the PDF of a report attaches.
type EmbeddedFileResponse struct {
	Name      string `json:"name"`
	MediaType string `json:"media_type"`
	Size      int64  `json:"size"`
}

func (e EmbedsJSON) domain() domain.ReportEmbeds {
	return domain.ReportEmbeds{
		Logbook: e.Logbook, Tasks: e.Tasks, Files: e.Files,
		FileTypes: e.FileTypes, MediaTypes: e.MediaTypes, RevokedFiles: e.RevokedFiles,
	}
}

func toEmbedsJSON(e domain.ReportEmbeds) EmbedsJSON {
	return EmbedsJSON{
		Logbook: e.Logbook, Tasks: e.Tasks, Files: e.Files,
		FileTypes: slicesx.NonNil(e.FileTypes), MediaTypes: slicesx.NonNil(e.MediaTypes), RevokedFiles: e.RevokedFiles,
	}
}

func signatureFieldsDomain(in []SignatureFieldJSON) []domain.SignatureField {
	out := make([]domain.SignatureField, len(in))
	for i, f := range in {
		out[i] = domain.SignatureField{Name: f.Name, Label: f.Label, UserID: deref(f.UserID), Required: f.Required}
	}

	return out
}

func toSignatureFieldJSON(f domain.SignatureField) SignatureFieldJSON {
	return SignatureFieldJSON{Name: f.Name, Label: f.Label, UserID: optionalID(f.UserID), Required: f.Required}
}

func toSignatureFieldsJSON(in []domain.SignatureField) []SignatureFieldJSON {
	out := make([]SignatureFieldJSON, len(in))
	for i, f := range in {
		out[i] = toSignatureFieldJSON(f)
	}

	return out
}

func toReportSignatureFields(in []domain.ReportSignatureField) []ReportSignatureFieldResponse {
	out := make([]ReportSignatureFieldResponse, len(in))
	for i, f := range in {
		out[i] = ReportSignatureFieldResponse{
			SignatureFieldJSON: toSignatureFieldJSON(f.SignatureField), Signed: f.Signed, SignerName: f.SignerName,
		}
		if f.SignedAt != nil {
			at := formatTime(*f.SignedAt)
			out[i].SignedAt = &at
		}
	}

	return out
}

func toEmbeddedFiles(in []domain.EmbeddedFile) []EmbeddedFileResponse {
	out := make([]EmbeddedFileResponse, len(in))
	for i, f := range in {
		out[i] = EmbeddedFileResponse{Name: f.Name, MediaType: f.MediaType, Size: f.Size}
	}

	return out
}
