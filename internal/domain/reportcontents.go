package domain

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// ReportEmbeds are what an export template attaches to the PDF of a report
// besides the page it renders: the report's source data, which a reader
// extracts from the PDF.
type ReportEmbeds struct {
	// Logbook attaches logbook.json: the mission, its entries and the
	// metadata of their files, as the template variables show them.
	Logbook bool
	// Tasks attaches tasks.json: the mission's tasks that are not archived.
	Tasks bool
	// Files attaches the logbook's files that FileTypes, MediaTypes and
	// RevokedFiles select.
	Files bool
	// FileTypes are the file type IDs of the files attached; empty attaches
	// every type.
	FileTypes []string
	// MediaTypes are the media types of the files attached, each a type
	// ("application/pdf") or a type's every subtype ("image/*"); empty
	// attaches every media type.
	MediaTypes []string
	// RevokedFiles attaches revoked files too.
	RevokedFiles bool
}

// Names of the embedded JSON documents.
const (
	EmbedLogbookName = "logbook.json"
	EmbedTasksName   = "tasks.json"
)

// mediaTypePattern is a media type or a type with every subtype.
var mediaTypePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9!#$&^_.+-]*/(\*|[a-z0-9][a-z0-9!#$&^_.+-]*)$`)

// ValidMediaTypePattern reports whether p is a lowercase media type
// ("application/pdf") or a type's every subtype ("image/*").
func ValidMediaTypePattern(p string) bool {
	return len(p) <= 255 && mediaTypePattern.MatchString(p)
}

// Selects reports whether e attaches the file f.
func (e ReportEmbeds) Selects(f LogFile) bool {
	if !e.Files || (f.Revoked != nil && !e.RevokedFiles) {
		return false
	}

	if len(e.FileTypes) > 0 && !slices.Contains(e.FileTypes, f.TypeID) {
		return false
	}

	if len(e.MediaTypes) == 0 {
		return true
	}

	mediaType := strings.ToLower(f.MediaType)
	if i := strings.IndexByte(mediaType, ';'); i >= 0 {
		mediaType = strings.TrimSpace(mediaType[:i])
	}

	return slices.ContainsFunc(e.MediaTypes, func(p string) bool {
		if prefix, ok := strings.CutSuffix(p, "/*"); ok {
			return strings.HasPrefix(mediaType, prefix+"/")
		}

		return mediaType == p
	})
}

// EmbeddedFile is a file attached to the PDF of a report.
type EmbeddedFile struct {
	// Name is the attachment's file name in the PDF.
	Name      string
	MediaType string
	Size      int64
	// Digest is the lowercase hex SHA-256 of the content.
	Digest string
}

// maxEmbedNameRunes bounds the length of an attachment's name.
const maxEmbedNameRunes = 120

// EmbedFileName returns the name the file name of the log file numbered
// entryNumber in its logbook is attached under: the entry's number, then the
// name with every character but letters, digits, '.', '-' and '_' replaced,
// so it is a plain file name. taken holds the names given so far; a name in
// it gains a counter before its extension. The name is added to taken.
func EmbedFileName(entryNumber int, name string, taken map[string]bool) string {
	clean := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '-' || r == '_' {
			return r
		}

		return '_'
	}, name)
	clean = strings.TrimLeft(clean, ".")

	if runes := []rune(clean); len(runes) > maxEmbedNameRunes {
		ext := path.Ext(clean)
		if len([]rune(ext)) > maxEmbedNameRunes/4 {
			ext = ""
		}

		clean = string(runes[:maxEmbedNameRunes-len([]rune(ext))]) + ext
	}

	if clean == "" {
		clean = "file"
	}

	base := fmt.Sprintf("%03d-%s", entryNumber, clean)

	out := base
	for i := 2; taken[out]; i++ {
		ext := path.Ext(base)
		out = fmt.Sprintf("%s-%d%s", strings.TrimSuffix(base, ext), i, ext)
	}

	taken[out] = true

	return out
}

// SignatureField is a field of an export template that the report's PDF
// carries as an empty digital signature field, signed in a PDF reader.
type SignatureField struct {
	// Name identifies the field in the template and the PDF (see
	// ValidSignatureFieldName).
	Name string
	// Label is shown in the field's box, e.g. "Mission lead".
	Label string
	// UserID is the user expected to sign (users.id), empty for anyone.
	UserID string
	// Required fields must be signed in the signed PDF uploaded.
	Required bool
}

// signatureFieldName is a name usable in a PDF field name and a URL path.
var signatureFieldName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ValidSignatureFieldName reports whether name is 1–64 ASCII letters, digits,
// '-' or '_'.
func ValidSignatureFieldName(name string) bool {
	return signatureFieldName.MatchString(name)
}

// ReportSignatureField is a signature field of a report, as the template
// defined it when the report was made, and its state in the signed PDF.
type ReportSignatureField struct {
	SignatureField
	// Signed is set when the signed PDF uploaded carries a signature in the
	// field.
	Signed bool
	// SignerName is the signer's name the signature records, if any.
	SignerName string
	// SignedAt is the signing time the signature records, nil if none.
	SignedAt *time.Time
}

// SignatureFieldState is a signature field as read from a PDF document.
type SignatureFieldState struct {
	Signed bool
	// SignerName is the signature's /Name entry, if any.
	SignerName string
	// SignedAt is the signature's /M entry, nil if none.
	SignedAt *time.Time
}

// signatureFieldURLPrefix starts the link a report page places a signature
// field with. The .invalid domain never resolves, so a page rendered without
// its fields replaced links nowhere.
const signatureFieldURLPrefix = "https://signature.tmd.invalid/"

// SignatureFieldURL returns the link that marks where the signature field
// name is placed on a report's page.
func SignatureFieldURL(name string) string {
	return signatureFieldURLPrefix + name
}

// Limits of an export template's embeds and signature fields.
const (
	maxEmbedMediaTypes     = 50
	maxEmbedFileTypes      = 100
	maxSignatureFields     = 20
	maxSignatureFieldLabel = 200
)

// Validate fails with an error wrapping ErrInvalid unless the media type
// patterns are valid and no list is longer than allowed. Whether the file
// types exist is left to the repository.
func (e ReportEmbeds) Validate() error {
	if len(e.FileTypes) > maxEmbedFileTypes {
		return fmt.Errorf("%w: embeds.file_types: at most %d", ErrInvalid, maxEmbedFileTypes)
	}

	if len(e.MediaTypes) > maxEmbedMediaTypes {
		return fmt.Errorf("%w: embeds.media_types: at most %d", ErrInvalid, maxEmbedMediaTypes)
	}

	for _, p := range e.MediaTypes {
		if !ValidMediaTypePattern(p) {
			return fmt.Errorf("%w: embeds.media_types: %q is not a lowercase media type or type/*", ErrInvalid, p)
		}
	}

	return nil
}

// ValidateSignatureFields fails with an error wrapping ErrInvalid unless every
// field has a valid name unique among fields and a label. Whether the users
// exist is left to the repository.
func ValidateSignatureFields(fields []SignatureField) error {
	if len(fields) > maxSignatureFields {
		return fmt.Errorf("%w: signature_fields: at most %d", ErrInvalid, maxSignatureFields)
	}

	seen := make(map[string]bool, len(fields))
	for _, f := range fields {
		switch {
		case !ValidSignatureFieldName(f.Name):
			return fmt.Errorf("%w: signature_fields: name %q must be 1–64 letters, digits, '-' or '_'", ErrInvalid, f.Name)
		case seen[f.Name]:
			return fmt.Errorf("%w: signature_fields: name %q is used twice", ErrInvalid, f.Name)
		case strings.TrimSpace(f.Label) == "":
			return fmt.Errorf("%w: signature_fields: %q needs a label", ErrInvalid, f.Name)
		case len([]rune(f.Label)) > maxSignatureFieldLabel:
			return fmt.Errorf("%w: signature_fields: the label of %q exceeds %d characters", ErrInvalid, f.Name, maxSignatureFieldLabel)
		}

		seen[f.Name] = true
	}

	return nil
}
