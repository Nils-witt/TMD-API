package mailparse

import (
	"os"
	"slices"
	"testing"
	"time"
)

func parseFixture(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestParseMultipart(t *testing.T) {
	p, err := New().Parse(parseFixture(t, "multipart.eml"))
	if err != nil {
		t.Fatal(err)
	}
	if p.FromAddress != "leitstelle@example.org" || p.FromName != "Leitstelle Nord" {
		t.Errorf("from = %q %q", p.FromAddress, p.FromName)
	}
	if !slices.Equal(p.To, []string{"elw1@example.org", "el@example.org"}) {
		t.Errorf("to = %v", p.To)
	}
	if !slices.Equal(p.Cc, []string{"info@example.org", "elw1@example.org"}) {
		t.Errorf("cc = %v", p.Cc)
	}
	if p.Subject != "Lageübersicht 12:00" {
		t.Errorf("subject = %q", p.Subject)
	}
	if p.MessageID != "abc123@example.org" {
		t.Errorf("message id = %q", p.MessageID)
	}
	if want := time.Date(2026, 11, 21, 11, 0, 0, 0, time.UTC); p.SentAt == nil || !p.SentAt.Equal(want) {
		t.Errorf("sent at = %v", p.SentAt)
	}
	if want := "Grüße aus der Leitstelle.\n\nZweiter Absatz."; p.Text != want {
		t.Errorf("text = %q, want %q", p.Text, want)
	}
	if len(p.Attachments) != 2 {
		t.Fatalf("attachments = %d", len(p.Attachments))
	}
	pdf := p.Attachments[0]
	if pdf.Filename != "lage.pdf" || pdf.ContentType != "application/pdf" || string(pdf.Content) != "%PDF-1.4\n" {
		t.Errorf("pdf = %q %q %q", pdf.Filename, pdf.ContentType, pdf.Content)
	}
	if img := p.Attachments[1]; img.Filename != "attachment-2.png" || img.ContentType != "image/png" {
		t.Errorf("image = %q %q", img.Filename, img.ContentType)
	}
}

func TestParseHTMLOnly(t *testing.T) {
	p, err := New().Parse(parseFixture(t, "html.eml"))
	if err != nil {
		t.Fatal(err)
	}
	want := "Alarm\nEinsatz an der Hauptstraße 1.\n\n- Eins\n- Zwei\nZeile\nUmbruch"
	if p.Text != want {
		t.Errorf("text = %q, want %q", p.Text, want)
	}
	if len(p.Attachments) != 0 {
		t.Errorf("attachments = %d", len(p.Attachments))
	}
}

func TestParseMalformedHeaders(t *testing.T) {
	p, err := New().Parse(parseFixture(t, "plain.eml"))
	if err != nil {
		t.Fatal(err)
	}
	if p.Text != "Body only." || p.Subject != "plain" {
		t.Errorf("text %q subject %q", p.Text, p.Subject)
	}
	if len(p.To) != 0 {
		t.Errorf("to = %v", p.To)
	}
}
