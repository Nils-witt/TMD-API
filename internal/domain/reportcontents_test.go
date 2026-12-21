package domain_test

import (
	"errors"
	"strings"
	"testing"

	"nilswitt.dev/tmd-api/internal/domain"
)

func TestReportEmbeds_Selects(t *testing.T) {
	t.Parallel()

	photo := domain.LogFile{TypeID: "t-photo", MediaType: "image/JPEG; q=1"}
	revoked := domain.LogFile{TypeID: "t-photo", MediaType: "image/png", Revoked: &domain.Revocation{}}
	pdf := domain.LogFile{TypeID: "t-doc", MediaType: "application/pdf"}

	tests := []struct {
		name   string
		embeds domain.ReportEmbeds
		file   domain.LogFile
		want   bool
	}{
		{"files off", domain.ReportEmbeds{Logbook: true}, photo, false},
		{"every file", domain.ReportEmbeds{Files: true}, pdf, true},
		{"revoked left out", domain.ReportEmbeds{Files: true}, revoked, false},
		{"revoked wanted", domain.ReportEmbeds{Files: true, RevokedFiles: true}, revoked, true},
		{"file type matches", domain.ReportEmbeds{Files: true, FileTypes: []string{"t-doc"}}, pdf, true},
		{"file type differs", domain.ReportEmbeds{Files: true, FileTypes: []string{"t-doc"}}, photo, false},
		{"subtype wildcard, parameters ignored", domain.ReportEmbeds{Files: true, MediaTypes: []string{"image/*"}}, photo, true},
		{"wildcard of another type", domain.ReportEmbeds{Files: true, MediaTypes: []string{"image/*"}}, pdf, false},
		{"exact media type", domain.ReportEmbeds{Files: true, MediaTypes: []string{"application/pdf"}}, pdf, true},
		{"both filters", domain.ReportEmbeds{Files: true, FileTypes: []string{"t-photo"}, MediaTypes: []string{"application/pdf"}}, photo, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := tt.embeds.Selects(tt.file); got != tt.want {
				t.Errorf("Selects = %t, want %t", got, tt.want)
			}
		})
	}
}

func TestEmbedFileName(t *testing.T) {
	t.Parallel()

	taken := map[string]bool{domain.EmbedLogbookName: true}

	for _, tt := range []struct {
		entry      int
		name, want string
	}{
		{1, "Foto 1.jpg", "001-Foto_1.jpg"},
		{1, "Foto 1.jpg", "001-Foto_1-2.jpg"},
		{12, "../../etc/hosts", "012-_.._etc_hosts"},
		{3, "...", "003-file"},
		{4, "Übergabe.pdf", "004-Übergabe.pdf"},
	} {
		if got := domain.EmbedFileName(tt.entry, tt.name, taken); got != tt.want {
			t.Errorf("EmbedFileName(%d, %q) = %q, want %q", tt.entry, tt.name, got, tt.want)
		}
	}

	long := domain.EmbedFileName(5, strings.Repeat("a", 300)+".pdf", taken)
	if n := len([]rune(long)); n > 130 || !strings.HasSuffix(long, ".pdf") {
		t.Errorf("long name = %q (%d runes), want it cut, keeping .pdf", long, n)
	}
}

func TestReportEmbeds_Validate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		embeds domain.ReportEmbeds
		ok     bool
	}{
		{"empty", domain.ReportEmbeds{}, true},
		{"patterns", domain.ReportEmbeds{Files: true, MediaTypes: []string{"image/*", "application/vnd.oasis.opendocument.text"}}, true},
		{"uppercase", domain.ReportEmbeds{MediaTypes: []string{"Image/PNG"}}, false},
		{"type wildcard", domain.ReportEmbeds{MediaTypes: []string{"*/*"}}, false},
		{"no subtype", domain.ReportEmbeds{MediaTypes: []string{"image"}}, false},
		{"too many file types", domain.ReportEmbeds{FileTypes: make([]string, 101)}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := tt.embeds.Validate()
			if tt.ok != (err == nil) || (err != nil && !errors.Is(err, domain.ErrInvalid)) {
				t.Errorf("Validate = %v, want ok=%t", err, tt.ok)
			}
		})
	}
}

func TestValidateSignatureFields(t *testing.T) {
	t.Parallel()

	field := func(name, label string) domain.SignatureField { return domain.SignatureField{Name: name, Label: label} }

	tests := []struct {
		name   string
		fields []domain.SignatureField
		ok     bool
	}{
		{"none", nil, true},
		{"two", []domain.SignatureField{field("lead", "Einsatzleitung"), field("doctor_2", "Notärztin")}, true},
		{"name with space", []domain.SignatureField{field("lead x", "L")}, false},
		{"name with dot", []domain.SignatureField{field("a.b", "L")}, false},
		{"name too long", []domain.SignatureField{field(strings.Repeat("a", 65), "L")}, false},
		{"duplicate", []domain.SignatureField{field("lead", "A"), field("lead", "B")}, false},
		{"blank label", []domain.SignatureField{field("lead", "  ")}, false},
		{"label too long", []domain.SignatureField{field("lead", strings.Repeat("ä", 201))}, false},
		{"too many", make([]domain.SignatureField, 21), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := domain.ValidateSignatureFields(tt.fields)
			if tt.ok != (err == nil) || (err != nil && !errors.Is(err, domain.ErrInvalid)) {
				t.Errorf("ValidateSignatureFields = %v, want ok=%t", err, tt.ok)
			}
		})
	}
}
