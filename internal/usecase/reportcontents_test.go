package usecase

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"nilswitt.dev/tmd-api/internal/domain"
)

// Signature fields the tests share.
const (
	fieldLead   = "lead"
	fieldDoctor = "doctor"
)

func TestMissionExportService_reportAttachments(t *testing.T) {
	t.Parallel()

	report := domain.MissionReport{
		Mission: domain.Mission{ID: "m1"},
		Entries: []domain.LogEntry{{ID: "e1"}, {ID: "e2"}},
		Files: map[string][]domain.LogFile{
			"e1": {{Name: "photo.jpg", MediaType: "image/jpeg", Size: 10, Digest: "d1"}},
			"e2": {
				{Name: "photo.jpg", MediaType: "image/jpeg", Size: 20, Digest: "d2"},
				{Name: "note.pdf", MediaType: "application/pdf", Size: 30, Digest: "d3"},
			},
		},
		ExportedAt: time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC),
	}

	s := &MissionExportService{}

	atts, embedded, err := s.reportAttachments(report, domain.ReportEmbeds{
		Logbook: true, Files: true, MediaTypes: []string{"image/*"},
	})
	if err != nil {
		t.Fatal(err)
	}

	var names []string
	for _, f := range embedded {
		names = append(names, f.Name)
	}

	if got := strings.Join(names, ","); got != "logbook.json,001-photo.jpg,002-photo.jpg" {
		t.Fatalf("embedded = %s", got)
	}

	if len(atts) != len(embedded) || embedded[0].MediaType != "application/json" || embedded[0].Digest == "" {
		t.Fatalf("attachments = %d, logbook = %+v", len(atts), embedded[0])
	}

	r, err := atts[0].Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	var doc map[string]any
	if err := json.NewDecoder(r).Decode(&doc); err != nil {
		t.Fatalf("logbook.json: %v", err)
	}

	if _, ok := doc["entries"]; !ok {
		t.Errorf("logbook.json lacks entries: %v", doc)
	}
}

func TestMissionExportService_reportAttachments_TooLarge(t *testing.T) {
	t.Parallel()

	report := domain.MissionReport{
		Entries: []domain.LogEntry{{ID: "e1"}},
		Files:   map[string][]domain.LogFile{"e1": {{Name: "video.mp4", MediaType: "video/mp4", Size: maxEmbedBytes + 1}}},
	}

	_, _, err := (&MissionExportService{}).reportAttachments(report, domain.ReportEmbeds{Files: true})
	if !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("reportAttachments error = %v, want ErrInvalid", err)
	}
}

func TestSignaturePlacer(t *testing.T) {
	t.Parallel()

	fields := []domain.SignatureField{{Name: fieldLead, Label: "Einsatzleitung <EL>"}, {Name: fieldDoctor, Label: "Notärztin"}}

	p := &signaturePlacer{fields: fields, placed: map[string]bool{}}

	box, err := p.place(fieldLead)
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(box), `href="`+domain.SignatureFieldURL(fieldLead)+`"`) || !strings.Contains(string(box), "&lt;EL&gt;") {
		t.Errorf("box = %s, want a link to the field and an escaped label", box)
	}

	if _, err := p.place(fieldLead); err == nil {
		t.Error("placing a field twice succeeded")
	}

	if _, err := p.place("nobody"); err == nil {
		t.Error("placing an unknown field succeeded")
	}

	rest, err := p.unplaced()
	if err != nil || len(rest) != 1 || !strings.Contains(string(rest[0]), `data-field="doctor"`) {
		t.Errorf("unplaced = %v, %v", rest, err)
	}

	plain := &signaturePlacer{fields: fields, intermediate: true, placed: map[string]bool{}}
	if box, _ := plain.place(fieldLead); strings.Contains(string(box), "href") {
		t.Errorf("intermediate box = %s, want no link", box)
	}
}

func TestNormalizeEmbeds(t *testing.T) {
	t.Parallel()

	got := normalizeEmbeds(domain.ReportEmbeds{Files: true, MediaTypes: []string{" Image/* ", "image/*", "application/pdf"}})
	if strings.Join(got.MediaTypes, ",") != "application/pdf,image/*" {
		t.Errorf("media types = %v", got.MediaTypes)
	}

	off := normalizeEmbeds(domain.ReportEmbeds{Tasks: true, MediaTypes: []string{"image/*"}, RevokedFiles: true})
	if len(off.MediaTypes) != 0 || off.RevokedFiles || !off.Tasks {
		t.Errorf("without files = %+v, want only tasks", off)
	}
}

func TestValidateReportContents(t *testing.T) {
	t.Parallel()

	const user = "0193b3c4-5d6e-7f80-9a1b-2c3d4e5f6a7b"

	tests := []struct {
		name   string
		embeds domain.ReportEmbeds
		fields []domain.SignatureField
		want   error
	}{
		{"valid", domain.ReportEmbeds{Files: true, FileTypes: []string{user}}, []domain.SignatureField{{Name: "a", Label: "A", UserID: user}}, nil},
		{"file type not a uuid", domain.ReportEmbeds{Files: true, FileTypes: []string{"photo"}}, nil, domain.ErrInvalidReference},
		{"user not a uuid", domain.ReportEmbeds{}, []domain.SignatureField{{Name: "a", Label: "A", UserID: "bob"}}, domain.ErrInvalidReference},
		{"bad field", domain.ReportEmbeds{}, []domain.SignatureField{{Name: "a b", Label: "A"}}, domain.ErrInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := validateReportContents(tt.embeds, tt.fields)
			if (tt.want == nil) != (err == nil) || (tt.want != nil && !errors.Is(err, tt.want)) {
				t.Errorf("validateReportContents = %v, want %v", err, tt.want)
			}
		})
	}
}

// fakeForms is a PDFForms whose PDFs have the given signature fields.
type fakeForms struct {
	states map[string]domain.SignatureFieldState
	err    error
}

func (fakeForms) AddSignatureFields(pdf []byte, _ []domain.SignatureField) ([]byte, error) {
	return pdf, nil
}

func (f fakeForms) SignatureFields(r io.ReadSeeker) (map[string]domain.SignatureFieldState, error) {
	_, _ = io.Copy(io.Discard, r)
	return f.states, f.err
}

func TestReportService_signedFields(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 12, 21, 13, 30, 0, 0, time.UTC)
	report := domain.Report{SignatureFields: []domain.ReportSignatureField{
		{Name: fieldLead, Label: "EL", Required: true},
		{Name: fieldDoctor, Label: "NA"},
	}}
	signedLead := map[string]domain.SignatureFieldState{fieldLead: {Signed: true, SignerName: "Erika", SignedAt: &at}}

	tests := []struct {
		name    string
		content string
		forms   fakeForms
		want    error
	}{
		{"required signed", "%PDF-1.7", fakeForms{states: signedLead}, nil},
		{"required unsigned", "%PDF-1.7", fakeForms{states: map[string]domain.SignatureFieldState{fieldDoctor: {Signed: true}}}, domain.ErrInvalid},
		{"not a pdf", "GIF89a", fakeForms{states: signedLead}, ErrNotPDF},
		{"unreadable", "%PDF-1.7", fakeForms{err: domain.ErrInvalid}, domain.ErrInvalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			s := &ReportService{exporter: &MissionExportService{forms: tt.forms}, now: time.Now}
			content := strings.NewReader(tt.content)

			states, err := s.signedFields(report, content)
			if (tt.want == nil) != (err == nil) || (tt.want != nil && !errors.Is(err, tt.want)) {
				t.Fatalf("signedFields = %v, want %v", err, tt.want)
			}

			if err != nil {
				return
			}

			if pos, _ := content.Seek(0, io.SeekCurrent); pos != 0 {
				t.Errorf("content left at %d, want rewound", pos)
			}

			if !states[fieldLead].Signed || states[fieldDoctor].Signed {
				t.Errorf("states = %+v", states)
			}
		})
	}
}

func TestReportService_signedFields_NoFields(t *testing.T) {
	t.Parallel()

	states, err := (&ReportService{}).signedFields(domain.Report{}, strings.NewReader("anything"))
	if err != nil || states != nil {
		t.Errorf("signedFields = %v, %v, want nothing to read", states, err)
	}
}

func TestReportService_fieldSignatures(t *testing.T) {
	t.Parallel()

	created := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	now := created.Add(4 * time.Hour)
	before := created.Add(-time.Hour)
	within := created.Add(time.Hour)

	const user = "0193b3c4-5d6e-7f80-9a1b-2c3d4e5f6a7b"

	report := domain.Report{CreatedAt: created, SignatureFields: []domain.ReportSignatureField{
		{Name: fieldLead, Label: "EL", UserID: user},
		{Name: fieldDoctor, Label: "Notärztin"},
		{Name: "witness", Label: "Zeuge"},
		{Name: "unsigned", Label: "X"},
	}}
	states := map[string]domain.SignatureFieldState{
		fieldLead:   {Signed: true, SignerName: "ignored", SignedAt: &within},
		fieldDoctor: {Signed: true, SignerName: "Dr. Erika Muster", SignedAt: &before},
		"witness":   {Signed: true},
	}

	s := &ReportService{now: func() time.Time { return now }}

	got := s.fieldSignatures(report, states)
	want := []domain.Signature{
		{UserID: user, SignedAt: within},
		{Name: "Dr. Erika Muster", SignedAt: created},
		{Name: "Zeuge", SignedAt: now},
	}

	if len(got) != len(want) {
		t.Fatalf("fieldSignatures = %+v, want %+v", got, want)
	}

	for i := range want {
		if got[i].UserID != want[i].UserID || got[i].Name != want[i].Name || !got[i].SignedAt.Equal(want[i].SignedAt) {
			t.Errorf("signature %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestTruncateRunes(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		in   string
		n    int
		want string
	}{
		{"Ärztin", 3, "Ärz"},
		{"abc", 5, "abc"},
		{"abc", 0, ""},
	} {
		if got := truncateRunes(tt.in, tt.n); got != tt.want {
			t.Errorf("truncateRunes(%q, %d) = %q, want %q", tt.in, tt.n, got, tt.want)
		}
	}
}
